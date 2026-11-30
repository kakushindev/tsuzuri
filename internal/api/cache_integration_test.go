//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

type cached struct {
	status int
	header http.Header
	body   string
}

func get(t *testing.T, base, path, tok string, header ...string) cached {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/api/v1"+path, nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return cached{res.StatusCode, res.Header, string(b)}
}

func (c cached) data() string {
	var env struct{ Data json.RawMessage }
	_ = json.Unmarshal([]byte(c.body), &env)
	return string(env.Data)
}

// TestResponseCache covers API-7 on both stores: hits and misses, entries
// bound to the caller (row rules per user), auto-purge on writes and
// permission changes, request IDs on hits, skipping, and Cache-Control.
func TestResponseCache(t *testing.T) {
	stores := map[string]func(t *testing.T) *redis.Client{
		"memory": func(*testing.T) *redis.Client { return nil },
		"redis": func(t *testing.T) *redis.Client {
			m := miniredis.RunT(t)
			return redis.NewClient(&redis.Options{Addr: m.Addr()})
		},
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool := testpg.DB(t)
			rc := store(t)
			srv, svc := server(t, pool, func(a *api.App) {
				a.Cache = api.CacheConfig{Enabled: true, AutoPurge: true, TTL: time.Minute, StatusHeader: "X-Cache-Status", SkipAllowed: true,
					Redis: rc, Control: map[string]string{"/server/info": "public, max-age=60"}}
			})
			id, _ := svc.Bootstrap(ctx, "admin@example.com", "correct horse battery staple")
			_, tok, _ := svc.CreateToken(ctx, id, auth.TokenRequest{Name: "c", Surfaces: allSurfaces})
			c := client{t, srv.URL, tok}
			c.ok("POST", "/collections", map[string]any{"collection": "memos", "schema": map[string]any{}, "fields": []any{
				map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
				map[string]any{"field": "title", "type": "string"},
				map[string]any{"field": "user_created", "type": "uuid", "meta": map[string]any{"special": []string{"user-created"}}},
			}})
			own := map[string]any{"user_created": map[string]any{"_eq": "$CURRENT_USER"}}
			perms := []map[string]any{{"collection": "memos", "action": "read", "fields": []string{"*"}, "permissions": own},
				{"collection": "memos", "action": "create", "fields": []string{"title"}}}
			ann, _ := userClient(t, c, svc, "ann@example.com", perms)
			bob, _ := userClient(t, c, svc, "bob@example.com", []map[string]any{{"collection": "memos", "action": "read", "fields": []string{"*"}, "permissions": own},
				{"collection": "memos", "action": "create", "fields": []string{"title"}}})
			ann.ok("POST", "/items/memos", map[string]any{"title": "Ann's"})
			bob.ok("POST", "/items/memos", map[string]any{"title": "Bob's"})

			path := "/items/memos?fields=title&sort=id"
			first := get(t, srv.URL, path, ann.tok)
			second := get(t, srv.URL, path, ann.tok)
			if first.header.Get("X-Cache-Status") != "MISS" || second.header.Get("X-Cache-Status") != "HIT" || first.data() != second.data() {
				t.Fatalf("miss then hit: %s %s / %s %s", first.header.Get("X-Cache-Status"), first.data(), second.header.Get("X-Cache-Status"), second.data())
			}
			// A hit has its own request ID, in the header and the body.
			rid := second.header.Get("X-Request-ID")
			if rid == "" || rid == first.header.Get("X-Request-ID") || !strings.Contains(second.body, rid) {
				t.Errorf("request id on hit: %s / %s", rid, second.body)
			}
			if cc := second.header.Get("Cache-Control"); cc != "private, no-store" {
				t.Errorf("authenticated Cache-Control: %q", cc)
			}
			// Same URL, another user: their own rows, never Ann's entry.
			if b := get(t, srv.URL, path, bob.tok); b.data() != `[{"title":"Bob's"}]` || b.header.Get("X-Cache-Status") != "MISS" {
				t.Errorf("bob: %s %s", b.header.Get("X-Cache-Status"), b.data())
			}
			if a := get(t, srv.URL, path, ann.tok); a.data() != `[{"title":"Ann's"}]` {
				t.Errorf("ann again: %s", a.data())
			}
			// A write purges.
			ann.ok("POST", "/items/memos", map[string]any{"title": "Ann's second"})
			if a := get(t, srv.URL, path, ann.tok); a.header.Get("X-Cache-Status") != "MISS" || a.data() != `[{"title":"Ann's"},{"title":"Ann's second"}]` {
				t.Errorf("after write: %s %s", a.header.Get("X-Cache-Status"), a.data())
			}
			// Skipping on request.
			if a := get(t, srv.URL, path, ann.tok, "Cache-Control", "no-store"); a.header.Get("X-Cache-Status") == "HIT" {
				t.Errorf("skip: %s", a.header.Get("X-Cache-Status"))
			}
			// A permission change purges: Bob loses read access.
			get(t, srv.URL, path, bob.tok)
			var pol []struct{ ID json.Number }
			_ = json.Unmarshal(c.ok("GET", `/permissions?filter={"_and":[{"collection":{"_eq":"memos"}},{"action":{"_eq":"read"}}]}&fields=id`, nil), &pol)
			for _, p := range pol {
				c.ok("DELETE", "/permissions/"+p.ID.String(), nil)
			}
			if b := get(t, srv.URL, path, bob.tok); b.status == 200 {
				t.Errorf("revoked read still served: %d %s", b.status, b.data())
			}
			// Per-route Cache-Control for anonymous reads only.
			if a := get(t, srv.URL, "/server/info", ""); a.header.Get("Cache-Control") != "public, max-age=60" {
				t.Errorf("anonymous rule: %q", a.header.Get("Cache-Control"))
			}
			if a := get(t, srv.URL, "/server/info", tok); a.header.Get("Cache-Control") != "private, no-store" {
				t.Errorf("authenticated rule: %q", a.header.Get("Cache-Control"))
			}
		})
	}
}
