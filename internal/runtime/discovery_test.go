package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"tsuzuri/contracts"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
)

func checkDiscovery(t *testing.T, a api) {
	const schemaPath, specPath = "/api/v1/schema", "/api/v1/openapi.json"
	// Rejected credentials never fall back to anonymous; a rejected session cookie is expired.
	for _, path := range []string{schemaPath, specPath} {
		for _, h := range [][2]string{{"Authorization", "Bearer invalid"}, {"Authorization", ""}, {"Authorization", "Basic dXNlcjpwYXNz"}, {"Cookie", "tsuzuri_session=expired"}, {"Cookie", `other=ok; tsuzuri_session="broken`}} {
			w := call(&a, "GET", path, "", h[0], h[1])
			expect(t, w, 401, "unauthorized")
			if cleared := strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0"); cleared != (h[0] == "Cookie") {
				t.Fatalf("%s %v: Set-Cookie %q", path, h, w.Header().Get("Set-Cookie"))
			}
		}
		w := call(&a, "POST", path, "")
		if expect(t, w, 405, "method_not_allowed"); w.Header().Get("Allow") != "GET" {
			t.Fatalf("missing Allow on %s", path)
		}
	}

	var spec struct {
		OpenAPI    string                    `json:"openapi"`
		Paths      map[string]map[string]any `json:"paths"`
		Components map[string]map[string]any `json:"components"`
	}
	w := call(&a, "GET", specPath, "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &spec) != nil || spec.OpenAPI != "3.1.0" {
		t.Fatalf("unexpected live document: %d %s", w.Code, w.Body)
	}
	if got := operations(spec.Paths); !slices.Equal(got, []string{"GET /api/v1/openapi.json", "GET /api/v1/schema", "POST /api/v1/session"}) {
		t.Fatalf("anonymous operations: %v", got)
	}
	for kind, name := range map[string]string{"schemas": "Token", "parameters": "Csrf", "responses": "Conflict"} {
		if _, ok := spec.Components[kind][name]; ok {
			t.Fatalf("unreachable component %s/%s served to anonymous", kind, name)
		}
	}

	var seen []identity.Principal
	a.schema = func(_ context.Context, p identity.Principal) (enrollment.Schema, error) {
		seen = append(seen, p)
		return enrollment.Schema{Collections: []enrollment.Collection{}}, nil
	}
	e := expect(t, call(&a, http.MethodGet, schemaPath, "", "Cookie", "unrelated=ok"), 200, "")
	if string(e.Data) != `{"collections":[]}` {
		t.Fatalf("unexpected anonymous schema: %s", e.Data)
	}
	expect(t, call(&a, http.MethodGet, schemaPath, "", "Authorization", "Bearer tsz_admin"), 200, "")
	if len(seen) != 2 || seen[0].Kind != identity.KindAnonymous || seen[1].TokenID != adminToken.TokenID {
		t.Fatalf("schema not loaded for the authenticated principal: %+v", seen)
	}
	a.schema = func(context.Context, identity.Principal) (enrollment.Schema, error) {
		return enrollment.Schema{}, errors.New("private_table")
	}
	w = call(&a, "GET", schemaPath, "")
	if expect(t, w, 503, "schema_unavailable"); strings.Contains(w.Body.String(), "private_table") {
		t.Fatal("catalog error leaked")
	}
}

func operations(paths map[string]map[string]any) []string {
	var out []string
	for path, item := range paths {
		for method := range item {
			if operationKeys[method] {
				out = append(out, strings.ToUpper(method)+" "+path)
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestLiveSpecMatchesRoutes(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(contracts.Live(), &doc); err != nil {
		t.Fatal(err)
	}
	var routed []string
	for path, ops := range routes {
		for method := range ops {
			routed = append(routed, method+" "+path)
		}
	}
	slices.Sort(routed)
	if documented := operations(doc.Paths); !slices.Equal(documented, routed) {
		t.Fatalf("live.json documents %v, router serves %v", documented, routed)
	}
}

func TestLiveSpecPerPrincipal(t *testing.T) {
	a, _ := testAPI(t)
	for _, tc := range []struct {
		name    string
		headers []string
		want    []string
		absent  []string
	}{
		{"token", []string{"Authorization", "Bearer tsz_admin"}, []string{"GET /api/v1/openapi.json", "GET /api/v1/schema", "GET /api/v1/session"}, []string{"Csrf", "Account", "Token", "View", "Item"}},
		{"editor", []string{"Cookie", "tsuzuri_session=editor"}, []string{"DELETE /api/v1/session", "DELETE /api/v1/tokens/{id}", "DELETE /api/v1/views/{id}", "GET /api/v1/openapi.json", "GET /api/v1/schema", "GET /api/v1/session", "GET /api/v1/tokens", "GET /api/v1/views", "POST /api/v1/session", "POST /api/v1/tokens", "POST /api/v1/views", "PUT /api/v1/views/{id}"}, []string{"Account", "Item"}},
		{"admin", []string{"Cookie", "tsuzuri_session=admin"}, []string{"DELETE /api/v1/session", "DELETE /api/v1/tokens/{id}", "DELETE /api/v1/views/{id}", "GET /api/v1/accounts", "GET /api/v1/openapi.json", "GET /api/v1/schema", "GET /api/v1/session", "GET /api/v1/tokens", "GET /api/v1/views", "PATCH /api/v1/accounts/{id}", "POST /api/v1/accounts", "POST /api/v1/session", "POST /api/v1/tokens", "POST /api/v1/views", "PUT /api/v1/views/{id}"}, []string{"Item"}},
	} {
		w := call(a, "GET", "/api/v1/openapi.json", "", tc.headers...)
		var doc struct {
			Paths      map[string]map[string]any `json:"paths"`
			Components map[string]map[string]any `json:"components"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
		if got := operations(doc.Paths); !slices.Equal(got, tc.want) {
			t.Errorf("%s operations: %v", tc.name, got)
		}
		for _, name := range tc.absent {
			for kind, group := range doc.Components {
				if _, ok := group[name]; ok {
					t.Errorf("%s: unreachable %s/%s served", tc.name, kind, name)
				}
			}
		}
	}
}
