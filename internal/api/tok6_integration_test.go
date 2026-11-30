//go:build integration

package api_test

import (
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

// TestStaticTokenCompatibility is the TOK-6 check: a personal access token
// with default settings works wherever a reference static token does, as
// Authorization: Bearer or ?access_token=, and nowhere it shouldn't.
func TestStaticTokenCompatibility(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "pages", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
	}})
	c.ok("POST", "/items/pages", map[string]any{"title": "Home"})
	var me struct{ ID string }
	_ = json.Unmarshal(c.ok("GET", "/users/me", nil), &me)
	info, tok, err := svc.CreateToken(context.Background(), me.ID, auth.TokenRequest{Name: "static"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(info.Surfaces, ",") != "api,graphql,realtime" {
		t.Errorf("default surfaces: %v", info.Surfaces)
	}
	if !strings.HasPrefix(tok, "tsz_") {
		t.Errorf("token format: %s", tok[:8])
	}
	status := func(req *http.Request) int {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	// REST, both ways.
	bearer, _ := http.NewRequest("GET", c.url+"/api/v1/items/pages", nil)
	bearer.Header.Set("Authorization", "Bearer "+tok)
	query, _ := http.NewRequest("GET", c.url+"/api/v1/items/pages?access_token="+url.QueryEscape(tok), nil)
	if status(bearer) != 200 || status(query) != 200 {
		t.Error("REST with the token")
	}
	// GraphQL, both ways.
	gqlQuery := url.QueryEscape(`{ pages { title } }`)
	g1, _ := http.NewRequest("GET", c.url+"/api/v1/graphql?query="+gqlQuery, nil)
	g1.Header.Set("Authorization", "Bearer "+tok)
	g2, _ := http.NewRequest("GET", c.url+"/api/v1/graphql?query="+gqlQuery+"&access_token="+url.QueryEscape(tok), nil)
	if status(g1) != 200 || status(g2) != 200 {
		t.Error("GraphQL with the token")
	}
	// Realtime with ?access_token= on the handshake.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.url, "http")+"/websocket?access_token="+url.QueryEscape(tok), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := ws.Read(ctx)
	ws.Close(websocket.StatusNormalClosure, "")
	if err != nil || !strings.Contains(string(msg), `"status":"ok"`) {
		t.Errorf("realtime: %s %v", msg, err)
	}
	// A wrong token is 401, never anonymous access.
	bad, _ := http.NewRequest("GET", c.url+"/api/v1/items/pages?access_token=tsz_nope_nope", nil)
	if s := status(bad); s != 401 {
		t.Errorf("bad token: %d", s)
	}
	// A token limited to the API can't use GraphQL.
	_, apiOnly, _ := svc.CreateToken(context.Background(), me.ID, auth.TokenRequest{Name: "api", Surfaces: []string{"api"}})
	g3, _ := http.NewRequest("GET", c.url+"/api/v1/graphql?query="+gqlQuery, nil)
	g3.Header.Set("Authorization", "Bearer "+apiOnly)
	if s := status(g3); s != 403 {
		t.Errorf("api-only token on GraphQL: %d", s)
	}
}
