package flows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRender(t *testing.T) {
	data := map[string]any{"$trigger": map[string]any{"payload": map[string]any{"title": "Hi", "tags": []any{"a", "b"}}}, "n": 2.0}
	cases := []struct {
		in   any
		want string
	}{
		{"{{ $trigger.payload.title }}", `"Hi"`},
		{"{{$trigger.payload.tags}}", `["a","b"]`},
		{"Title: {{ $trigger.payload.title }} ({{ n }})", `"Title: Hi (2)"`},
		{"{{ $trigger.payload.tags[1] }}", `"b"`},
		{"{{ missing.path }}", `null`},
		{map[string]any{"x": []any{"{{ n }}"}}, `{"x":[2]}`},
	}
	for _, c := range cases {
		b, _ := json.Marshal(Render(c.in, data))
		if string(b) != c.want {
			t.Errorf("Render(%v) = %s, want %s", c.in, b, c.want)
		}
	}
}

func TestJSONTemplates(t *testing.T) {
	data := map[string]any{"$trigger": map[string]any{"msg": `say "hi"`, "n": 3.0}}
	got := Render(parseTemplates(map[string]any{"json": `{"text": "{{ $trigger.msg }}", "n": "{{ $trigger.n }}"}`, "loose": `{"n": {{ $trigger.n }}}`}), data)
	b, _ := json.Marshal(got)
	if string(b) != `{"json":{"n":3,"text":"say \"hi\""},"loose":"{\"n\": 3}"}` {
		t.Errorf("templates: %s", b)
	}
}

func TestMatchData(t *testing.T) {
	data := map[string]any{"$trigger": map[string]any{"payload": map[string]any{"status": "published", "n": 5.0}}}
	ok := func(f string) bool {
		var m map[string]any
		_ = json.Unmarshal([]byte(f), &m)
		_, r := matchData(m, data)
		return r
	}
	if !ok(`{"$trigger": {"payload": {"status": {"_eq": "published"}}}}`) {
		t.Error("nested _eq")
	}
	if ok(`{"$trigger": {"payload": {"status": {"_eq": "draft"}}}}`) {
		t.Error("mismatch passed")
	}
	if !ok(`{"_or": [{"$trigger": {"payload": {"n": {"_gt": 10}}}}, {"$trigger": {"payload": {"n": {"_lt": 10}}}}]}`) {
		t.Error("_or")
	}
	if ok(`{"$trigger": {"missing": {"x": {"_eq": 1}}}}`) {
		t.Error("missing path passed")
	}
}

func run(t *testing.T, eng *Engine, ops []*Op, trigger map[string]any) *Result {
	t.Helper()
	f := &Flow{ID: "f", Operations: map[string]*Op{}}
	for _, op := range ops {
		f.Operations[op.ID] = op
	}
	f.Operation = &ops[0].ID
	return eng.Run(context.Background(), f, Trigger{Data: trigger})
}

func ptr(s string) *string { return &s }

func TestGraph(t *testing.T) {
	eng := &Engine{}
	ops := []*Op{
		{ID: "1", Key: "check", Type: "condition", Options: map[string]any{"filter": map[string]any{"$trigger": map[string]any{"ok": map[string]any{"_eq": true}}}},
			Resolve: ptr("2"), Reject: ptr("3")},
		{ID: "2", Key: "yes", Type: "transform", Options: map[string]any{"json": `{"path": "resolve", "from": "{{ $trigger.name }}"}`}},
		{ID: "3", Key: "no", Type: "throw-error", Options: map[string]any{"message": "Not ok: {{ $trigger.name }}", "status": "422", "code": "nope"}},
	}
	r := run(t, eng, ops, map[string]any{"ok": true, "name": "A"})
	if r.Failed != nil || Get(r.Last, "path") != "resolve" || Get(r.Last, "from") != "A" || len(r.Steps) != 2 {
		t.Fatalf("resolve path: %+v", r)
	}
	r = run(t, eng, ops, map[string]any{"ok": false, "name": "B"})
	var fe *Error
	if !errors.As(r.Failed, &fe) || fe.Status != 422 || fe.Code != "nope" || fe.Message != "Not ok: B" {
		t.Fatalf("reject path: %+v", r.Failed)
	}
	if r.Steps[0].Status != "reject" || r.Steps[1].Status != "reject" {
		t.Errorf("steps: %+v", r.Steps)
	}
}

func TestDepthAndCycles(t *testing.T) {
	eng := &Engine{}
	f := &Flow{ID: "f", Operations: map[string]*Op{"1": {ID: "1", Key: "a", Type: "log", Resolve: ptr("1")}}, Operation: ptr("1")}
	if r := eng.Run(context.Background(), f, Trigger{}); r.Failed == nil || !strings.Contains(r.Failed.Error(), "too many") {
		t.Errorf("cycle: %v", r.Failed)
	}
	if r := eng.Run(context.Background(), f, Trigger{Depth: MaxDepth + 1}); r.Failed == nil {
		t.Error("depth not enforced")
	}
}

func TestScript(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the QuickJS module")
	}
	eng := &Engine{ScriptTimeout: 2 * time.Second, ScriptMemory: 16 << 20}
	ctx := context.Background()
	data := map[string]any{"$trigger": map[string]any{"n": 20.0}}
	out, err := eng.script(ctx, `module.exports = async function (data) { return { doubled: data.$trigger.n * 2, brace: "{{x}}" } }`, data)
	if err != nil || Get(out, "doubled") != 40.0 || Get(out, "brace") != "{{x}}" {
		t.Fatalf("script: %v %v", out, err)
	}
	out, err = eng.script(ctx, `module.exports = function () { return [typeof std, typeof os, typeof fetch, typeof require].join() }`, data)
	if err != nil || out != "undefined,undefined,undefined,undefined" {
		t.Errorf("sandbox globals: %v %v", out, err)
	}
	if _, err := eng.script(ctx, `module.exports = async function () { return (await import("std")).loadFile("/etc/passwd") }`, data); err == nil {
		t.Error("std import allowed")
	}
	if _, err := eng.script(ctx, `module.exports = function () { let s = "x"; while (true) s += s }`, data); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Errorf("memory limit: %v", err)
	}
	start := time.Now()
	_, err = eng.script(ctx, `module.exports = function () { while (true) {} }`, data)
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != "script_timeout" || time.Since(start) > 5*time.Second {
		t.Errorf("timeout: %v after %v", err, time.Since(start))
	}
	if _, err := eng.script(ctx, `module.exports = function () { throw new Error("boom") }`, data); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("throw: %v", err)
	}
	// A later run still works after a timeout.
	if out, err := eng.script(ctx, `module.exports = () => 1`, data); err != nil || out != 1.0 {
		t.Errorf("after timeout: %v %v", out, err)
	}
}

func TestJWT(t *testing.T) {
	tok, err := jwtOp(map[string]any{"operation": "sign", "secret": "s3cret", "payload": map[string]any{"sub": "42"}, "options": map[string]any{"expiresIn": "1h"}})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := jwtOp(map[string]any{"operation": "verify", "secret": "s3cret", "token": tok})
	if err != nil || Get(claims, "sub") != "42" {
		t.Fatalf("verify: %v %v", claims, err)
	}
	if _, err := jwtOp(map[string]any{"operation": "verify", "secret": "wrong", "token": tok}); err == nil {
		t.Error("wrong secret verified")
	}
	if c, err := jwtOp(map[string]any{"operation": "decode", "token": tok}); err != nil || Get(c, "sub") != "42" {
		t.Errorf("decode: %v %v", c, err)
	}
}

func TestRedact(t *testing.T) {
	in := map[string]any{"password": "p", "nested": map[string]any{"api_key": "k", "Authorization": "Bearer x", "title": "ok"},
		"list": []any{map[string]any{"token": "t"}}}
	b, _ := json.Marshal(Redact(in))
	if strings.Contains(string(b), `"p"`) || strings.Contains(string(b), "Bearer") || strings.Contains(string(b), `"t"`) || !strings.Contains(string(b), `"ok"`) {
		t.Errorf("redact: %s", b)
	}
}
