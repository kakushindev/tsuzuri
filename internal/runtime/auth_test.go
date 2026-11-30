package runtime

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const (
	editorCookie = "tsuzuri_session=editor"
	adminCookie  = "tsuzuri_session=admin"
	editorCSRF   = "csrf-s-editor"
	adminCSRF    = "csrf-s-admin"
	origin       = "http://example.com" // httptest.NewRequest host
)

func TestCredentialConflicts(t *testing.T) {
	a, fake := testAPI(t)
	for name, headers := range map[string][]string{
		"cookie and bearer": {"Cookie", editorCookie, "Authorization", "Bearer tsz_admin"},
		"two bearers":       {"Authorization", "Bearer tsz_admin", "Authorization", "Bearer tsz_admin"},
		"two cookies":       {"Cookie", editorCookie + "; tsuzuri_session=admin"},
		"empty bearer":      {"Authorization", "Bearer "},
		"empty cookie":      {"Cookie", "tsuzuri_session="},
		"spaced token":      {"Authorization", "Bearer tsz admin"},
	} {
		fake.calls = nil
		expect(t, call(a, "GET", "/api/v1/session", "", headers...), 401, "unauthorized")
		if len(fake.calls) != 0 {
			t.Errorf("%s: malformed credentials reached the service: %v", name, fake.calls)
		}
	}
	// Each request authenticates exactly once, including on failure paths.
	fake.calls = nil
	expect(t, call(a, "DELETE", "/api/v1/tokens/t-1", "", "Cookie", editorCookie), 403, "csrf_failed")
	if !slices.Equal(fake.calls, []string{"authenticate"}) {
		t.Fatalf("calls: %v", fake.calls)
	}
}

func TestLogin(t *testing.T) {
	a, fake := testAPI(t)
	good := `{"email":"editor@example.test","password":"correct horse battery"}`
	for _, tc := range []struct {
		name, body string
		headers    []string
		status     int
		code       string
		field      string
	}{
		{"no origin", good, nil, 403, "forbidden", ""},
		{"foreign origin", good, []string{"Origin", "https://evil.example"}, 403, "forbidden", ""},
		{"read token", good, []string{"Origin", origin, "Authorization", "Bearer tsz_admin"}, 403, "forbidden", ""},
		{"form body", good, []string{"Origin", origin, "Content-Type", "application/x-www-form-urlencoded"}, 415, "unsupported_media_type", ""},
		{"no content type", good, []string{"Origin", origin, "Content-Type", ""}, 415, "unsupported_media_type", ""},
		{"unknown field", `{"email":"a@b.c","password":"x","remember":true}`, []string{"Origin", origin}, 422, "validation_failed", "remember"},
		{"duplicate field", `{"email":"a@b.c","email":"editor@example.test","password":"x"}`, []string{"Origin", origin}, 422, "validation_failed", "email"},
		{"missing password", `{"email":"a@b.c"}`, []string{"Origin", origin}, 422, "validation_failed", "password"},
		{"null password", `{"email":"a@b.c","password":null}`, []string{"Origin", origin}, 422, "validation_failed", "password"},
		{"wrong type", `{"email":1,"password":"x"}`, []string{"Origin", origin}, 422, "validation_failed", "email"},
		{"trailing data", good + `{}`, []string{"Origin", origin}, 422, "validation_failed", "body"},
		{"array", `[]`, []string{"Origin", origin}, 422, "validation_failed", "body"},
		{"oversized", `{"email":"` + strings.Repeat("a", 16<<10) + `","password":"x"}`, []string{"Origin", origin}, 422, "validation_failed", "body"},
		{"bad credentials", `{"email":"editor@example.test","password":"wrong password!"}`, []string{"Origin", origin}, 401, "unauthorized", ""},
		{"unknown email", `{"email":"nobody@example.test","password":"wrong password!"}`, []string{"Origin", origin}, 401, "unauthorized", ""},
		{"throttled", `{"email":"limited@example.test","password":"correct horse battery"}`, []string{"Origin", origin}, 429, "rate_limited", ""},
	} {
		fake.calls = nil
		w := call(a, "POST", "/api/v1/session", tc.body, tc.headers...)
		e := expect(t, w, tc.status, tc.code)
		if tc.field != "" && e.Error.Details.Fields[tc.field] == "" {
			t.Errorf("%s: no field error for %s: %s", tc.name, tc.field, w.Body)
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: cookie set on failure", tc.name)
		}
		if loggedIn := slices.Contains(fake.calls, "login"); loggedIn != (tc.status == 401 || tc.status == 429) {
			t.Errorf("%s: login called = %v", tc.name, loggedIn)
		}
		if tc.status == 429 && w.Header().Get("Retry-After") != "2" {
			t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
		}
	}
	// Uniform failure: wrong password and unknown email are indistinguishable.
	a1 := call(a, "POST", "/api/v1/session", `{"email":"editor@example.test","password":"wrong password!"}`, "Origin", origin)
	a2 := call(a, "POST", "/api/v1/session", `{"email":"nobody@example.test","password":"wrong password!"}`, "Origin", origin)
	if strings.ReplaceAll(a1.Body.String(), a1.Header().Get("X-Request-ID"), "") != strings.ReplaceAll(a2.Body.String(), a2.Header().Get("X-Request-ID"), "") {
		t.Fatal("login failures are distinguishable")
	}

	w := call(a, "POST", "/api/v1/session", good, "Origin", origin, "Content-Type", "application/json; charset=utf-8")
	e := expect(t, w, 200, "")
	if string(e.Data) != `{"identity":{"accountId":"a-editor","email":"editor@example.test","role":"editor","credential":"session"},"csrfToken":"csrf-new"}` {
		t.Fatalf("login data: %s", e.Data)
	}
	cookie := w.Header().Get("Set-Cookie")
	for _, attr := range []string{"tsuzuri_session=new-session", "Path=/", "Max-Age=43200", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(cookie, attr) {
			t.Fatalf("Set-Cookie %q lacks %s", cookie, attr)
		}
	}
}

func TestSessionAndCSRF(t *testing.T) {
	a, fake := testAPI(t)
	expect(t, call(a, "GET", "/api/v1/session", ""), 401, "unauthorized")
	e := expect(t, call(a, "GET", "/api/v1/session", "", "Cookie", editorCookie), 200, "")
	if string(e.Data) != `{"identity":{"accountId":"a-editor","email":"editor@example.test","role":"editor","credential":"session"},"csrfToken":"csrf-s-editor"}` {
		t.Fatalf("session identity: %s", e.Data)
	}
	e = expect(t, call(a, "GET", "/api/v1/session", "", "Authorization", "Bearer tsz_admin"), 200, "")
	if string(e.Data) != `{"identity":{"accountId":"a-admin","email":"admin@example.test","role":"admin","credential":"read_token"}}` {
		t.Fatalf("token identity: %s", e.Data)
	}

	expect(t, call(a, "DELETE", "/api/v1/session", "", "Cookie", editorCookie), 403, "csrf_failed")
	expect(t, call(a, "DELETE", "/api/v1/session", "", "Cookie", editorCookie, "X-CSRF-Token", adminCSRF), 403, "csrf_failed")
	expect(t, call(a, "DELETE", "/api/v1/session", "", "Cookie", editorCookie, "X-CSRF-Token", editorCSRF, "X-CSRF-Token", editorCSRF), 403, "csrf_failed")
	expect(t, call(a, "DELETE", "/api/v1/session", "", "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	expect(t, call(a, "DELETE", "/api/v1/session", ""), 401, "unauthorized")
	if slices.ContainsFunc(fake.calls, func(c string) bool { return strings.HasPrefix(c, "logout") }) {
		t.Fatal("logout ran without a valid CSRF token")
	}
	w := call(a, "DELETE", "/api/v1/session", "", "Cookie", editorCookie, "X-CSRF-Token", editorCSRF)
	if e := expect(t, w, 200, ""); string(e.Data) != "null" || !slices.Contains(fake.calls, "logout s-editor") {
		t.Fatalf("logout: %s %v", w.Body, fake.calls)
	}
	if c := w.Header().Get("Set-Cookie"); !strings.Contains(c, "tsuzuri_session=;") || !strings.Contains(c, "Max-Age=0") {
		t.Fatalf("cookie not cleared: %q", c)
	}

	w = call(a, "PUT", "/api/v1/session", "", "Cookie", editorCookie)
	if expect(t, w, 405, "method_not_allowed"); w.Header().Get("Allow") != "DELETE, GET, POST" {
		t.Fatalf("Allow = %q", w.Header().Get("Allow"))
	}
}

func TestTokens(t *testing.T) {
	a, fake := testAPI(t)
	w := call(a, "GET", "/api/v1/tokens?limit=2", "", "Cookie", editorCookie)
	var page struct {
		Meta struct {
			Pagination map[string]json.RawMessage `json:"pagination"`
		} `json:"meta"`
		Data []map[string]json.RawMessage `json:"data"`
	}
	expect(t, w, 200, "")
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	p := page.Meta.Pagination
	if string(p["limit"]) != "2" || string(p["nextCursor"]) != `"next-page"` || string(p["hasMore"]) != "true" || len(page.Data) != 1 || string(page.Data[0]["collections"]) != "null" || string(page.Data[0]["expiresAt"]) != "null" {
		t.Fatalf("token page: %s", w.Body)
	}
	if e := expect(t, call(a, "GET", "/api/v1/tokens?cursor=next-page", "", "Cookie", editorCookie), 200, ""); string(e.Data) == "null" {
		t.Fatal("list data must be an array")
	}
	for _, q := range []string{"limit=0", "limit=101", "limit=1.5", "limit=01", "cursor=", "limit=1&limit=2", "sort=name"} {
		expect(t, call(a, "GET", "/api/v1/tokens?"+q, "", "Cookie", editorCookie), 422, "validation_failed")
	}
	expect(t, call(a, "GET", "/api/v1/tokens", "", "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	expect(t, call(a, "GET", "/api/v1/tokens", ""), 401, "unauthorized")
	expect(t, call(a, "POST", "/api/v1/tokens", `{"name":"ci"}`, "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	expect(t, call(a, "POST", "/api/v1/tokens", `{"name":"ci"}`, "Cookie", editorCookie), 403, "csrf_failed")

	e := expect(t, call(a, "POST", "/api/v1/tokens", `{"name":"ci","collections":null,"expiresAt":"2027-01-01T00:00:00Z"}`, "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 200, "")
	if string(e.Data) != `{"token":{"id":"t-1","name":"ci","collections":null,"createdAt":"1970-01-01T00:00:00Z","expiresAt":"2027-01-01T00:00:00Z"},"secret":"tsz_secret"}` {
		t.Fatalf("created token: %s", e.Data)
	}
	for body, field := range map[string]string{`{"name":"ci","expiresAt":"tomorrow"}`: "expiresAt", `{"collections":["articles"]}`: "name", `{"name":null}`: "name", `{"name":"ci","scope":"all"}`: "scope"} {
		if e := expect(t, call(a, "POST", "/api/v1/tokens", body, "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 422, "validation_failed"); e.Error.Details.Fields[field] == "" {
			t.Errorf("%s: missing field error %s", body, field)
		}
	}
	expect(t, call(a, "DELETE", "/api/v1/tokens/t-1", "", "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 200, "")
	expect(t, call(a, "DELETE", "/api/v1/tokens/other", "", "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 404, "not_found")
	expect(t, call(a, "DELETE", "/api/v1/tokens/t-1/extra", "", "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 404, "not_found")
	if !slices.Contains(fake.calls, "revoke t-1") || slices.Contains(fake.calls, "revoke t-1/extra") {
		t.Fatalf("calls: %v", fake.calls)
	}
}

func TestAccounts(t *testing.T) {
	a, _ := testAPI(t)
	expect(t, call(a, "GET", "/api/v1/accounts", "", "Cookie", editorCookie), 403, "forbidden")
	expect(t, call(a, "GET", "/api/v1/accounts", "", "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	w := call(a, "GET", "/api/v1/accounts", "", "Cookie", adminCookie)
	if e := expect(t, w, 200, ""); string(e.Data) != "[]" || e.Meta.Pagination == nil || e.Meta.Pagination.HasMore || e.Meta.Pagination.Limit != 50 {
		t.Fatalf("account page: %s", w.Body)
	}
	create := `{"email":"new@example.test","role":"publisher","password":"long enough password"}`
	expect(t, call(a, "POST", "/api/v1/accounts", create, "Cookie", adminCookie), 403, "csrf_failed")
	expect(t, call(a, "POST", "/api/v1/accounts", create, "Cookie", editorCookie, "X-CSRF-Token", editorCSRF), 403, "forbidden")
	if e := expect(t, call(a, "POST", "/api/v1/accounts", create, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 200, ""); string(e.Data) != `{"id":"a-new","email":"new@example.test","role":"publisher","disabled":false,"createdAt":"1970-01-01T00:00:00Z"}` {
		t.Fatalf("created account: %s", e.Data)
	}
	expect(t, call(a, "POST", "/api/v1/accounts", `{"email":"editor@example.test","role":"editor","password":"long enough password"}`, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 409, "conflict")
	expect(t, call(a, "POST", "/api/v1/accounts", `{"email":"x@example.test","role":"owner","password":"long enough password"}`, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 422, "validation_failed")

	patch := func(id, body string) *testEnvelope {
		e := expect(t, call(a, "PATCH", "/api/v1/accounts/"+id, body, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 200, "")
		return &e
	}
	if e := patch("a-editor", `{"disabled":true}`); !strings.Contains(string(e.Data), `"disabled":true`) {
		t.Fatalf("patched account: %s", e.Data)
	}
	expect(t, call(a, "PATCH", "/api/v1/accounts/a-admin", `{"disabled":true}`, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 409, "conflict")
	for _, body := range []string{`{}`, `{"role":null}`, `{"disabled":"yes"}`, `{"role":"root"}`} {
		expect(t, call(a, "PATCH", "/api/v1/accounts/a-editor", body, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF), 422, "validation_failed")
	}
	w = call(a, "PATCH", "/api/v1/accounts/broken", `{"role":"editor"}`, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF)
	if expect(t, w, 503, "service_unavailable"); strings.Contains(w.Body.String(), "someone@") {
		t.Fatal("service error leaked")
	}
}
