//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tsuzuri/internal/auth"
)

type gqlResp struct {
	Status int
	Data   map[string]json.RawMessage
	Errors []struct {
		Message    string
		Extensions map[string]any
	}
}

func gql(t *testing.T, c client, path, query string, vars map[string]any) gqlResp {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, _ := http.NewRequest("POST", c.url+"/api/v1"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if c.tok != "" {
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out gqlResp
	_ = json.NewDecoder(res.Body).Decode(&out)
	out.Status = res.StatusCode
	return out
}

func (g gqlResp) code() string {
	if len(g.Errors) == 0 {
		return ""
	}
	code, _ := g.Errors[0].Extensions["code"].(string)
	return code
}

// TestGraphQL covers what parity can't: per-user row rules through shared
// schemas, token surfaces, GET, permission changes, mutations through
// flows, and subscriptions.
func TestGraphQL(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "notes", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
		map[string]any{"field": "secret", "type": "string"},
		map[string]any{"field": "user_created", "type": "uuid", "meta": map[string]any{"special": []string{"user-created"}}},
	}})
	own := map[string]any{"user_created": map[string]any{"_eq": "$CURRENT_USER"}}
	perms := func() []map[string]any {
		return []map[string]any{
			{"collection": "notes", "action": "read", "fields": []string{"id", "title", "user_created"}, "permissions": own},
			{"collection": "notes", "action": "create", "fields": []string{"title"}},
		}
	}
	ann, _ := userClient(t, c, svc, "ann@example.com", perms())
	bob, bobID := userClient(t, c, svc, "bob@example.com", perms())
	ann.ok("POST", "/items/notes", map[string]any{"title": "Ann's note"})
	bob.ok("POST", "/items/notes", map[string]any{"title": "Bob's note"})

	t.Run("row rules per user through a shared schema", func(t *testing.T) {
		for _, who := range []struct {
			c    client
			want string
		}{{ann, `[{"title":"Ann's note"}]`}, {bob, `[{"title":"Bob's note"}]`}, {ann, `[{"title":"Ann's note"}]`}} {
			r := gql(t, who.c, "/graphql", `{ notes { title } }`, nil)
			if string(r.Data["notes"]) != who.want {
				t.Errorf("notes = %s, want %s (%v)", r.Data["notes"], who.want, r.Errors)
			}
		}
		// A field outside the read rule isn't in the schema.
		if r := gql(t, ann, "/graphql", `{ notes { secret } }`, nil); r.Status != 400 || r.code() != "GRAPHQL_VALIDATION" {
			t.Errorf("hidden field: %d %s", r.Status, r.code())
		}
		// Introspection shows only what the caller may use.
		r := gql(t, ann, "/graphql", `{ __schema { queryType { fields { name } } mutationType { fields { name } } } }`, nil)
		s := string(r.Data["__schema"])
		if !strings.Contains(s, `"notes_by_id"`) || !strings.Contains(s, `"create_notes_item"`) || strings.Contains(s, "update_notes") || strings.Contains(s, "audit") {
			t.Errorf("introspection: %s", s)
		}
	})

	t.Run("token surfaces and GET", func(t *testing.T) {
		_, apiOnly, _ := svc.CreateToken(context.Background(), bobID, auth.TokenRequest{Name: "api only", Surfaces: []string{"api"}})
		if r := gql(t, client{t, c.url, apiOnly}, "/graphql", `{ notes { title } }`, nil); r.Status != 403 {
			t.Errorf("token without the graphql surface: %d", r.Status)
		}
		res, err := http.Get(c.url + "/api/v1/graphql?access_token=" + bob.tok + "&query=" + url.QueryEscape(`{ notes { title } }`))
		if err != nil {
			t.Fatal(err)
		}
		var out gqlResp
		_ = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if res.StatusCode != 200 || string(out.Data["notes"]) != `[{"title":"Bob's note"}]` {
			t.Errorf("GET: %d %s", res.StatusCode, out.Data["notes"])
		}
		res, _ = http.Get(c.url + "/api/v1/graphql?access_token=" + bob.tok + "&query=" + url.QueryEscape(`mutation { create_notes_item(data: {title: "x"}) { title } }`))
		res.Body.Close()
		if res.StatusCode != 405 {
			t.Errorf("mutation over GET: %d", res.StatusCode)
		}
	})

	t.Run("mutations, flows and permission changes", func(t *testing.T) {
		r := gql(t, ann, "/graphql", `mutation { create_notes_item(data: {title: "Second"}) { title user_created } }`, nil)
		if !strings.Contains(string(r.Data["create_notes_item"]), `"title":"Second"`) {
			t.Fatalf("create: %s %v", r.Data, r.Errors)
		}
		// A blocking flow applies to GraphQL writes too.
		makeFlow(c, map[string]any{"name": "No x", "trigger": "event", "status": "active",
			"options": map[string]any{"type": "filter", "scope": []string{"items.create"}, "collections": []string{"notes"}}},
			op("check", "condition", map[string]any{"filter": map[string]any{"$trigger": map[string]any{"payload": map[string]any{"title": map[string]any{"_neq": "x"}}}}}, "", "stop"),
			op("stop", "throw-error", map[string]any{"status": 422, "code": "no_x", "message": "No x."}))
		if r := gql(t, ann, "/graphql", `mutation { create_notes_item(data: {title: "x"}) { title } }`, nil); r.code() != "NO_X" {
			t.Errorf("flow filter: %s %v", r.Data, r.Errors)
		}
		// Admins get update and delete.
		r = gql(t, c, "/graphql", `mutation { update_notes_items(ids: [1, 2], data: {secret: "s"}) { id secret } delete_notes_item(id: 3) { id } }`, nil)
		if string(r.Data["update_notes_items"]) != `[{"id":"1","secret":"s"},{"id":"2","secret":"s"}]` || string(r.Data["delete_notes_item"]) != `{"id":"3"}` {
			t.Errorf("admin mutations: %s %v", r.Data, r.Errors)
		}
		// Granting secret shows it on the next request.
		var pol []struct{ ID json.Number }
		_ = json.Unmarshal(c.ok("GET", `/permissions?filter={"_and":[{"collection":{"_eq":"notes"}},{"action":{"_eq":"read"}}]}&fields=id`, nil), &pol)
		for _, p := range pol {
			c.ok("PATCH", "/permissions/"+p.ID.String(), map[string]any{"fields": []string{"*"}})
		}
		eventually(t, "the schema to change", func() bool {
			r := gql(t, ann, "/graphql", `{ notes { secret } }`, nil)
			return r.Status == 200 && r.Errors == nil
		})
	})

	t.Run("subscriptions", func(t *testing.T) {
		u := "ws" + strings.TrimPrefix(c.url, "http") + "/api/v1/graphql"
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{Subprotocols: []string{"graphql-transport-ws"}})
		if err != nil {
			t.Fatal(err)
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		msgs := make(chan map[string]any, 20)
		go func() {
			for {
				_, b, err := ws.Read(context.Background())
				if err != nil {
					close(msgs)
					return
				}
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				msgs <- m
			}
		}()
		send := func(m map[string]any) { b, _ := json.Marshal(m); _ = ws.Write(ctx, websocket.MessageText, b) }
		next := func(wait time.Duration) map[string]any {
			select {
			case m := <-msgs:
				return m
			case <-time.After(wait):
				return nil
			}
		}
		send(map[string]any{"type": "connection_init", "payload": map[string]any{"access_token": bob.tok}})
		if m := next(2 * time.Second); m == nil || m["type"] != "connection_ack" {
			t.Fatalf("ack: %v", m)
		}
		send(map[string]any{"type": "subscribe", "id": "1", "payload": map[string]any{"query": `subscription { notes_mutated { key event data { title } } }`}})
		time.Sleep(200 * time.Millisecond)
		ann.ok("POST", "/items/notes", map[string]any{"title": "Ann only"}) // Bob can't read it
		bob.ok("POST", "/items/notes", map[string]any{"title": "For Bob"})
		m := next(3 * time.Second)
		b, _ := json.Marshal(m)
		if m == nil || m["type"] != "next" || !strings.Contains(string(b), `"For Bob"`) || !strings.Contains(string(b), `"event":"create"`) {
			t.Fatalf("subscription event: %s", b)
		}
		if extra := next(500 * time.Millisecond); extra != nil {
			b, _ := json.Marshal(extra)
			t.Errorf("unexpected event (Ann's note leaked?): %s", b)
		}
		send(map[string]any{"type": "complete", "id": "1"})
		send(map[string]any{"type": "ping"})
		if m := next(2 * time.Second); m == nil || m["type"] != "pong" {
			t.Errorf("ping: %v", m)
		}
	})
}
