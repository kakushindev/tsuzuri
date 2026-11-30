package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-fuego/fuego"
)

type serverInfo struct {
	Project string `json:"project" validate:"required"`
	Version string `json:"version" validate:"required"`
}

type tokenSummary struct {
	ID     string `json:"id" validate:"required"`
	Name   string `json:"name" validate:"required"`
	Prefix string `json:"prefix" validate:"required"`
}

type createTokenInput struct {
	Name string `json:"name" validate:"required,min=1,max=100"`
}

type fakeItems struct{}

func (fakeItems) List(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("collection") != "organizations" {
		WriteError(w, r, NotFound("Collection not found."))
		return
	}
	WritePage(w, r, []any{map[string]any{"id": "1"}}, Pagination{Limit: 25})
}
func (fakeItems) Read(w http.ResponseWriter, r *http.Request) {
	WriteOK(w, r, http.StatusOK, map[string]any{"id": r.PathValue("id")})
}
func (fakeItems) Create(w http.ResponseWriter, r *http.Request) { WriteOK(w, r, http.StatusOK, nil) }
func (fakeItems) Update(w http.ResponseWriter, r *http.Request) { WriteOK(w, r, http.StatusOK, nil) }
func (fakeItems) Delete(w http.ResponseWriter, r *http.Request) { WriteOK(w, r, http.StatusOK, nil) }

// spike builds the Fuego configuration that step 1 of IMPLEMENTATION.md
// has to prove: typed routes, a hidden generic items route and a merged
// per-caller document.
func spike(t *testing.T) *Server {
	t.Helper()
	s := New("Tsuzuri", "2.0.0-spike")
	fuego.Get(s.F, BasePath+"/server/info", func(c fuego.ContextNoBody) (Envelope[serverInfo], error) {
		return OK(c.Context(), serverInfo{Project: "Tsuzuri", Version: "2"}), nil
	}, fuego.OptionOperationID("serverInfo"), fuego.OptionSummary("Server information"))
	fuego.Get(s.F, BasePath+"/tokens", func(c fuego.ContextNoBody) (PageEnvelope[tokenSummary], error) {
		return Page(c.Context(), []tokenSummary(nil), Pagination{Limit: 25}), nil
	}, fuego.OptionOperationID("listTokens"), fuego.OptionSummary("List my tokens"))
	fuego.Post(s.F, BasePath+"/tokens", func(c fuego.ContextWithBody[createTokenInput]) (Envelope[tokenSummary], error) {
		in, err := c.Body()
		if err != nil {
			return Envelope[tokenSummary]{}, err
		}
		if in.Name == "taken" {
			return Envelope[tokenSummary]{}, Conflict("token_name_taken", "A token with this name exists.", map[string]any{"name": in.Name})
		}
		return OK(c.Context(), tokenSummary{ID: "t1", Name: in.Name, Prefix: "tsz_t1"}), nil
	}, fuego.OptionOperationID("createToken"), fuego.OptionSummary("Create a token"))
	fuego.Get(s.F, BasePath+"/boom", func(c fuego.ContextNoBody) (Envelope[serverInfo], error) {
		return Envelope[serverInfo]{}, os.ErrPermission // an internal error that must not leak
	}, fuego.OptionOperationID("boom"), fuego.OptionSummary("Failing route"))
	s.RegisterItems(fakeItems{})
	return s
}

func collectionDocs(r *http.Request) (map[string]any, map[string]any, error) {
	return map[string]any{
		"/items/organizations": map[string]any{"get": map[string]any{
			"operationId": "listOrganizations", "summary": "List organizations",
			"responses": map[string]any{"200": map[string]any{
				"description": "Organizations page",
				"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Item_organizations"}}},
			}},
		}},
	}, map[string]any{
		"Item_organizations": map[string]any{"type": "object", "properties": map[string]any{
			"id":   map[string]any{"type": "string", "format": "uuid"},
			"name": map[string]any{"type": "string", "nullable": true},
		}},
	}, nil
}

func do(t *testing.T, h http.Handler, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: body is not JSON: %q", method, path, rec.Body.String())
	}
	return rec, out
}

func assertEnvelope(t *testing.T, rec *httptest.ResponseRecorder, body map[string]any, wantError bool) {
	t.Helper()
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"data", "error", "meta"}) {
		t.Fatalf("envelope keys = %v, body %v", keys, body)
	}
	meta := body["meta"].(map[string]any)
	if id := rec.Header().Get("X-Request-ID"); id == "" || meta["requestId"] != id {
		t.Fatalf("meta.requestId %v != X-Request-ID %q", meta["requestId"], id)
	}
	for _, h := range []string{"X-Powered-By", "Server-Timing"} {
		if v := rec.Header().Get(h); v != "" {
			t.Fatalf("framework header %s leaked: %q", h, v)
		}
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if wantError {
		if body["data"] != nil || body["error"] == nil {
			t.Fatalf("error envelope = %v", body)
		}
	} else if body["error"] != nil {
		t.Fatalf("success envelope has error: %v", body)
	}
}

func TestResponsesUseEnvelope(t *testing.T) {
	h := spike(t).Handler()

	rec, body := do(t, h, "GET", BasePath+"/server/info", "")
	assertEnvelope(t, rec, body, false)
	if body["data"].(map[string]any)["project"] != "Tsuzuri" {
		t.Fatalf("data = %v", body["data"])
	}

	rec, body = do(t, h, "GET", BasePath+"/tokens", "")
	assertEnvelope(t, rec, body, false)
	if d, ok := body["data"].([]any); !ok || len(d) != 0 {
		t.Fatalf("empty page data = %#v", body["data"])
	}
	if _, ok := body["meta"].(map[string]any)["pagination"]; !ok {
		t.Fatal("page without meta.pagination")
	}

	// Fuego's own validation error must come out in our envelope.
	rec, body = do(t, h, "POST", BasePath+"/tokens", `{"name":""}`)
	assertEnvelope(t, rec, body, true)
	if rec.Code != http.StatusBadRequest || body["error"].(map[string]any)["code"] != "validation_failed" {
		t.Fatalf("validation error = %d %v", rec.Code, body)
	}
	// Malformed JSON and unknown fields are invalid payloads.
	for _, in := range []string{`{`, `{"name":"x","extra":1}`} {
		rec, body = do(t, h, "POST", BasePath+"/tokens", in)
		assertEnvelope(t, rec, body, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d %v", in, rec.Code, body)
		}
	}

	rec, body = do(t, h, "POST", BasePath+"/tokens", `{"name":"taken"}`)
	assertEnvelope(t, rec, body, true)
	if rec.Code != http.StatusConflict || body["error"].(map[string]any)["details"].(map[string]any)["name"] != "taken" {
		t.Fatalf("conflict = %d %v", rec.Code, body)
	}

	rec, body = do(t, h, "GET", BasePath+"/boom", "")
	assertEnvelope(t, rec, body, true)
	msg := body["error"].(map[string]any)["message"].(string)
	if rec.Code != 500 || strings.Contains(msg, "permission") {
		t.Fatalf("internal error leaked or wrong status: %d %q", rec.Code, msg)
	}

	// Generic item routes work for any collection name and keep the envelope.
	rec, body = do(t, h, "GET", BasePath+"/items/organizations", "")
	assertEnvelope(t, rec, body, false)
	rec, body = do(t, h, "GET", BasePath+"/items/nope", "")
	assertEnvelope(t, rec, body, true)
	if rec.Code != 404 {
		t.Fatalf("unknown collection status %d", rec.Code)
	}
	rec, body = do(t, h, "GET", BasePath+"/items/organizations/abc", "")
	assertEnvelope(t, rec, body, false)
	if body["data"].(map[string]any)["id"] != "abc" {
		t.Fatalf("item read = %v", body)
	}
}

func TestSpec(t *testing.T) {
	s := spike(t)
	req := httptest.NewRequest("GET", BasePath+"/openapi.json", nil)
	doc, err := s.Spec(req, collectionDocs)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if dir := os.Getenv("TSUZURI_SPEC_OUT"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "spike.openapi.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text := string(raw)

	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi = %v", doc["openapi"])
	}
	if strings.Contains(text, "HTTPError") {
		t.Fatal("spec still references Fuego's HTTPError")
	}
	if strings.Contains(text, `"nullable"`) {
		t.Fatal("3.0 nullable keyword left in a 3.1 document")
	}
	for _, leak := range []string{"#### Controller", "internal/api.", "Fuego Cheatsheet", `"summary": "func`} {
		if strings.Contains(text, leak) {
			t.Fatalf("spec leaks Go internals or Fuego boilerplate: %q", leak)
		}
	}
	if strings.Contains(text, "swagger") {
		t.Fatal("Fuego spec/UI route leaked into the document")
	}

	paths := doc["paths"].(map[string]any)
	if _, ok := paths[BasePath+"/items/{collection}"]; ok {
		t.Fatal("generic items route is visible; it must be hidden")
	}
	if _, ok := paths[BasePath+"/items/organizations"]; !ok {
		t.Fatal("per-caller collection path was not merged")
	}

	// Component names for generics must be stable and readable.
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	names := make([]string, 0, len(schemas))
	for n := range schemas {
		names = append(names, n)
	}
	slices.Sort(names)
	t.Logf("component names: %v", names)
	for _, want := range []string{"Envelope_api.serverInfo", "PageEnvelope_api.tokenSummary", "ErrorEnvelope", "Item_organizations"} {
		if _, ok := schemas[want]; !ok {
			t.Errorf("missing component %q (have %v)", want, names)
		}
	}

	// Every response: closed envelope with X-Request-ID; errors use ErrorEnvelope.
	for path, item := range paths {
		for method, op := range item.(map[string]any) {
			for status, resp := range op.(map[string]any)["responses"].(map[string]any) {
				r := resp.(map[string]any)
				h, _ := r["headers"].(map[string]any)["X-Request-ID"].(map[string]any)
				if h == nil || h["required"] != true {
					t.Errorf("%s %s %s: missing required X-Request-ID header", method, path, status)
				}
				if status[0] >= '4' && !strings.Contains(mustJSON(r), "#/components/schemas/ErrorEnvelope") {
					t.Errorf("%s %s %s: error response doesn't use ErrorEnvelope", method, path, status)
				}
			}
		}
	}
	env := schemas["Envelope_api.serverInfo"].(map[string]any)
	if env["additionalProperties"] != false || env["properties"].(map[string]any)["error"].(map[string]any)["type"] != "null" {
		t.Fatalf("success envelope not closed / error not null: %v", env)
	}
	errEnv := schemas["ErrorEnvelope"].(map[string]any)
	if errEnv["properties"].(map[string]any)["data"].(map[string]any)["type"] != "null" {
		t.Fatalf("error envelope data not null: %v", errEnv)
	}

	// The merged document must load and validate as OpenAPI (kin-openapi is
	// 3.0-oriented; the contracts check runs a real 3.1 linter on the export).
	loader := openapi3.NewLoader()
	if _, err := loader.LoadFromData(raw); err != nil {
		t.Fatalf("merged spec doesn't load: %v", err)
	}
}

func TestSpecIsPerRequestCopy(t *testing.T) {
	s := spike(t)
	req := httptest.NewRequest("GET", "/", nil)
	if _, err := s.Spec(req, collectionDocs); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Spec(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["paths"].(map[string]any)[BasePath+"/items/organizations"]; ok {
		t.Fatal("a previous caller's collection paths leaked into another caller's document")
	}
	clash := func(*http.Request) (map[string]any, map[string]any, error) {
		return map[string]any{"/server/info": map[string]any{}}, nil, nil
	}
	if _, err := s.Spec(req, clash); err == nil {
		t.Fatal("a collection path that collides with a system route must be refused")
	}
}

func TestRequestIDIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id := newRequestID()
		if len(id) != 36 || seen[id] {
			t.Fatalf("bad or duplicate request ID %q", id)
		}
		seen[id] = true
	}
	if RequestID(context.Background()) != "" {
		t.Fatal("request ID outside a request should be empty")
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
