package flows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/yuin/goldmark"

	"tsuzuri/internal/access"
)

// Perm says whose permissions a data operation uses: "$public", "$trigger"
// (whoever caused the run), "$full" (no limits) or a role ID.
type Perm struct {
	Mode       string
	Trigger    *Accountability
	EmitEvents bool // writes start other flows' event triggers
	Depth      int
}

// Host is what the engine needs from the rest of the server.
type Host interface {
	ReadItems(ctx context.Context, p Perm, collection string, keys []string, query map[string]any) (any, error)
	CreateItems(ctx context.Context, p Perm, collection string, payloads []map[string]any) ([]string, error)
	UpdateItems(ctx context.Context, p Perm, collection string, keys []string, query map[string]any, payload map[string]any) ([]string, error)
	DeleteItems(ctx context.Context, p Perm, collection string, keys []string, query map[string]any) ([]string, error)
	SendMail(ctx context.Context, to, subject, text, html string) error
	Notify(ctx context.Context, sender string, recipients []string, subject, message, collection, item string) error
	// RunFlow runs another flow (trigger "operation") and returns its result.
	RunFlow(ctx context.Context, flowID string, t Trigger) (any, error)
	// HTTP is the client for Request URL; it must refuse private networks.
	HTTP() *http.Client
}

// Engine runs operations.
type Engine struct {
	Host Host
	// EnvAllow lists environment variables flows may read as $env.
	EnvAllow      []string
	ScriptTimeout time.Duration
	ScriptMemory  int // bytes
	Log           func(flow, message string)
	// Sleep waits; tests can replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

func (eng *Engine) envValues() map[string]any {
	out := map[string]any{}
	for _, k := range eng.EnvAllow {
		if v, ok := os.LookupEnv(k); ok {
			out[k] = v
		}
	}
	return out
}

func (eng *Engine) op(ctx context.Context, f *Flow, op *Op, o map[string]any, data map[string]any, t Trigger) (any, error) {
	perm := func() Perm {
		mode, _ := o["permissions"].(string)
		if mode == "" {
			mode = "$trigger"
		}
		emit, _ := o["emitEvents"].(bool)
		return Perm{Mode: mode, Trigger: t.Accountability, EmitEvents: emit, Depth: t.Depth}
	}
	str := func(k string) string { return text(o[k]) }
	switch op.Type {
	case "condition":
		filter, _ := o["filter"].(map[string]any)
		if filter == nil {
			if s, ok := o["filter"].(string); ok && s != "" {
				if err := json.Unmarshal([]byte(s), &filter); err != nil {
					return nil, &Error{Status: 400, Code: "invalid_filter", Message: "The condition's filter isn't valid JSON."}
				}
			}
		}
		if path, ok := matchData(filter, data); !ok {
			return nil, &Error{Status: 400, Code: "condition_failed", Message: fmt.Sprintf("The condition didn't match (%s).", path)}
		}
		return nil, nil

	case "exec":
		code, _ := op.Options["code"].(string) // never templated: code may contain braces
		return eng.script(ctx, code, data)

	case "item-read":
		keys, single := keyList(o["key"])
		q := queryMap(o["query"])
		out, err := eng.Host.ReadItems(ctx, perm(), str("collection"), keys, q)
		if err != nil {
			return nil, err
		}
		if single {
			if l, ok := out.([]any); ok {
				if len(l) == 0 {
					return nil, nil
				}
				return l[0], nil
			}
		}
		return out, nil

	case "item-create":
		var payloads []map[string]any
		switch p := parseJSONString(o["payload"]).(type) {
		case map[string]any:
			payloads = []map[string]any{p}
		case []any:
			for _, x := range p {
				if m, ok := x.(map[string]any); ok {
					payloads = append(payloads, m)
				}
			}
		}
		if len(payloads) == 0 {
			return nil, &Error{Status: 400, Code: "invalid_payload", Message: "Create Data needs a payload object or a list of objects."}
		}
		keys, err := eng.Host.CreateItems(ctx, perm(), str("collection"), payloads)
		return stringsToAny(keys), err

	case "item-update":
		keys, _ := keyList(o["key"])
		payload, _ := parseJSONString(o["payload"]).(map[string]any)
		if payload == nil {
			return nil, &Error{Status: 400, Code: "invalid_payload", Message: "Update Data needs a payload object."}
		}
		out, err := eng.Host.UpdateItems(ctx, perm(), str("collection"), keys, queryMap(o["query"]), payload)
		return stringsToAny(out), err

	case "item-delete":
		keys, _ := keyList(o["key"])
		out, err := eng.Host.DeleteItems(ctx, perm(), str("collection"), keys, queryMap(o["query"]))
		return stringsToAny(out), err

	case "mail":
		recipients := listOf(o["to"])
		if len(recipients) == 0 {
			return nil, &Error{Status: 400, Code: "invalid_payload", Message: "Send Email needs at least one recipient."}
		}
		body := str("body")
		var html string
		switch str("type") {
		case "wysiwyg":
			html = body
			body = stripTags(body)
		default: // markdown
			var buf bytes.Buffer
			if err := goldmark.Convert([]byte(body), &buf); err == nil { // raw HTML in Markdown is dropped
				html = buf.String()
			}
		}
		for _, to := range recipients {
			if err := eng.Host.SendMail(ctx, to, str("subject"), body, html); err != nil {
				return nil, err
			}
		}
		return nil, nil

	case "notification":
		recipients := listOf(o["recipient"])
		sender := ""
		if t.Accountability != nil {
			sender = t.Accountability.User
		}
		err := eng.Host.Notify(ctx, sender, recipients, str("subject"), str("message"), str("collection"), str("item"))
		return nil, err

	case "request":
		return eng.request(ctx, o)

	case "transform":
		return parseJSONString(o["json"]), nil

	case "trigger":
		flowID := str("flow")
		payload := parseJSONString(o["payload"])
		child := Trigger{Accountability: t.Accountability, Depth: t.Depth + 1}
		list, isList := payload.([]any)
		if !isList {
			child.Data = asObject(payload)
			return eng.Host.RunFlow(ctx, flowID, child)
		}
		results := make([]any, len(list))
		run := func(i int) error {
			c := child
			c.Data = asObject(list[i])
			out, err := eng.Host.RunFlow(ctx, flowID, c)
			results[i] = out
			return err
		}
		switch str("iterationMode") {
		case "parallel", "batch":
			size := len(list)
			if str("iterationMode") == "batch" {
				if n, ok := number(o["batchSize"]); ok && n >= 1 {
					size = int(n)
				}
			}
			for start := 0; start < len(list); start += size {
				end := min(start+size, len(list))
				var wg sync.WaitGroup
				errs := make([]error, end-start)
				for i := start; i < end; i++ {
					wg.Add(1)
					go func(i int) { defer wg.Done(); errs[i-start] = run(i) }(i)
				}
				wg.Wait()
				if err := errors.Join(errs...); err != nil {
					return results, err
				}
			}
		default: // serial
			for i := range list {
				if err := run(i); err != nil {
					return results, err
				}
			}
		}
		return results, nil

	case "sleep":
		ms, _ := number(o["milliseconds"])
		d := min(time.Duration(ms)*time.Millisecond, 5*time.Minute)
		sleep := eng.Sleep
		if sleep == nil {
			sleep = func(ctx context.Context, d time.Duration) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(d):
					return nil
				}
			}
		}
		return nil, sleep(ctx, d)

	case "log":
		if eng.Log != nil {
			eng.Log(f.ID, str("message"))
		}
		return nil, nil

	case "json-web-token":
		return jwtOp(o)

	case "throw-error":
		status := 400
		if n, ok := number(o["status"]); ok && n >= 400 && n <= 599 {
			status = int(n)
		}
		code := str("code")
		if code == "" {
			code = "flow_error"
		}
		msg := str("message")
		if msg == "" {
			msg = "The flow stopped with an error."
		}
		return nil, &Error{Status: status, Code: code, Message: msg}
	}
	return nil, &Error{Status: 400, Code: "invalid_operation", Message: "Unknown operation type " + op.Type + "."}
}

// ---------------------------------------------------------------- helpers

// matchData evaluates a filter against the data chain. Keys descend into
// nested objects ("$trigger": {"payload": {"title": {"_eq": …}}}); leaf
// operators use the same evaluator as validation rules.
func matchData(filter map[string]any, data map[string]any) (string, bool) {
	for k, v := range filter {
		switch k {
		case "_and", "_or":
			list, _ := v.([]any)
			matched := false
			for _, sub := range list {
				m, _ := sub.(map[string]any)
				path, ok := matchData(m, data)
				if k == "_and" && !ok {
					return path, false
				}
				matched = matched || ok
			}
			if k == "_or" && !matched && len(list) > 0 {
				return k, false
			}
			continue
		}
		inner, ok := v.(map[string]any)
		if !ok {
			return k, false
		}
		leaf := true
		for op := range inner {
			if !strings.HasPrefix(op, "_") {
				leaf = false
			}
		}
		if leaf {
			if path, ok := access.Matches(map[string]any{k: inner}, data); !ok {
				return path, false
			}
			continue
		}
		child, _ := data[k].(map[string]any)
		if child == nil {
			child = map[string]any{}
		}
		if path, ok := matchData(inner, child); !ok {
			return k + "." + path, false
		}
	}
	return "", true
}

func keyList(v any) ([]string, bool) {
	switch t := parseJSONString(v).(type) {
	case nil:
		return nil, false
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			out = append(out, text(x))
		}
		return out, false
	case string:
		if t == "" {
			return nil, false
		}
		return []string{t}, true
	default:
		return []string{text(t)}, true
	}
}

func queryMap(v any) map[string]any {
	m, _ := parseJSONString(v).(map[string]any)
	return m
}

// parseJSONString turns a JSON string option ("{…}" or "[…]") into a value;
// other values pass through.
func parseJSONString(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		var out any
		if json.Unmarshal([]byte(trimmed), &out) == nil {
			return out
		}
	}
	return s
}

func listOf(v any) []string {
	switch t := parseJSONString(v).(type) {
	case []any:
		var out []string
		for _, x := range t {
			if s := strings.TrimSpace(text(x)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		for _, s := range strings.Split(t, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func asObject(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	if v == nil {
		return map[string]any{}
	}
	return map[string]any{"value": v}
}

func stringsToAny(s []string) any {
	if s == nil {
		return []any{}
	}
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ---------------------------------------------------------------- request

const maxResponse = 5 << 20

func (eng *Engine) request(ctx context.Context, o map[string]any) (any, error) {
	method := strings.ToUpper(text(o["method"]))
	if method == "" {
		method = "GET"
	}
	var body io.Reader
	contentType := ""
	switch b := o["body"].(type) {
	case nil:
	case string:
		if b != "" {
			body = strings.NewReader(b)
			if p := parseJSONString(b); p != nil {
				if _, isString := p.(string); !isString {
					contentType = "application/json"
				}
			}
		}
	default:
		raw, _ := json.Marshal(b)
		body = bytes.NewReader(raw)
		contentType = "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, text(o["url"]), body)
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil, &Error{Status: 400, Code: "invalid_url", Message: "Request URL needs an http or https URL."}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if hs, ok := o["headers"].([]any); ok {
		for _, h := range hs {
			if m, ok := h.(map[string]any); ok {
				name, value := text(m["header"]), text(m["value"])
				if name != "" && !strings.ContainsAny(name+value, "\r\n") {
					req.Header.Set(name, value)
				}
			}
		}
	}
	res, err := eng.Host.HTTP().Do(req)
	if err != nil {
		return nil, &Error{Status: 502, Code: "request_failed", Message: "The request failed: " + err.Error()}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return nil, &Error{Status: 502, Code: "request_failed", Message: "The response couldn't be read."}
	}
	if len(raw) > maxResponse {
		return nil, &Error{Status: 502, Code: "response_too_large", Message: "The response is larger than 5 MB."}
	}
	var data any = string(raw)
	var parsed any
	if json.Unmarshal(raw, &parsed) == nil {
		data = parsed
	}
	headers := map[string]any{}
	for k := range res.Header {
		headers[strings.ToLower(k)] = res.Header.Get(k)
	}
	out := map[string]any{"status": float64(res.StatusCode), "statusText": http.StatusText(res.StatusCode), "headers": headers, "data": data}
	if res.StatusCode >= 400 {
		return nil, &Error{Status: 502, Code: "request_failed", Message: fmt.Sprintf("The request returned %d.", res.StatusCode)}
	}
	return out, nil
}

// ---------------------------------------------------------------- JWT

func jwtOp(o map[string]any) (any, error) {
	secret := text(o["secret"])
	token := text(o["token"])
	bad := func(msg string) error { return &Error{Status: 400, Code: "invalid_token", Message: msg} }
	switch text(o["operation"]) {
	case "sign":
		if secret == "" {
			return nil, bad("Signing needs a secret.")
		}
		claims := jwt.MapClaims{}
		if p, ok := parseJSONString(o["payload"]).(map[string]any); ok {
			for k, v := range p {
				claims[k] = v
			}
		}
		opts, _ := parseJSONString(o["options"]).(map[string]any)
		if exp := text(opts["expiresIn"]); exp != "" {
			d, err := time.ParseDuration(exp)
			if err != nil {
				return nil, bad("expiresIn must be a duration such as 15m or 2h.")
			}
			claims["exp"] = time.Now().Add(d).Unix()
		}
		if _, ok := claims["iat"]; !ok {
			claims["iat"] = time.Now().Unix()
		}
		method := jwt.SigningMethodHS256
		switch text(opts["algorithm"]) {
		case "HS384":
			method = jwt.SigningMethodHS384
		case "HS512":
			method = jwt.SigningMethodHS512
		}
		return jwt.NewWithClaims(method, claims).SignedString([]byte(secret))
	case "verify":
		if secret == "" {
			return nil, bad("Verifying needs a secret.")
		}
		claims := jwt.MapClaims{}
		_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil },
			jwt.WithValidMethods([]string{"HS256", "HS384", "HS512"}))
		if err != nil {
			return nil, bad("The token isn't valid: " + err.Error())
		}
		return Normalize(map[string]any(claims)), nil
	case "decode":
		claims := jwt.MapClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
			return nil, bad("The token can't be decoded.")
		}
		return Normalize(map[string]any(claims)), nil
	}
	return nil, bad("Choose sign, verify or decode.")
}
