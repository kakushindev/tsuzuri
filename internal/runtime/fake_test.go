package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/fx/fxtest"
	"go.uber.org/zap"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
)

var (
	editorSession = identity.Principal{Kind: identity.KindSession, AccountID: "a-editor", Email: "editor@example.test", Role: identity.RoleEditor, SessionID: "s-editor"}
	adminSession  = identity.Principal{Kind: identity.KindSession, AccountID: "a-admin", Email: "admin@example.test", Role: identity.RoleAdmin, SessionID: "s-admin"}
	adminToken    = identity.Principal{Kind: identity.KindToken, AccountID: "a-admin", Email: "admin@example.test", Role: identity.RoleAdmin, TokenID: "t-admin"}
)

// fakeIdentity stands in for *identity.Service: cookies "editor"/"admin" and
// bearer "tsz_admin" authenticate; the CSRF token of a session is "csrf-"+SessionID.
type fakeIdentity struct{ calls []string }

func (f *fakeIdentity) Authenticate(_ context.Context, cookie, bearer string) (identity.Principal, error) {
	f.calls = append(f.calls, "authenticate")
	switch {
	case cookie == "" && bearer == "":
		return identity.Principal{Kind: identity.KindAnonymous}, nil
	case cookie == "editor":
		return editorSession, nil
	case cookie == "admin":
		return adminSession, nil
	case bearer == "tsz_admin":
		return adminToken, nil
	}
	return identity.Principal{}, identity.ErrUnauthorized
}

func (f *fakeIdentity) CheckCSRF(p identity.Principal, header string) bool {
	return p.Kind == identity.KindSession && header == "csrf-"+p.SessionID
}

func (f *fakeIdentity) Login(_ context.Context, email, password string) (identity.Session, error) {
	f.calls = append(f.calls, "login")
	switch {
	case email == "limited@example.test":
		return identity.Session{}, identity.RateLimitedError{RetryAfter: 1500 * time.Millisecond}
	case email == editorSession.Email && password == "correct horse battery":
		return identity.Session{Token: "new-session", CSRFToken: "csrf-new", ExpiresAt: time.Now().Add(12 * time.Hour), Principal: editorSession}, nil
	}
	return identity.Session{}, identity.ErrUnauthorized
}

func (f *fakeIdentity) CSRFToken(_ context.Context, p identity.Principal) (string, error) {
	return "csrf-" + p.SessionID, nil
}

func (f *fakeIdentity) Logout(_ context.Context, p identity.Principal) error {
	f.calls = append(f.calls, "logout "+p.SessionID)
	return nil
}

func (f *fakeIdentity) CreateToken(_ context.Context, p identity.Principal, name string, collections []string, expiresAt *time.Time) (identity.Token, string, error) {
	f.calls = append(f.calls, "create token "+name)
	return identity.Token{ID: "t-1", Name: name, Collections: collections, CreatedAt: time.Unix(0, 0).UTC(), ExpiresAt: expiresAt}, "tsz_secret", nil
}

func (f *fakeIdentity) ListTokens(_ context.Context, p identity.Principal, limit int, cursor string) ([]identity.Token, string, error) {
	f.calls = append(f.calls, "list tokens "+cursor)
	next := ""
	if cursor == "" {
		next = "next-page"
	}
	return []identity.Token{{ID: "t-1", Name: "ci", CreatedAt: time.Unix(0, 0).UTC()}}, next, nil
}

func (f *fakeIdentity) RevokeToken(_ context.Context, p identity.Principal, id string) error {
	f.calls = append(f.calls, "revoke "+id)
	if id != "t-1" {
		return identity.ErrNotFound
	}
	return nil
}

func (f *fakeIdentity) ListAccounts(_ context.Context, p identity.Principal, limit int, cursor string) ([]identity.Account, string, error) {
	return nil, "", nil
}

func (f *fakeIdentity) CreateAccount(_ context.Context, p identity.Principal, email string, role identity.Role, password string) (identity.Account, error) {
	f.calls = append(f.calls, "create account "+string(role))
	if email == editorSession.Email {
		return identity.Account{}, identity.ErrConflict
	}
	return identity.Account{ID: "a-new", Email: email, Role: role, CreatedAt: time.Unix(0, 0).UTC()}, nil
}

func (f *fakeIdentity) UpdateAccount(_ context.Context, p identity.Principal, id string, role *identity.Role, disabled *bool) (identity.Account, error) {
	if id == adminSession.AccountID && disabled != nil && *disabled {
		return identity.Account{}, identity.ErrConflict
	}
	if id == "broken" {
		return identity.Account{}, errors.New(`duplicate key value (email)=(someone@example.test)`)
	}
	return identity.Account{ID: id, Email: "x@example.test", Role: identity.RoleEditor, Disabled: disabled != nil && *disabled, CreatedAt: time.Unix(0, 0).UTC()}, nil
}

// testAPI builds a handler without storage or database: only API routes are exercised.
func testAPI(t *testing.T) (*api, *fakeIdentity) {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	lc := fxtest.NewLifecycle(t)
	tele, err := newTelemetry(mode("api"), lc)
	if err != nil {
		t.Fatal(err)
	}
	lc.RequireStart()
	t.Cleanup(lc.RequireStop)
	spec, err := newLiveSpec()
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeIdentity{}
	return &api{auth: fake, spec: spec, tele: tele, log: zap.NewNop(), content: &fakeContent{}, views: &fakeViews{},
		schema: func(context.Context, identity.Principal) (enrollment.Schema, error) {
			return enrollment.Schema{Collections: []enrollment.Collection{}}, nil
		},
	}, fake
}

// call sends one request; headers are name/value pairs.
func call(a http.Handler, method, target, body string, headers ...string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		switch name, value := headers[i], headers[i+1]; {
		case name == "Content-Type" && value == "":
			r.Header.Del(name)
		case name == "Content-Type":
			r.Header.Set(name, value)
		default:
			r.Header.Add(name, value)
		}
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

type testEnvelope struct {
	Meta  responseMeta    `json:"meta"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details struct {
			Fields map[string]string `json:"fields"`
		} `json:"details"`
	} `json:"error"`
}

// expect checks status, the private JSON envelope and (for failures) the error code.
func expect(t *testing.T, w *httptest.ResponseRecorder, status int, code string) testEnvelope {
	t.Helper()
	var keys map[string]json.RawMessage
	var e testEnvelope
	body, _ := io.ReadAll(w.Result().Body)
	if w.Code != status || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "private, no-store" ||
		json.Unmarshal(body, &keys) != nil || len(keys) != 3 || json.Unmarshal(body, &e) != nil ||
		e.Meta.RequestID == "" || e.Meta.RequestID != w.Header().Get("X-Request-ID") {
		t.Fatalf("want %d envelope, got %d %v %s", status, w.Code, w.Header(), body)
	}
	if code == "" {
		if e.Error != nil {
			t.Fatalf("unexpected error: %s", body)
		}
	} else if e.Error == nil || e.Error.Code != code || e.Error.Message == "" || string(e.Data) != "null" {
		t.Fatalf("want %s, got %s", code, body)
	}
	return e
}
