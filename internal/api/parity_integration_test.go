//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/items"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

func TestMain(m *testing.M) { testpg.Main(m) }

const fixture = "../../test/parity/fixture/"

// reference loads Harbor Commons's schema, rows and access rules, as Directus served
// them when the goldens were recorded.
func reference(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool := testpg.DB(t)
	raw, err := os.ReadFile(fixture + "schema.snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := schema.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := schema.Apply(ctx, tx, snap, schema.Options{Origin: "import"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fixture + "data.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(data)); err != nil {
		t.Fatalf("load data: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return paritykit.LoadAccess(ctx, tx, fixture)
	}); err != nil {
		t.Fatalf("load access: %v", err)
	}
	return pool
}

// server starts the v2 API over pool.
func server(t *testing.T, pool *pgxpool.Pool) (*httptest.Server, *auth.Service) {
	t.Helper()
	box, err := auth.NewBox(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &auth.Service{DB: pool, Box: box}
	app := &api.App{DB: pool, Auth: svc, Project: "Parity", Version: "test", Key: []byte("cursor-key")}
	app.Items = &items.Service{Engine: func() *query.Engine {
		e, _ := app.Engine(context.Background())
		return e
	}, Hash: auth.HashPassword}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	return srv, svc
}

// TestParity replays the whole Directus corpus (reads, then writes) over
// HTTP against the v2 API: the step 8 exit gate.
func TestParity(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)

	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	for name, id := range paritykit.Identities {
		_, secret, err := svc.CreateToken(ctx, users[id.Email], auth.TokenRequest{Name: "parity"})
		if err != nil {
			t.Fatalf("token for %s: %v", name, err)
		}
		paritykit.Tokens[name] = secret
	}
	t.Cleanup(func() { paritykit.Tokens = map[string]string{} })

	rows, err := paritykit.Compare("tsuzuri", srv.URL, "../../test/parity/corpus.json", "../../test/parity/golden/directus")
	if err != nil {
		t.Fatal(err)
	}
	counts := paritykit.Count(rows)
	for _, r := range rows {
		if r.Verdict == string(paritykit.Mismatch) {
			t.Errorf("%s: %s", r.Key, r.Detail)
		}
	}
	t.Logf("%d requests: %d match, %d documented differences, %d mismatches", len(rows), counts[paritykit.Match], counts[paritykit.Documented], counts[paritykit.Mismatch])
}

// TestSystemGuards: system collections only through their endpoints, and
// credential columns never.
func TestSystemGuards(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)
	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	_, tok, err := svc.CreateToken(ctx, users["parity-admin@example.com"], auth.TokenRequest{Name: "guards"})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/items/tsuzuri_users":                       403,
		"/items/tsuzuri_sessions":                    403,
		"/users?fields=password":                     403,
		"/users?fields=tfa_secret":                   403,
		`/users?filter={"password":{"_nnull":true}}`: 403,
		"/users?sort=auth_data":                      403,
		"/users?fields=id,email":                     200,
		"/files?fields=id,folder.name&limit=1":       200,
		"/roles?fields=name,users.email&filter[name][_eq]=Shop%20Store%20Manager": 200,
	} {
		req, _ := http.NewRequest("GET", srv.URL+"/api/v1"+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s: status %d, want %d: %s", path, res.StatusCode, want, body)
		}
	}
}

// TestSystemWrites: admins manage roles, policies, access and permissions
// through their endpoints, and the next request sees the change.
func TestSystemWrites(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)
	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	_, admin, err := svc.CreateToken(ctx, users["parity-admin@example.com"], auth.TokenRequest{Name: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	gallery := users["photo-intake@example.com"]
	_, galleryTok, err := svc.CreateToken(ctx, gallery, auth.TokenRequest{Name: "gallery"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tok, method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		}
		req, _ := http.NewRequest(method, srv.URL+"/api/v1"+path, rd)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var env map[string]any
		_ = json.NewDecoder(res.Body).Decode(&env)
		return res.StatusCode, env
	}
	if s, _ := call(galleryTok, "GET", "/items/news_posts?limit=1", nil); s != 403 {
		t.Fatalf("gallery reads events before the grant: %d", s)
	}
	s, env := call(admin, "POST", "/policies", map[string]any{"name": "Articles reader", "app_access": false})
	if s != 200 {
		t.Fatalf("create policy: %d %v", s, env)
	}
	if env["data"] == nil {
		_, dbg := call(admin, "GET", "/policies?limit=1", nil)
		t.Fatalf("policy not read back: %v / %v", env, dbg)
	}
	policy := env["data"].(map[string]any)["id"].(string)
	if s, env = call(admin, "POST", "/permissions", map[string]any{"policy": policy, "collection": "news_posts", "action": "read",
		"fields": []string{"id", "location"}}); s != 200 {
		t.Fatalf("create permission: %d %v", s, env)
	}
	if got := env["data"].(map[string]any)["fields"]; !reflectEqual(got, []any{"id", "location"}) {
		t.Errorf("permission fields read back as %v", got)
	}
	if s, env = call(admin, "POST", "/access", map[string]any{"user": gallery, "policy": policy}); s != 200 {
		t.Fatalf("attach policy: %d %v", s, env)
	}
	if s, env = call(galleryTok, "GET", "/items/news_posts?limit=1&fields=id,location", nil); s != 200 {
		t.Fatalf("gallery after the grant: %d %v", s, env)
	}
	if s, _ = call(galleryTok, "GET", "/items/news_posts?limit=1&fields=created_at", nil); s != 403 {
		t.Errorf("field outside the grant: %d", s)
	}
	s, env = call(admin, "GET", "/policies/"+policy+"?fields=name,permissions.collection,roles.user", nil)
	if s != 200 {
		t.Fatalf("policy with relations: %d %v", s, env)
	}
	if s, _ = call(galleryTok, "POST", "/policies", map[string]any{"name": "self-granted"}); s != 403 {
		t.Errorf("non-admin creates a policy: %d", s)
	}
	if s, env = call(admin, "PATCH", "/users/"+gallery, map[string]any{"status": "suspended"}); s != 200 {
		t.Fatalf("suspend: %d %v", s, env)
	}
	if s, _ = call(galleryTok, "GET", "/items/news_posts?limit=1&fields=id", nil); s != 401 {
		t.Errorf("suspended user's token: %d", s)
	}
}

func reflectEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
