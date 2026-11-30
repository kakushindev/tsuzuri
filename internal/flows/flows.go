// Package flows runs automation flows (PRD FLW-1..4): a trigger plus a graph
// of operations, each with a resolve and a reject path. The engine is
// independent of HTTP; the API supplies a Host for data access, mail and
// notifications, and decides which permissions each operation runs with.
package flows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Flow is one row of tsuzuri_flows with its operations.
type Flow struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Status         string          `json:"status"`
	Trigger        string          `json:"trigger"`
	Accountability *string         `json:"accountability"`
	Options        map[string]any  `json:"options"`
	Operation      *string         `json:"operation"`
	Operations     map[string]*Op  `json:"-"`
	Raw            json.RawMessage `json:"-"`
}

// Op is one operation.
type Op struct {
	ID      string         `json:"id"`
	Key     string         `json:"key"`
	Type    string         `json:"type"`
	Options map[string]any `json:"options"`
	Resolve *string        `json:"resolve"`
	Reject  *string        `json:"reject"`
}

// Opt reads a string option.
func (f *Flow) Opt(name string) string {
	s, _ := f.Options[name].(string)
	return s
}

// Accountability of the trigger: who caused the run.
type Accountability struct {
	User  string `json:"user,omitempty"`
	Role  string `json:"role,omitempty"`
	Admin bool   `json:"admin,omitempty"`
	IP    string `json:"ip,omitempty"`
}

// Trigger is what starts a run: the $trigger value and who caused it.
type Trigger struct {
	Data           map[string]any  `json:"data"`
	Accountability *Accountability `json:"accountability,omitempty"`
	// Depth counts nested flow triggers, so loops stop.
	Depth int `json:"depth,omitempty"`
}

// Step is one operation's record in a run log.
type Step struct {
	Operation string `json:"operation"`
	Key       string `json:"key"`
	Type      string `json:"type"`
	Status    string `json:"status"` // resolve or reject
	Options   any    `json:"options,omitempty"`
	Result    any    `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	Duration  int64  `json:"duration_ms"`
}

// Result of a run.
type Result struct {
	Data   map[string]any // the data chain: $trigger, $last, op keys…
	Last   any
	Steps  []Step
	Failed error // set when the flow ended on an unhandled error
}

// MaxDepth bounds flows triggering flows (directly or through events).
const MaxDepth = 8

// MaxSteps bounds one run, in case a graph is cyclic.
const MaxSteps = 1000

// Error is an operation failure; Status and Code reach API callers when a
// blocking flow cancels a write or a webhook returns the error.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Run executes a flow's operation graph for one trigger.
func (eng *Engine) Run(ctx context.Context, f *Flow, t Trigger) *Result {
	data := map[string]any{
		"$trigger":        t.Data,
		"$last":           t.Data,
		"$accountability": accountabilityValue(t.Accountability),
		"$env":            eng.envValues(),
	}
	res := &Result{Data: data, Last: t.Data}
	if t.Depth > MaxDepth {
		res.Failed = &Error{Status: 400, Code: "flow_depth", Message: "Flows triggered each other too many times."}
		return res
	}
	next := f.Operation
	for steps := 0; next != nil && *next != ""; steps++ {
		if steps >= MaxSteps {
			res.Failed = &Error{Status: 500, Code: "flow_steps", Message: "The flow ran too many operations."}
			return res
		}
		op := f.Operations[*next]
		if op == nil {
			break
		}
		if err := ctx.Err(); err != nil {
			res.Failed = err
			return res
		}
		start := time.Now()
		options := Render(parseTemplates(op.Options), data)
		opts, _ := options.(map[string]any)
		if opts == nil {
			opts = map[string]any{}
		}
		out, err := eng.op(ctx, f, op, opts, data, t)
		step := Step{Operation: op.ID, Key: op.Key, Type: op.Type, Options: opts, Duration: time.Since(start).Milliseconds()}
		if err != nil {
			step.Status = "reject"
			step.Error = err.Error()
			errValue := errorValue(err)
			step.Result = errValue
			data[op.Key] = errValue
			data["$last"] = errValue
			res.Last = errValue
			res.Steps = append(res.Steps, step)
			if op.Reject == nil || *op.Reject == "" {
				res.Failed = err
				return res
			}
			next = op.Reject
			continue
		}
		step.Status = "resolve"
		step.Result = out
		data[op.Key] = out
		data["$last"] = out
		res.Last = out
		res.Steps = append(res.Steps, step)
		next = op.Resolve
	}
	return res
}

func errorValue(err error) map[string]any {
	var fe *Error
	if errors.As(err, &fe) {
		return map[string]any{"message": fe.Message, "code": fe.Code, "status": fe.Status}
	}
	return map[string]any{"message": err.Error()}
}

func accountabilityValue(a *Accountability) any {
	if a == nil {
		return nil
	}
	return map[string]any{"user": nilIfEmpty(a.User), "role": nilIfEmpty(a.Role), "admin": a.Admin, "ip": nilIfEmpty(a.IP)}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---------------------------------------------------------------- templates

// parseTemplates turns option strings that are JSON objects or arrays
// (as the studio's code editors store them) into values before rendering,
// so a placeholder inside a JSON string is replaced as a value and text
// with quotes can't break the JSON. Templates that only become JSON after
// rendering ({"n": {{ x }}}) stay strings and are parsed by the operation.
func parseTemplates(options map[string]any) map[string]any {
	out := make(map[string]any, len(options))
	for k, v := range options {
		if s, ok := v.(string); ok && k != "code" {
			trimmed := strings.TrimSpace(s)
			if len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[') {
				var parsed any
				if json.Unmarshal([]byte(trimmed), &parsed) == nil {
					out[k] = parsed
					continue
				}
			}
		}
		out[k] = v
	}
	return out
}

var mustache = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// Render replaces {{ path }} in every string of v with values from data.
// A string that is exactly one placeholder takes the raw value (an object
// stays an object); otherwise values are interpolated as text, with
// objects as JSON. Missing paths become null (or empty text).
func Render(v any, data map[string]any) any {
	switch t := v.(type) {
	case string:
		if m := mustache.FindStringSubmatchIndex(t); m != nil && m[0] == 0 && m[1] == len(t) {
			return Get(data, t[m[2]:m[3]])
		}
		return mustache.ReplaceAllStringFunc(t, func(s string) string {
			path := mustache.FindStringSubmatch(s)[1]
			return text(Get(data, path))
		})
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, c := range t {
			out[k] = Render(c, data)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			out[i] = Render(c, data)
		}
		return out
	}
	return v
}

func text(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool, int, int64:
		return fmt.Sprint(t)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Get reads a dotted path ("$trigger.payload.title", "items[0].id",
// "items.0.id") from data.
func Get(data any, path string) any {
	path = strings.TrimSpace(path)
	if path == "" {
		return data
	}
	path = strings.NewReplacer("[", ".", "]", "").Replace(path)
	cur := data
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			continue
		}
		switch c := cur.(type) {
		case map[string]any:
			cur = c[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(c) {
				return nil
			}
			cur = c[i]
		default:
			return nil
		}
	}
	return cur
}

// Normalize turns typed Go values into the JSON shapes operations see.
func Normalize(v any) any {
	switch v.(type) {
	case nil, string, float64, bool, map[string]any, []any:
		if m, ok := v.(map[string]any); ok {
			out := make(map[string]any, len(m))
			for k, c := range m {
				out[k] = Normalize(c)
			}
			return out
		}
		if l, ok := v.([]any); ok {
			out := make([]any, len(l))
			for i, c := range l {
				out[i] = Normalize(c)
			}
			return out
		}
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}
