//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

type client struct {
	t   *testing.T
	url string
	tok string
}

func (c client) do(method, path string, body any) (int, json.RawMessage, string) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, c.url+"/api/v1"+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var env struct {
		Data  json.RawMessage
		Error *struct{ Code, Message string }
	}
	_ = json.NewDecoder(res.Body).Decode(&env)
	msg := ""
	if env.Error != nil {
		msg = env.Error.Code + ": " + env.Error.Message
	}
	return res.StatusCode, env.Data, msg
}

func (c client) ok(method, path string, body any) json.RawMessage {
	c.t.Helper()
	s, data, msg := c.do(method, path, body)
	if s != 200 {
		c.t.Fatalf("%s %s: %d %s", method, path, s, msg)
	}
	return data
}

func admin(t *testing.T) (client, *auth.Service) {
	t.Helper()
	ctx := context.Background()
	pool := testpg.DB(t)
	srv, svc := server(t, pool)
	id, err := svc.Bootstrap(ctx, "admin@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	_, tok, err := svc.CreateToken(ctx, id, auth.TokenRequest{Name: "schema"})
	if err != nil {
		t.Fatal(err)
	}
	return client{t, srv.URL, tok}, svc
}

// TestSchemaEditing builds a schema from nothing through the Directus-style
// endpoints, uses it right away, then takes it apart (MOD-1..3).
func TestSchemaEditing(t *testing.T) {
	c, _ := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "store", "meta": map[string]any{"icon": "storefront"}, "schema": nil})
	c.ok("POST", "/collections", map[string]any{"collection": "categories", "meta": map[string]any{"group": "store"}, "schema": map[string]any{}})
	c.ok("POST", "/fields/categories", map[string]any{"field": "name", "type": "string", "schema": map[string]any{"max_length": 64, "is_nullable": false}})

	// Every column type, with a uuid primary key.
	fields := []map[string]any{
		{"field": "id", "type": "uuid", "meta": map[string]any{"special": []string{"uuid"}, "hidden": true}, "schema": map[string]any{"is_primary_key": true}},
		{"field": "title", "type": "string", "meta": map[string]any{"required": true, "interface": "input"}},
		{"field": "body", "type": "text"}, {"field": "tags", "type": "csv", "meta": map[string]any{"special": []string{"cast-csv"}}},
		{"field": "stock", "type": "integer"}, {"field": "views", "type": "bigInteger"}, {"field": "rating", "type": "float"},
		{"field": "price", "type": "decimal", "schema": map[string]any{"numeric_precision": 12, "numeric_scale": 2}},
		{"field": "active", "type": "boolean", "schema": map[string]any{"default_value": true, "is_nullable": false}},
		{"field": "day", "type": "date"}, {"field": "opens", "type": "time"}, {"field": "starts", "type": "dateTime"},
		{"field": "date_created", "type": "timestamp", "meta": map[string]any{"special": []string{"date-created"}}},
		{"field": "extra", "type": "json", "meta": map[string]any{"special": []string{"cast-json"}}},
		{"field": "ref", "type": "uuid"}, {"field": "secret", "type": "hash", "meta": map[string]any{"special": []string{"hash"}}},
		{"field": "category", "type": "integer"},
		{"field": "divider", "type": "alias", "meta": map[string]any{"special": []string{"alias", "no-data"}, "interface": "presentation-divider"}},
	}
	c.ok("POST", "/collections", map[string]any{"collection": "products", "meta": map[string]any{"group": "store", "sort": 2}, "schema": map[string]any{}, "fields": fields})

	// M2O + O2M alias on the other side.
	c.ok("POST", "/fields/categories", map[string]any{"field": "products", "type": "alias", "meta": map[string]any{"special": []string{"o2m"}}})
	rel := c.ok("POST", "/relations", map[string]any{"collection": "products", "field": "category", "related_collection": "categories",
		"meta": map[string]any{"one_field": "products"}, "schema": map[string]any{"on_delete": "SET NULL"}})
	if !strings.Contains(string(rel), `"foreign_key_table":"categories"`) {
		t.Errorf("relation: %s", rel)
	}
	// A relation to a system collection.
	c.ok("POST", "/fields/products", map[string]any{"field": "owner", "type": "uuid", "meta": map[string]any{"special": []string{"user-created"}}})
	c.ok("POST", "/relations", map[string]any{"collection": "products", "field": "owner", "related_collection": "tsuzuri_users"})

	// The engine sees the new schema on the next request.
	cat := c.ok("POST", "/items/categories", map[string]any{"name": "Hoodies"})
	var catRow struct{ ID json.Number }
	_ = json.Unmarshal(cat, &catRow)
	item := c.ok("POST", "/items/products?fields=title,price,tags,active,category.name,owner.email", map[string]any{
		"title": "Zip hoodie", "price": "199000.50", "tags": []string{"warm", "zip"}, "category": catRow.ID, "secret": "s3cret",
	})
	want := `{"active":true,"category":{"name":"Hoodies"},"owner":{"email":"admin@example.com"},"price":"199000.50","tags":["warm","zip"],"title":"Zip hoodie"}`
	if !sameJSONText(item, want) {
		t.Errorf("item: %s, want %s", item, want)
	}
	if got := c.ok("GET", "/items/categories?fields=name,products.title", nil); !strings.Contains(string(got), `"products":[{"title":"Zip hoodie"}]`) {
		t.Errorf("o2m: %s", got)
	}

	// Errors.
	for _, bad := range []struct {
		method, path string
		body         any
		status       int
	}{
		{"POST", "/collections", map[string]any{"collection": "products", "schema": map[string]any{}}, 409},
		{"POST", "/collections", map[string]any{"collection": "tsuzuri_x", "schema": map[string]any{}}, 400},
		{"POST", "/fields/products", map[string]any{"field": "title", "type": "string"}, 409},
		{"POST", "/fields/products", map[string]any{"field": "x", "type": "nonsense"}, 400},
		{"POST", "/fields/nope", map[string]any{"field": "x", "type": "string"}, 404},
		{"POST", "/relations", map[string]any{"collection": "products", "field": "title", "related_collection": "categories"}, 400},
		{"DELETE", "/fields/products/id", nil, 400},
		{"PATCH", "/collections/categories", map[string]any{"meta": map[string]any{"group": "categories"}}, 400},
	} {
		if s, _, msg := c.do(bad.method, bad.path, bad.body); s != bad.status {
			t.Errorf("%s %s: %d %s, want %d", bad.method, bad.path, s, msg, bad.status)
		}
	}

	// Updates: meta, a column change, renaming the display.
	c.ok("PATCH", "/collections/products", map[string]any{"meta": map[string]any{"display_template": "{{title}}", "archive_field": "active"}})
	f := c.ok("PATCH", "/fields/products/title", map[string]any{"meta": map[string]any{"note": "Shown on cards"}, "schema": map[string]any{"max_length": 120}})
	if !strings.Contains(string(f), `"max_length":120`) || !strings.Contains(string(f), `"note":"Shown on cards"`) {
		t.Errorf("field update: %s", f)
	}
	c.ok("PATCH", "/relations/products/category", map[string]any{"schema": map[string]any{"on_delete": "CASCADE"}})

	// Deletes: the o2m alias goes with its relation; the collection takes
	// the relation on the other side with it.
	c.ok("POST", "/collections", map[string]any{"collection": "brands", "schema": map[string]any{}})
	c.ok("POST", "/fields/products", map[string]any{"field": "brand", "type": "integer"})
	c.ok("POST", "/relations", map[string]any{"collection": "products", "field": "brand", "related_collection": "brands"})
	c.ok("DELETE", "/collections/brands", nil) // the referencing column stays, without its constraint
	if got := c.ok("GET", "/fields/products/brand", nil); strings.Contains(string(got), `"foreign_key_table":"brands"`) {
		t.Errorf("constraint survived: %s", got)
	}
	c.ok("DELETE", "/fields/products/category", nil)
	if s, _, _ := c.do("GET", "/fields/categories/products", nil); s != 404 {
		t.Errorf("o2m alias survived its relation: %d", s)
	}
	c.ok("DELETE", "/collections/categories", nil)
	c.ok("DELETE", "/collections/store", nil)
	if got := c.ok("GET", "/collections/products", nil); strings.Contains(string(got), `"group":"store"`) {
		t.Errorf("child kept a deleted group: %s", got)
	}
	if s, _, _ := c.do("GET", "/items/categories", nil); s != 403 && s != 404 {
		t.Errorf("deleted collection still readable: %d", s)
	}
	c.ok("DELETE", "/collections/products", nil)
}

func sameJSONText(a json.RawMessage, b string) bool {
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal([]byte(b), &y)
	return reflectEqual(x, y)
}

// TestUsersAndTranslations: admins create users with passwords that work,
// passwords are never readable, and translations are readable by studio
// users but writable by admins only.
func TestUsersAndTranslations(t *testing.T) {
	c, _ := admin(t)
	role := c.ok("POST", "/roles", map[string]any{"name": "Editors"})
	var roleRow struct{ ID string }
	_ = json.Unmarshal(role, &roleRow)
	pol := c.ok("POST", "/policies", map[string]any{"name": "Editors", "app_access": true})
	var polRow struct{ ID string }
	_ = json.Unmarshal(pol, &polRow)
	c.ok("POST", "/access", map[string]any{"role": roleRow.ID, "policy": polRow.ID})

	if s, _, msg := c.do("POST", "/users", map[string]any{"email": "ed@example.com", "password": "short"}); s != 400 {
		t.Errorf("weak password: %d %s", s, msg)
	}
	u := c.ok("POST", "/users?fields=id,email,role.name", map[string]any{"email": " Ed@Example.com ", "password": "editor password 123",
		"first_name": "Ed", "role": roleRow.ID})
	if !strings.Contains(string(u), `"email":"ed@example.com"`) || !strings.Contains(string(u), `"name":"Editors"`) || strings.Contains(string(u), "argon") {
		t.Errorf("created user: %s", u)
	}
	if s, _, _ := c.do("POST", "/users", map[string]any{"email": "ed@example.com"}); s != 400 {
		t.Errorf("duplicate email: %d", s)
	}
	var user struct{ ID string }
	_ = json.Unmarshal(u, &user)

	login := func(pw string) int {
		s, _, _ := c.do("POST", "/auth/login", map[string]any{"email": "ed@example.com", "password": pw})
		return s
	}
	if s := login("editor password 123"); s != 200 {
		t.Fatalf("new user can't sign in: %d", s)
	}
	c.ok("PATCH", "/users/"+user.ID, map[string]any{"password": "a new password 456"})
	if login("editor password 123") != 401 || login("a new password 456") != 200 {
		t.Error("password change didn't take")
	}
	if s, _, _ := c.do("GET", "/users?fields=password", nil); s != 403 {
		t.Errorf("password readable: %d", s)
	}

	// Translations.
	c.ok("POST", "/translations", map[string]any{"key": "products", "language": "id-ID", "value": "Produk"})
	if s, _, _ := c.do("POST", "/translations", map[string]any{"key": "products", "language": "id-ID", "value": "Lagi"}); s != 400 {
		t.Errorf("duplicate translation: %d", s)
	}
	tok := struct{ AccessToken string `json:"access_token"` }{}
	_, data, _ := c.do("POST", "/auth/login", map[string]any{"email": "ed@example.com", "password": "a new password 456"})
	_ = json.Unmarshal(data, &tok)
	ed := client{t, c.url, tok.AccessToken}
	if got := ed.ok("GET", "/translations?fields=key,value", nil); !strings.Contains(string(got), "Produk") {
		t.Errorf("studio user reads translations: %s", got)
	}
	if s, _, _ := ed.do("POST", "/translations", map[string]any{"key": "x", "language": "en-US", "value": "y"}); s != 403 {
		t.Errorf("non-admin writes translations: %d", s)
	}
	if s, _, _ := ed.do("PATCH", "/users/"+user.ID, map[string]any{"password": "self service 789"}); s != 403 {
		t.Errorf("editor sets a password without the field: %d", s)
	}
}

// TestConditionsEnforced: field conditions apply on write, not just in the form.
func TestConditionsEnforced(t *testing.T) {
	c, _ := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "events", "schema": map[string]any{}, "fields": []map[string]any{
		{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		{"field": "kind", "type": "string"},
		{"field": "status", "type": "string"},
		{"field": "starts", "type": "dateTime", "meta": map[string]any{"conditions": []map[string]any{
			{"name": "events need a date", "rule": map[string]any{"kind": map[string]any{"_eq": "event"}}, "required": true},
			{"name": "frozen when archived", "rule": map[string]any{"status": map[string]any{"_eq": "archived"}}, "readonly": true},
		}}},
	}})
	if s, _, msg := c.do("POST", "/items/events", map[string]any{"kind": "event"}); s != 400 || !strings.Contains(msg, "required") {
		t.Errorf("required by condition: %d %s", s, msg)
	}
	c.ok("POST", "/items/events", map[string]any{"kind": "news"})
	c.ok("POST", "/items/events", map[string]any{"kind": "event", "starts": "2026-12-01T10:00:00", "status": "archived"})
	if s, _, msg := c.do("PATCH", "/items/events/2", map[string]any{"starts": "2026-12-02T10:00:00"}); s != 400 || !strings.Contains(msg, "read-only") {
		t.Errorf("read-only by condition: %d %s", s, msg)
	}
	c.ok("PATCH", "/items/events/2", map[string]any{"status": "draft", "starts": "2026-12-02T10:00:00"})
	if s, _, msg := c.do("PATCH", "/items/events/2", map[string]any{"starts": nil}); s != 400 {
		t.Errorf("clearing a required-by-condition field: %d %s", s, msg)
	}
}
