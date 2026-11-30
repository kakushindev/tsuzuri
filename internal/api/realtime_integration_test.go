//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"tsuzuri/internal/auth"
)

type socket struct {
	t   *testing.T
	ws  *websocket.Conn
	msg chan map[string]any
}

func dial(t *testing.T, base, token string) *socket {
	t.Helper()
	u := "ws" + strings.TrimPrefix(base, "http") + "/websocket"
	if token != "" {
		u += "?access_token=" + token
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close(websocket.StatusNormalClosure, "") })
	s := &socket{t, ws, make(chan map[string]any, 100)}
	// One reader for the socket's lifetime: a cancelled read closes it.
	go func() {
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil {
				close(s.msg)
				return
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			s.msg <- m
		}
	}()
	return s
}

func (s *socket) send(m map[string]any) {
	b, _ := json.Marshal(m)
	if err := s.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		s.t.Fatal(err)
	}
}

// next returns the next message of a type (skipping pings), or nil on timeout.
func (s *socket) next(typ string, wait time.Duration) map[string]any {
	deadline := time.After(wait)
	for {
		select {
		case m, ok := <-s.msg:
			if !ok {
				return nil
			}
			if m["type"] == typ {
				return m
			}
		case <-deadline:
			return nil
		}
	}
}

func TestRealtime(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "posts", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"}, map[string]any{"field": "public", "type": "boolean"},
	}})

	// Handshake auth: without credentials the connection must authenticate.
	anon := dial(t, c.url, "")
	anon.send(map[string]any{"type": "subscribe", "collection": "posts"})
	if m := anon.next("subscription", 400*time.Millisecond); m == nil || m["status"] != "error" {
		t.Errorf("unauthenticated subscribe: %v", m)
	}
	if m := anon.next("auth", 2*time.Second); m == nil || m["status"] != "error" {
		t.Errorf("auth timeout: %v", m)
	}
	// A token without the realtime scope is refused.
	_, apiOnly, _ := svc.CreateToken(context.Background(), c.meID(), auth.TokenRequest{Name: "api only", Surfaces: []string{"api"}})
	if m := dial(t, c.url, apiOnly).next("auth", time.Second); m != nil && m["status"] == "ok" {
		t.Errorf("api-only token on the socket: %v", m)
	}

	adminWS := dial(t, c.url, "")
	adminWS.send(map[string]any{"type": "auth", "access_token": c.tok})
	if m := adminWS.next("auth", time.Second); m == nil || m["status"] != "ok" {
		t.Fatalf("auth: %v", m)
	}
	adminWS.send(map[string]any{"type": "subscribe", "collection": "posts", "query": map[string]any{"fields": []string{"id", "title"}}, "uid": "all"})
	if m := adminWS.next("subscription", time.Second); m == nil || m["event"] != "init" {
		t.Fatalf("init: %v", m)
	}

	// A reader limited to public posts and the title field.
	reader, _ := userClient(t, c, svc, "reader@example.com", []map[string]any{{"collection": "posts", "action": "read",
		"permissions": map[string]any{"public": map[string]any{"_eq": true}}, "fields": []string{"id", "title"}}})
	readerWS := dial(t, c.url, reader.tok)
	if m := readerWS.next("auth", time.Second); m == nil || m["status"] != "ok" {
		t.Fatalf("token in the URL: %v", m)
	}
	readerWS.send(map[string]any{"type": "subscribe", "collection": "posts", "uid": "mine"})
	if m := readerWS.next("subscription", time.Second); m == nil || m["event"] != "init" {
		t.Fatalf("reader init: %v", m)
	}

	c.ok("POST", "/items/posts", map[string]any{"title": "Hidden", "public": false})
	if m := adminWS.next("subscription", 2*time.Second); m == nil || m["event"] != "create" || !strings.Contains(toJSON(m["data"]), "Hidden") {
		t.Fatalf("admin create event: %v", m)
	}
	if m := readerWS.next("subscription", 500*time.Millisecond); m != nil {
		t.Errorf("reader saw a hidden item: %v", m)
	}
	c.ok("POST", "/items/posts", map[string]any{"title": "Visible", "public": true})
	m := readerWS.next("subscription", 2*time.Second)
	if m == nil || m["event"] != "create" || !strings.Contains(toJSON(m["data"]), "Visible") || strings.Contains(toJSON(m["data"]), "public") {
		t.Fatalf("reader create event: %v", m)
	}
	c.ok("PATCH", "/items/posts/2", map[string]any{"title": "Visible!"})
	if m := readerWS.next("subscription", 2*time.Second); m == nil || m["event"] != "update" {
		t.Errorf("update event: %v", m)
	}
	c.ok("DELETE", "/items/posts/1", nil)
	if m := adminWS.event("delete", 2*time.Second); m == nil || toJSON(m["data"]) != `["1"]` {
		t.Errorf("delete event: %v", m)
	}
	// The reader never saw item 1, so it gets no delete for it.
	if m := readerWS.event("delete", 500*time.Millisecond); m != nil {
		t.Errorf("delete of a hidden item leaked: %v", m)
	}

	// Revoking the permission stops events on the next one.
	var perms []struct{ ID json.Number }
	_ = json.Unmarshal(c.ok("GET", "/permissions?filter[collection][_eq]=posts&fields=id", nil), &perms)
	c.ok("DELETE", "/permissions/"+perms[0].ID.String(), nil)
	c.ok("PATCH", "/items/posts/2", map[string]any{"title": "After revoke"})
	if m := readerWS.next("subscription", 700*time.Millisecond); m != nil {
		t.Errorf("event after revoke: %v", m)
	}

	// CRUD over the socket, with the connection's permissions.
	adminWS.send(map[string]any{"type": "items", "action": "create", "collection": "posts", "data": map[string]any{"title": "From socket"}, "uid": "c1"})
	if m := adminWS.next("items", 2*time.Second); m == nil || !strings.Contains(toJSON(m["data"]), "From socket") {
		t.Errorf("socket create: %v", m)
	}
	readerWS.send(map[string]any{"type": "items", "action": "read", "collection": "posts", "uid": "r1"})
	if m := readerWS.next("items", 2*time.Second); m == nil || m["status"] != "error" {
		t.Errorf("socket read without permission: %v", m)
	}
}

func TestPresence(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "docs", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
	}})
	c.ok("POST", "/items/docs", map[string]any{"title": "Plan"})
	c.ok("PATCH", "/users/me", map[string]any{"first_name": "Ada"})
	editor, editorID := userClient(t, c, svc, "ed@example.com", []map[string]any{{"collection": "docs", "action": "read", "fields": []string{"*"}}})
	c.ok("PATCH", "/users/"+editorID, map[string]any{"first_name": "Ed"})
	outsider, _ := userClient(t, c, svc, "out@example.com", nil)

	a := dial(t, c.url, c.tok)
	b := dial(t, c.url, editor.tok)
	o := dial(t, c.url, outsider.tok)
	for _, s := range []*socket{a, b, o} {
		s.next("auth", time.Second)
	}
	a.send(map[string]any{"type": "presence", "action": "join", "collection": "docs", "item": "1"})
	a.next("presence", time.Second)
	b.send(map[string]any{"type": "presence", "action": "focus", "collection": "docs", "item": "1", "field": "title"})
	m := a.next("presence", time.Second)
	if m == nil || !strings.Contains(toJSON(m["users"]), `"field":"title","id":"`+editorID+`","name":"Ed"`) || !strings.Contains(toJSON(m["users"]), "Ada") {
		t.Fatalf("presence: %v", m)
	}
	o.send(map[string]any{"type": "presence", "action": "join", "collection": "docs", "item": "1"})
	if m := o.next("presence", time.Second); m == nil || m["status"] != "error" {
		t.Errorf("outsider joined: %v", m)
	}
	b.ws.Close(websocket.StatusNormalClosure, "")
	if m := a.next("presence", 2*time.Second); m == nil || strings.Contains(toJSON(m["users"]), "Ed") {
		t.Errorf("after leave: %v", m)
	}

	// The project switch turns presence off.
	c.ok("PATCH", "/settings", map[string]any{"collaborative_editing": false})
	a.send(map[string]any{"type": "presence", "action": "join", "collection": "docs", "item": "1"})
	if m := a.next("presence", time.Second); m == nil || m["status"] != "error" {
		t.Errorf("presence while switched off: %v", m)
	}
}

// event waits for a subscription event of one kind.
func (s *socket) event(kind string, wait time.Duration) map[string]any {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		m := s.next("subscription", time.Until(deadline))
		if m == nil {
			return nil
		}
		if m["event"] == kind {
			return m
		}
	}
	return nil
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
