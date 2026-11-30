//go:build integration

package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// makeFlow creates a flow and its operations through the API, the way the
// studio does: operations first, then resolve/reject links by key, then
// the flow's first operation. Returns the flow ID.
func makeFlow(c client, flow map[string]any, ops ...map[string]any) string {
	c.t.Helper()
	var f struct{ ID string }
	_ = json.Unmarshal(c.ok("POST", "/flows", flow), &f)
	ids := map[string]string{}
	for i, op := range ops {
		body := map[string]any{"flow": f.ID, "key": op["key"], "type": op["type"], "options": op["options"], "position_x": 20 + i*20, "position_y": 1}
		var o struct{ ID string }
		_ = json.Unmarshal(c.ok("POST", "/operations", body), &o)
		ids[op["key"].(string)] = o.ID
	}
	for _, op := range ops {
		patch := map[string]any{}
		if k, ok := op["resolve"].(string); ok {
			patch["resolve"] = ids[k]
		}
		if k, ok := op["reject"].(string); ok {
			patch["reject"] = ids[k]
		}
		if len(patch) > 0 {
			c.ok("PATCH", "/operations/"+ids[op["key"].(string)], patch)
		}
	}
	if len(ops) > 0 {
		c.ok("PATCH", "/flows/"+f.ID, map[string]any{"operation": ids[ops[0]["key"].(string)]})
	}
	return f.ID
}

func op(key, typ string, options map[string]any, links ...string) map[string]any {
	m := map[string]any{"key": key, "type": typ, "options": options}
	if len(links) > 0 && links[0] != "" {
		m["resolve"] = links[0]
	}
	if len(links) > 1 {
		m["reject"] = links[1]
	}
	return m
}

// eventually retries check for up to 5 seconds.
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type flowRun struct {
	Status  string
	Error   *string
	Trigger json.RawMessage
	Steps   []struct {
		Key, Type, Status, Error string
		Result                   json.RawMessage
		Options                  json.RawMessage
	}
}

func runsOf(c client, flow string) []flowRun {
	var runs []flowRun
	_ = json.Unmarshal(c.ok("GET", `/flows/runs?sort=-id&filter={"flow":{"_eq":"`+flow+`"}}`, nil), &runs)
	return runs
}

func flowSetup(t *testing.T) (client, func(string) client) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "articles", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
		map[string]any{"field": "status", "type": "string"},
	}})
	c.ok("POST", "/collections", map[string]any{"collection": "audit", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "note", "type": "string"},
	}})
	return c, func(email string) client {
		u, _ := userClient(t, c, svc, email, []map[string]any{{"collection": "articles", "action": "read", "fields": []string{"*"}}})
		return u
	}
}

// TestFlowTriggers covers each trigger (FLW-2): blocking and non-blocking
// event hooks, webhooks (sync and async), schedules, flows started by
// another flow, and manual runs.
func TestFlowTriggers(t *testing.T) {
	c, user := flowSetup(t)

	t.Run("blocking filter rejects and rewrites", func(t *testing.T) {
		guard := makeFlow(c, map[string]any{"name": "No forbidden titles", "trigger": "event", "status": "active",
			"options": map[string]any{"type": "filter", "scope": []string{"items.create", "items.update"}, "collections": []string{"articles"}}},
			op("check", "condition", map[string]any{"filter": map[string]any{"$trigger": map[string]any{"payload": map[string]any{"title": map[string]any{"_neq": "forbidden"}}}}}, "", "stop"),
			op("stop", "throw-error", map[string]any{"status": 422, "code": "title_forbidden", "message": "“{{ $trigger.payload.title }}” isn't allowed."}))
		s, _, msg := c.do("POST", "/items/articles", map[string]any{"title": "forbidden"})
		if s != 422 || !strings.Contains(msg, "title_forbidden") || !strings.Contains(msg, "“forbidden” isn't allowed") {
			t.Fatalf("filter didn't block: %d %s", s, msg)
		}
		var count []map[string]any
		_ = json.Unmarshal(c.ok("GET", "/items/articles", nil), &count)
		if len(count) != 0 {
			t.Fatalf("a blocked write landed: %v", count)
		}
		// The failure is in the run log.
		runs := runsOf(c, guard)
		if len(runs) == 0 || runs[0].Status != "failed" || runs[0].Error == nil || len(runs[0].Steps) != 2 || runs[0].Steps[0].Status != "reject" {
			t.Fatalf("run log: %+v", runs)
		}
		// A second filter rewrites the payload with its last result.
		makeFlow(c, map[string]any{"name": "Default status", "trigger": "event", "status": "active",
			"options": map[string]any{"type": "filter", "scope": []string{"items.create"}, "collections": []string{"articles"}, "return": "$last"}},
			op("fill", "transform", map[string]any{"json": `{"title": "{{ $trigger.payload.title }}", "status": "draft"}`}))
		var created struct {
			ID     float64
			Status string
		}
		_ = json.Unmarshal(c.ok("POST", "/items/articles", map[string]any{"title": "Hello"}), &created)
		if created.Status != "draft" {
			t.Fatalf("payload not rewritten: %+v", created)
		}
		// Batch and update paths are filtered too.
		if s, _, _ := c.do("PATCH", "/items/articles/1", map[string]any{"title": "forbidden"}); s != 422 {
			t.Errorf("update not filtered: %d", s)
		}
		if s, _, _ := c.do("PATCH", "/items/articles", map[string]any{"keys": []any{1}, "data": map[string]any{"title": "forbidden"}}); s != 422 {
			t.Errorf("batch update not filtered: %d", s)
		}
	})

	t.Run("action hook runs after commit", func(t *testing.T) {
		makeFlow(c, map[string]any{"name": "Audit updates", "trigger": "event", "status": "active",
			"options": map[string]any{"type": "action", "scope": []string{"items.update"}, "collections": []string{"articles"}}},
			op("log", "item-create", map[string]any{"collection": "audit", "permissions": "$full",
				"payload": map[string]any{"note": "{{ $trigger.event }} {{ $trigger.keys[0] }} by {{ $accountability.user }}"}}))
		c.ok("PATCH", "/items/articles/1", map[string]any{"title": "Hello again"})
		eventually(t, "audit row", func() bool {
			var rows []struct{ Note string }
			_ = json.Unmarshal(c.ok("GET", "/items/audit", nil), &rows)
			return len(rows) == 1 && strings.HasPrefix(rows[0].Note, "items.update 1 by ") && len(rows[0].Note) > len("items.update 1 by ")
		})
		// The audit write came from a flow.
		var acts []struct{ Origin *string }
		_ = json.Unmarshal(c.ok("GET", `/activity?filter={"collection":{"_eq":"audit"}}`, nil), &acts)
		if len(acts) != 1 || acts[0].Origin == nil || *acts[0].Origin != "flow" {
			t.Errorf("audit activity origin: %+v", acts)
		}
	})

	t.Run("webhook", func(t *testing.T) {
		id := makeFlow(c, map[string]any{"name": "Echo", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "GET"}},
			op("echo", "transform", map[string]any{"json": `{"q": "{{ $trigger.query.x }}", "m": "{{ $trigger.method }}"}`}))
		anon := client{t, c.url, ""}
		out := anon.ok("GET", "/flows/trigger/"+id+"?x=42", nil)
		if string(out) != `{"m":"GET","q":"42"}` {
			t.Errorf("webhook result: %s", out)
		}
		if s, _, _ := anon.do("POST", "/flows/trigger/"+id, map[string]any{}); s != 404 {
			t.Errorf("wrong method: %d", s)
		}
		async := makeFlow(c, map[string]any{"name": "Async", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "POST", "async": true}},
			op("note", "item-create", map[string]any{"collection": "audit", "permissions": "$full", "payload": map[string]any{"note": "async {{ $trigger.body.n }}"}}))
		if out := anon.ok("POST", "/flows/trigger/"+async, map[string]any{"n": 7}); string(out) != "null" {
			t.Errorf("async answered %s", out)
		}
		eventually(t, "async run", func() bool {
			r := runsOf(c, async)
			return len(r) == 1 && r[0].Status == "success"
		})
		c.ok("PATCH", "/flows/"+id, map[string]any{"status": "inactive"})
		eventually(t, "inactive flow refused", func() bool { s, _, _ := anon.do("GET", "/flows/trigger/"+id, nil); return s == 404 })
	})

	t.Run("schedule", func(t *testing.T) {
		id := makeFlow(c, map[string]any{"name": "Every second", "trigger": "schedule", "status": "active", "options": map[string]any{"cron": "* * * * * *"}},
			op("tick", "log", map[string]any{"message": "tick"}))
		eventually(t, "two scheduled runs", func() bool { return len(runsOf(c, id)) >= 2 })
		c.ok("PATCH", "/flows/"+id, map[string]any{"status": "inactive"})
	})

	t.Run("another flow and iteration", func(t *testing.T) {
		child := makeFlow(c, map[string]any{"name": "Double", "trigger": "operation", "status": "active"},
			op("double", "exec", map[string]any{"code": "module.exports = async function (data) { return data.$trigger.value * 2 }"}))
		parent := makeFlow(c, map[string]any{"name": "Fan out", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "POST"}},
			op("each", "trigger", map[string]any{"flow": child, "payload": "{{ $trigger.body.numbers }}", "iterationMode": "serial"}))
		out := c.ok("POST", "/flows/trigger/"+parent, map[string]any{"numbers": []int{1, 2, 3}})
		if string(out) != "[2,4,6]" {
			t.Errorf("trigger result: %s", out)
		}
		// Parallel gives the same results in order.
		c.ok("PATCH", "/operations/"+opID(c, parent, "each"), map[string]any{"options": map[string]any{"flow": child, "payload": "{{ $trigger.body.numbers }}", "iterationMode": "parallel"}})
		eventually(t, "parallel result", func() bool {
			return string(c.ok("POST", "/flows/trigger/"+parent, map[string]any{"numbers": []int{5, 6}})) == "[10,12]"
		})
	})

	t.Run("manual", func(t *testing.T) {
		id := makeFlow(c, map[string]any{"name": "Publish", "trigger": "manual", "status": "active",
			"options": map[string]any{"collections": []string{"articles"}, "requireConfirmation": true}},
			op("publish", "item-update", map[string]any{"collection": "articles", "permissions": "$full", "key": "{{ $trigger.body.keys }}",
				"payload": map[string]any{"status": "published"}}))
		u := user("editor@example.com")
		// Studio users can see manual flows to show their buttons.
		var visible []struct{ ID, Trigger string }
		_ = json.Unmarshal(u.ok("GET", "/flows?fields=id,trigger,name,options", nil), &visible)
		if len(visible) != 1 || visible[0].ID != id {
			t.Errorf("manual flows visible to an editor: %+v", visible)
		}
		if out := u.ok("POST", "/flows/trigger/"+id, map[string]any{"collection": "articles", "keys": []any{1}}); string(out) != `["1"]` {
			t.Errorf("manual result: %s", out)
		}
		var a struct{ Status string }
		_ = json.Unmarshal(c.ok("GET", "/items/articles/1", nil), &a)
		if a.Status != "published" {
			t.Errorf("manual flow didn't publish: %+v", a)
		}
		if s, _, _ := (client{t, c.url, ""}).do("POST", "/flows/trigger/"+id, map[string]any{"collection": "articles", "keys": []any{1}}); s != 403 {
			t.Errorf("anonymous manual run: %d", s)
		}
		if s, _, _ := u.do("POST", "/flows/trigger/"+id, map[string]any{"collection": "audit", "keys": []any{1}}); s != 400 {
			t.Errorf("manual run on another collection: %d", s)
		}
		// Editors can't edit flows.
		if s, _, _ := u.do("PATCH", "/flows/"+id, map[string]any{"name": "x"}); s != 403 && s != 404 {
			t.Errorf("editor edited a flow: %d", s)
		}
	})
}

func TestFlowLoopsStop(t *testing.T) {
	c, _ := flowSetup(t)
	makeFlow(c, map[string]any{"name": "Echo", "trigger": "event", "status": "active",
		"options": map[string]any{"type": "action", "scope": []string{"items.create"}, "collections": []string{"audit"}}},
		op("again", "item-create", map[string]any{"collection": "audit", "permissions": "$full", "emitEvents": true, "payload": map[string]any{"note": "echo"}}))
	c.ok("POST", "/items/audit", map[string]any{"note": "start"})
	count := func() int {
		var rows []any
		_ = json.Unmarshal(c.ok("GET", "/items/audit?limit=-1", nil), &rows)
		return len(rows)
	}
	eventually(t, "the loop to stop", func() bool {
		n := count()
		time.Sleep(700 * time.Millisecond)
		return n > 1 && n == count()
	})
	if n := count(); n > 12 {
		t.Errorf("the loop ran %d times", n)
	}
}

func opID(c client, flow, key string) string {
	var ops []struct{ ID string }
	_ = json.Unmarshal(c.ok("GET", `/operations?filter={"_and":[{"flow":{"_eq":"`+flow+`"}},{"key":{"_eq":"`+key+`"}}]}`, nil), &ops)
	if len(ops) != 1 {
		c.t.Fatalf("operation %s not found", key)
	}
	return ops[0].ID
}

// TestFlowOperations covers each operation (FLW-3) and run logs (FLW-4).
func TestFlowOperations(t *testing.T) {
	c, _ := flowSetup(t)
	t.Setenv("TSUZURI_FLOW_TEST", "from env")
	c.ok("POST", "/items/articles", []any{map[string]any{"title": "One", "status": "draft"}, map[string]any{"title": "Two", "status": "draft"}})

	var seen struct {
		Auth, Body string
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen.Auth, seen.Body = r.Header.Get("Authorization"), string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "echo": ` + string(b) + `}`))
	}))
	t.Cleanup(remote.Close)

	var me struct{ ID string }
	_ = json.Unmarshal(c.ok("GET", "/users/me", nil), &me)

	id := makeFlow(c, map[string]any{"name": "Everything", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "POST", "return": "$all"}},
		op("read", "item-read", map[string]any{"collection": "articles", "permissions": "$full", "key": "1"}, "script"),
		op("script", "exec", map[string]any{"code": `module.exports = async function (data) { return { upper: data.read.title.toUpperCase(), env: data.$env.TSUZURI_FLOW_TEST } }`}, "update"),
		op("update", "item-update", map[string]any{"collection": "articles", "permissions": "$full", "query": map[string]any{"filter": map[string]any{"status": map[string]any{"_eq": "draft"}}},
			"payload": map[string]any{"status": "{{ script.upper }}"}}, "create"),
		op("create", "item-create", map[string]any{"collection": "audit", "permissions": "$full", "payload": map[string]any{"note": "{{ script.env }}"}}, "remove"),
		op("remove", "item-delete", map[string]any{"collection": "articles", "permissions": "$full", "key": "2"}, "mail"),
		op("mail", "mail", map[string]any{"to": "ops@example.com", "subject": "Report for {{ read.title }}", "body": "**Bold** <script>x</script>", "type": "markdown"}, "notify"),
		op("notify", "notification", map[string]any{"recipient": me.ID, "subject": "Flow ran", "message": "All done", "collection": "articles", "item": "1"}, "request"),
		op("request", "request", map[string]any{"url": remote.URL, "method": "POST", "body": `{"n": 1}`,
			"headers": []any{map[string]any{"header": "Authorization", "value": "Bearer remote-secret"}}}, "sign"),
		op("sign", "json-web-token", map[string]any{"operation": "sign", "secret": "jwt-secret", "payload": map[string]any{"sub": "{{ read.id }}"}}, "verify"),
		op("verify", "json-web-token", map[string]any{"operation": "verify", "secret": "jwt-secret", "token": "{{ sign }}"}, "nap"),
		op("nap", "sleep", map[string]any{"milliseconds": 10}, "note"),
		op("note", "log", map[string]any{"message": "done {{ verify.sub }}"}),
	)
	var all map[string]json.RawMessage
	_ = json.Unmarshal(c.ok("POST", "/flows/trigger/"+id, map[string]any{}), &all)
	check := func(key, want string) {
		t.Helper()
		if got := string(all[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	check("script", `{"env":"from env","upper":"ONE"}`)
	check("update", `["1","2"]`)
	check("create", `["1"]`)
	check("remove", `["2"]`)
	check("verify", `{"iat":`+strings.Split(strings.TrimPrefix(string(all["verify"]), `{"iat":`), ",")[0]+`,"sub":1}`)
	if !strings.Contains(string(all["request"]), `"echo":{"n":1}`) || seen.Auth != "Bearer remote-secret" {
		t.Errorf("request: %s (auth %q)", all["request"], seen.Auth)
	}
	var a1 struct{ Status string }
	_ = json.Unmarshal(c.ok("GET", "/items/articles/1", nil), &a1)
	if a1.Status != "ONE" {
		t.Errorf("update: %+v", a1)
	}
	if s, _, _ := c.do("GET", "/items/articles/2", nil); s != 404 && s != 403 {
		t.Errorf("delete: %d", s)
	}
	mails := waitMail(t, "ops@example.com", 1)
	if !strings.Contains(mails[0], "Report for One") {
		t.Errorf("mail: %v", mails)
	}
	for _, m := range testMail.Sent() {
		if m.To == "ops@example.com" && (!strings.Contains(m.HTML, "<strong>Bold</strong>") || strings.Contains(m.HTML, "<script>")) {
			t.Errorf("mail HTML: %q", m.HTML)
		}
	}
	var notes []struct{ Subject string }
	_ = json.Unmarshal(c.ok("GET", `/notifications?filter={"subject":{"_eq":"Flow%20ran"}}`, nil), &notes)
	if len(notes) != 1 {
		t.Errorf("notification: %+v", notes)
	}

	// The run log has every step, with secrets redacted.
	runs := runsOf(c, id)
	if len(runs) != 1 || runs[0].Status != "success" || len(runs[0].Steps) != 12 {
		t.Fatalf("run log: %+v", runs)
	}
	logged, _ := json.Marshal(runs[0])
	for _, secret := range []string{"remote-secret", "jwt-secret"} {
		if strings.Contains(string(logged), secret) {
			t.Errorf("run log leaks %s", secret)
		}
	}

	// Permission modes: an anonymous webhook reading with $trigger gets the
	// public policy, which can't read articles; the reject path catches it.
	guarded := makeFlow(c, map[string]any{"name": "As caller", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "GET"}},
		op("read", "item-read", map[string]any{"collection": "articles", "permissions": "$trigger", "key": "1"}, "", "denied"),
		op("denied", "transform", map[string]any{"json": `{"denied": true, "why": "{{ read.message }}"}`}))
	out := client{t, c.url, ""}.ok("GET", "/flows/trigger/"+guarded, nil)
	if !strings.Contains(string(out), `"denied":true`) {
		t.Errorf("$trigger permissions: %s", out)
	}
	// An unhandled failure answers with the operation's error and is logged.
	failing := makeFlow(c, map[string]any{"name": "Fails", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "GET"}},
		op("boom", "exec", map[string]any{"code": `module.exports = function () { throw new Error("boom") }`}))
	if s, _, msg := c.do("GET", "/flows/trigger/"+failing, nil); s != 500 || !strings.Contains(msg, "boom") {
		t.Errorf("failing flow: %d %s", s, msg)
	}
	if r := runsOf(c, failing); len(r) != 1 || r[0].Status != "failed" || r[0].Steps[0].Error == "" {
		t.Errorf("failed run log: %+v", r)
	}
	// Request URL refuses non-HTTP schemes.
	bad := makeFlow(c, map[string]any{"name": "Bad URL", "trigger": "webhook", "status": "active", "options": map[string]any{"method": "GET"}},
		op("get", "request", map[string]any{"url": "file:///etc/passwd"}))
	if s, _, _ := c.do("GET", "/flows/trigger/"+bad, nil); s != 400 {
		t.Errorf("file URL: %d", s)
	}
	// Accountability "activity" keeps the run without its data.
	quiet := makeFlow(c, map[string]any{"name": "Quiet", "trigger": "webhook", "status": "active", "accountability": "activity", "options": map[string]any{"method": "GET"}},
		op("x", "transform", map[string]any{"json": `{"secret": 1}`}))
	c.ok("GET", "/flows/trigger/"+quiet, nil)
	if r := runsOf(c, quiet); len(r) != 1 || len(r[0].Steps) != 0 || string(r[0].Trigger) != "null" {
		t.Errorf("activity-only run: %+v", r)
	}
}
