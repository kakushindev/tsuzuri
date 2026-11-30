package access

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// WriteError explains why a payload is refused.
type WriteError struct {
	Status int    // 403 not permitted, 400 failed validation
	Code   string // forbidden, validation_failed
	Msg    string
	Field  string `json:",omitempty"`
}

func (e *WriteError) Error() string { return e.Msg }

// PrepareWrite checks a create or update payload against the caller's
// rules and returns it with presets applied (ACL-4). Presets are defaults:
// a field the caller may write can override its preset, and a field they
// can't write can't be sent at all. Validation runs on the final values.
// The item rule (which existing rows may be updated or deleted) is a row
// filter for the query engine, see Rules.
func (s *Set) PrepareWrite(collection, action string, payload map[string]any) (map[string]any, error) {
	if action != "create" && action != "update" {
		return nil, fmt.Errorf("PrepareWrite handles create and update, not %s", action)
	}
	if s.Admin() {
		return payload, nil
	}
	rules, ok := s.Rules(collection, action)
	if !ok {
		return nil, &WriteError{Status: 403, Code: "forbidden", Msg: fmt.Sprintf("you can't %s items in %s", action, collection)}
	}
	fields := make([]string, 0, len(payload))
	for f := range payload {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	var firstErr error
	for _, r := range rules {
		// Every sent field must be writable under this rule.
		denied := ""
		for _, f := range fields {
			if !r.AllowsField(f) {
				denied = f
				break
			}
		}
		if denied != "" {
			if firstErr == nil {
				firstErr = &WriteError{Status: 403, Code: "forbidden", Field: denied, Msg: fmt.Sprintf("you can't write field %q", denied)}
			}
			continue
		}
		out := make(map[string]any, len(payload)+len(r.Presets))
		for k, v := range r.Presets {
			out[k] = v
		}
		for k, v := range payload {
			out[k] = v
		}
		if len(r.Validation) > 0 {
			if field, ok := Matches(r.Validation, out); !ok {
				if firstErr == nil || firstErr.(*WriteError).Status == 403 {
					firstErr = &WriteError{Status: 400, Code: "validation_failed", Field: field, Msg: fmt.Sprintf("field %q failed validation", field)}
				}
				continue
			}
		}
		return out, nil
	}
	return nil, firstErr
}

// Matches evaluates a filter against a flat item (validation rules and
// conditions). It returns the first failing field when it doesn't match.
// Relational paths aren't supported here; they fail closed.
func Matches(filter map[string]any, item map[string]any) (string, bool) {
	keys := make([]string, 0, len(filter))
	for k := range filter {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "_and", "_or":
			list, _ := filter[k].([]any)
			anyOK, firstBad := false, ""
			for _, sub := range list {
				m, _ := sub.(map[string]any)
				bad, ok := Matches(m, item)
				if ok {
					anyOK = true
				} else if firstBad == "" {
					firstBad = bad
				}
				if k == "_and" && !ok {
					return bad, false
				}
			}
			if k == "_or" && !anyOK && len(list) > 0 {
				return firstBad, false
			}
			continue
		}
		ops, ok := filter[k].(map[string]any)
		if !ok {
			return k, false
		}
		v, present := item[k]
		for op, want := range ops {
			if !strings.HasPrefix(op, "_") {
				return k, false // relational path: not evaluable on a payload
			}
			if !compare(op, v, present, want) {
				return k, false
			}
		}
	}
	return "", true
}

func compare(op string, v any, present bool, want any) bool {
	switch op {
	case "_null":
		return (v == nil) == truthy(want)
	case "_nnull":
		return (v != nil) == truthy(want)
	case "_empty", "_nempty":
		empty := v == nil || v == "" || isEmptyList(v)
		return empty == (op == "_empty") == truthy(want)
	case "_eq":
		return equal(v, want)
	case "_neq":
		return !equal(v, want)
	case "_in", "_nin":
		in := false
		for _, w := range valueList(want) {
			if equal(v, w) {
				in = true
			}
		}
		return in == (op == "_in")
	case "_lt", "_lte", "_gt", "_gte":
		a, okA := num(v)
		b, okB := num(want)
		if !okA || !okB {
			sa, sb := fmt.Sprint(v), fmt.Sprint(want)
			if v == nil {
				return false
			}
			return map[string]bool{"_lt": sa < sb, "_lte": sa <= sb, "_gt": sa > sb, "_gte": sa >= sb}[op]
		}
		return map[string]bool{"_lt": a < b, "_lte": a <= b, "_gt": a > b, "_gte": a >= b}[op]
	case "_between", "_nbetween":
		pair := valueList(want)
		if len(pair) != 2 {
			return false
		}
		in := compare("_gte", v, present, pair[0]) && compare("_lte", v, present, pair[1])
		return in == (op == "_between")
	case "_contains", "_ncontains", "_icontains", "_nicontains", "_starts_with", "_istarts_with",
		"_nstarts_with", "_nistarts_with", "_ends_with", "_iends_with", "_nends_with", "_niends_with":
		s, ok := v.(string)
		name := strings.TrimPrefix(op, "_")
		negated := strings.HasPrefix(name, "n")
		name = strings.TrimPrefix(name, "n")
		w := fmt.Sprint(want)
		if strings.HasPrefix(name, "i") {
			name = strings.TrimPrefix(name, "i")
			s, w = strings.ToLower(s), strings.ToLower(w)
		}
		if !ok {
			return negated
		}
		var hit bool
		switch name {
		case "contains":
			hit = strings.Contains(s, w)
		case "starts_with":
			hit = strings.HasPrefix(s, w)
		case "ends_with":
			hit = strings.HasSuffix(s, w)
		}
		return hit != negated
	case "_regex":
		s, ok := v.(string)
		if !ok {
			return false
		}
		pattern := strings.TrimSuffix(strings.TrimPrefix(fmt.Sprint(want), "/"), "/")
		re, err := regexp.Compile(pattern)
		return err == nil && re.MatchString(s)
	}
	return false // unknown operators fail closed
}

func equal(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if x, ok := num(a); ok {
		if y, ok := num(b); ok {
			return x == y
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func num(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, !math.IsNaN(t)
	case int:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

func valueList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case string:
		var out []any
		for _, s := range strings.Split(t, ",") {
			out = append(out, s)
		}
		return out
	}
	return nil
}

func isEmptyList(v any) bool {
	l, ok := v.([]any)
	return ok && len(l) == 0
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	}
	return v != nil
}
