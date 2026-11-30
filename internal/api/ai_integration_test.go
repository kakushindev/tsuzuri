//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"tsuzuri/internal/ai"
	"tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

func call(id, name string, input map[string]any) ai.Reply {
	raw, _ := json.Marshal(input)
	return ai.Reply{Turn: ai.Turn{Role: "assistant", Text: "Working on it.", ToolCalls: []ai.ToolCall{{ID: id, Name: name, Input: raw}}}, InputTokens: 100, OutputTokens: 10}
}

func say(text string) ai.Reply {
	return ai.Reply{Turn: ai.Turn{Role: "assistant", Text: text}, InputTokens: 100, OutputTokens: 10}
}

type assistantView struct {
	ID      string `json:"id"`
	Turns   []struct{ Role, Text string }
	Pending *struct {
		CallID  string         `json:"call_id"`
		Preview map[string]any `json:"preview"`
	}
	Error *struct{ Code, Message string }
}

// TestAI covers AI-1..3 and AI-6 with a stub provider. The step 14 gate:
// an AI write always stops at a confirmation step.
func TestAI(t *testing.T) {
	ctx := context.Background()
	stub := &ai.Stub{}
	pool := testpg.DB(t)
	srv, svc := server(t, pool, func(a *api.App) { a.AIStub = stub })
	adminID, _ := svc.Bootstrap(ctx, "admin@example.com", "correct horse battery staple")
	_, tok, _ := svc.CreateToken(ctx, adminID, auth.TokenRequest{Name: "admin", Surfaces: allSurfaces})
	c := client{t, srv.URL, tok}
	pk := map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}}
	c.ok("POST", "/collections", map[string]any{"collection": "notes", "schema": map[string]any{}, "fields": []any{pk, map[string]any{"field": "title", "type": "string"}}})
	c.ok("POST", "/items/notes", map[string]any{"title": "First"})

	// Providers: keys are write-only.
	var prov struct {
		ID     string `json:"id"`
		KeySet bool   `json:"key_set"`
	}
	_ = json.Unmarshal(c.ok("POST", "/ai/providers", map[string]any{"name": "Test", "kind": "stub", "api_key": "sk-secret-value", "models": []string{"stub-1"}}), &prov)
	if !prov.KeySet || strings.Contains(string(c.ok("GET", "/ai/providers", nil)), "sk-secret") {
		t.Fatalf("provider key: %+v", prov)
	}
	c.ok("PATCH", "/settings", map[string]any{"ai_assistant_enabled": true, "ai_assistant_provider": prov.ID, "ai_assistant_model": "stub-1"})
	status := string(c.ok("GET", "/ai/status", nil))
	if !strings.Contains(status, `"provider":"Test"`) || !strings.Contains(status, "tsuzuri_users") {
		t.Errorf("status: %s", status)
	}

	talk := func(body map[string]any) assistantView {
		t.Helper()
		var v assistantView
		_ = json.Unmarshal(c.ok("POST", "/ai/assistant", body), &v)
		return v
	}
	title := func() string {
		var n struct{ Title string }
		_ = json.Unmarshal(c.ok("GET", "/items/notes/1", nil), &n)
		return n.Title
	}

	t.Run("writes stop for confirmation", func(t *testing.T) {
		stub.Replies = []ai.Reply{
			call("r1", "read_items", map[string]any{"collection": "notes", "query": map[string]any{"fields": "id,title"}}),
			call("w1", "update_items", map[string]any{"collection": "notes", "id": "1", "data": map[string]any{"title": "AI title"}}),
			say("I updated the title."),
		}
		v := talk(map[string]any{"message": "Rename note 1", "context": "notes/1"})
		if v.Pending == nil || v.Pending.CallID != "w1" {
			t.Fatalf("no confirmation step: %+v", v)
		}
		if title() != "First" {
			t.Fatal("the write ran before approval")
		}
		changes, _ := json.Marshal(v.Pending.Preview["changes"])
		if !strings.Contains(string(changes), `"before":"First"`) || !strings.Contains(string(changes), `"after":"AI title"`) {
			t.Errorf("preview: %s", changes)
		}
		// The read ran, and its result reached the model.
		seen, _ := json.Marshal(stub.Seen[1].Turns)
		if !strings.Contains(string(seen), "First") {
			t.Errorf("read result not passed back: %s", seen)
		}
		// A forged or stale decision is refused.
		if s, _, _ := c.do("POST", "/ai/assistant", map[string]any{"conversation": v.ID, "decision": map[string]any{"call_id": "nope", "approve": true}}); s != 409 {
			t.Errorf("forged decision: %d", s)
		}
		v = talk(map[string]any{"conversation": v.ID, "decision": map[string]any{"call_id": "w1", "approve": true}})
		if v.Pending != nil || title() != "AI title" || v.Turns[len(v.Turns)-1].Text != "I updated the title." {
			t.Fatalf("after approval: %+v (title %q)", v, title())
		}
		var acts []struct{ Origin *string }
		_ = json.Unmarshal(c.ok("GET", `/activity?filter={"collection":{"_eq":"notes"}}&sort=-id&limit=1`, nil), &acts)
		if len(acts) != 1 || acts[0].Origin == nil || *acts[0].Origin != "ai-assistant" {
			t.Errorf("activity origin: %+v", acts)
		}
	})

	t.Run("declined and abandoned writes never run", func(t *testing.T) {
		stub.Replies = []ai.Reply{
			call("w2", "update_items", map[string]any{"collection": "notes", "id": "1", "data": map[string]any{"title": "Declined"}}),
			say("OK, I left it."),
		}
		v := talk(map[string]any{"message": "Rename again"})
		v = talk(map[string]any{"conversation": v.ID, "decision": map[string]any{"call_id": "w2", "approve": false}})
		if title() != "AI title" || v.Pending != nil {
			t.Errorf("declined write ran: %q", title())
		}
		last, _ := json.Marshal(stub.Seen[len(stub.Seen)-1].Turns)
		if !strings.Contains(string(last), "declined") {
			t.Errorf("decline not reported to the model: %s", last)
		}
		// Content can't approve a write: a new message declines a pending one.
		stub.Replies = []ai.Reply{call("w3", "create_items", map[string]any{"collection": "notes", "data": map[string]any{"title": "Injected"}}), say("Something else?")}
		v = talk(map[string]any{"message": "Summarize the notes"})
		if v.Pending == nil {
			t.Fatal("create didn't wait")
		}
		talk(map[string]any{"conversation": v.ID, "message": "Never mind"})
		if strings.Contains(string(c.ok("GET", "/items/notes", nil)), "Injected") {
			t.Error("an unapproved create ran")
		}
	})

	t.Run("sharing switches and budgets", func(t *testing.T) {
		stub.Replies = []ai.Reply{call("r2", "read_items", map[string]any{"collection": "users"}), say("Can't.")}
		talk(map[string]any{"message": "List the users"})
		res, _ := json.Marshal(stub.Seen[len(stub.Seen)-1].Turns)
		if !strings.Contains(string(res), "doesn't share") {
			t.Errorf("users reached the model: %s", res)
		}
		c.ok("PATCH", "/settings", map[string]any{"ai_monthly_token_budget": 100})
		stub.Replies = []ai.Reply{say("Hi")}
		v := talk(map[string]any{"message": "Hello"})
		if v.Error == nil || v.Error.Code != "ai_budget" {
			t.Errorf("budget: %+v", v.Error)
		}
		c.ok("PATCH", "/settings", map[string]any{"ai_monthly_token_budget": nil})
		if !strings.Contains(string(c.ok("GET", "/ai/usage", nil)), `"feature":"assistant"`) {
			t.Error("usage not logged")
		}
	})

	t.Run("translation drafts", func(t *testing.T) {
		c.ok("POST", "/collections", map[string]any{"collection": "langs", "schema": map[string]any{}, "fields": []any{
			map[string]any{"field": "code", "type": "string", "schema": map[string]any{"is_primary_key": true}}}})
		c.ok("POST", "/items/langs", []any{map[string]any{"code": "en-US"}, map[string]any{"code": "id-ID"}})
		c.ok("POST", "/collections", map[string]any{"collection": "pages", "schema": map[string]any{}, "fields": []any{pk}})
		c.ok("POST", "/collections", map[string]any{"collection": "pages_translations", "schema": map[string]any{}, "fields": []any{pk,
			map[string]any{"field": "pages_id", "type": "integer"}, map[string]any{"field": "langs_code", "type": "string"},
			map[string]any{"field": "title", "type": "string"}, map[string]any{"field": "body", "type": "text"}}})
		c.ok("POST", "/fields/pages", map[string]any{"field": "translations", "type": "alias", "meta": map[string]any{"special": []string{"translations"}}})
		c.ok("POST", "/relations", map[string]any{"collection": "pages_translations", "field": "pages_id", "related_collection": "pages",
			"meta": map[string]any{"one_field": "translations", "junction_field": "langs_code"}, "schema": map[string]any{"on_delete": "CASCADE"}})
		c.ok("POST", "/relations", map[string]any{"collection": "pages_translations", "field": "langs_code", "related_collection": "langs",
			"meta": map[string]any{"junction_field": "pages_id"}})
		c.ok("POST", "/items/pages", map[string]any{"translations": []any{map[string]any{"langs_code": "en-US", "title": "Hello", "body": "<p>Welcome</p>"}}})
		c.ok("POST", "/items/pages", map[string]any{"translations": []any{map[string]any{"langs_code": "en-US", "title": "Bye", "body": "<p>See you</p>"}}})

		if s, _, _ := c.do("POST", "/ai/translate", map[string]any{"collection": "pages", "item": "1", "from": "en-US"}); s != 403 {
			t.Errorf("translation while off: %d", s)
		}
		c.ok("PATCH", "/settings", map[string]any{"ai_translation_enabled": true, "ai_translation_provider": prov.ID, "ai_translation_model": "stub-1",
			"ai_translation_style": "Use informal Indonesian."})
		stub.Replies = []ai.Reply{say(`{"title": "Halo", "body": "<p>Selamat datang</p>"}`)}
		var out struct{ Drafts map[string]map[string]string }
		_ = json.Unmarshal(c.ok("POST", "/ai/translate", map[string]any{"collection": "pages", "item": "1", "from": "en-US"}), &out)
		if out.Drafts["id-ID"]["title"] != "Halo" || out.Drafts["id-ID"]["body"] != "<p>Selamat datang</p>" {
			t.Fatalf("drafts: %+v", out)
		}
		last := stub.Seen[len(stub.Seen)-1]
		if !strings.Contains(last.System, "informal Indonesian") || len(last.JSONSchema) == 0 || !strings.Contains(last.Turns[0].Text, "id-ID") {
			t.Errorf("translation request: %+v", last)
		}
		// Nothing saved: the editor applies and saves.
		if strings.Contains(string(c.ok("GET", "/items/pages/1?fields=translations.title", nil)), "Halo") {
			t.Error("a draft was saved")
		}
		// Batch: drafts and a notification.
		stub.Replies = []ai.Reply{say(`{"title": "Dah", "body": "<p>Sampai jumpa</p>"}`)}
		if s, _, msg := c.do("POST", "/ai/translate/batch", map[string]any{"collection": "pages", "keys": []string{"2"}, "from": "en-US"}); s != 202 {
			t.Fatalf("batch: %d %s", s, msg)
		}
		eventually(t, "batch drafts", func() bool {
			return strings.Contains(string(c.ok("GET", "/ai/drafts?collection=pages&item=2", nil)), "Dah")
		})
		var drafts []struct{ ID json.Number }
		_ = json.Unmarshal(c.ok("GET", "/ai/drafts?collection=pages&item=2", nil), &drafts)
		c.ok("PATCH", "/ai/drafts/"+drafts[0].ID.String(), map[string]any{"status": "applied"})
		if string(c.ok("GET", "/ai/drafts?collection=pages&item=2", nil)) != "[]" {
			t.Error("applied draft still pending")
		}
		if !strings.Contains(string(c.ok("GET", "/notifications?fields=subject", nil)), "Translations ready") {
			t.Error("no notification")
		}
	})
}
