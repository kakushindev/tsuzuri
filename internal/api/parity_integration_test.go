//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/events"
	"tsuzuri/internal/items"
	"tsuzuri/internal/mail"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/storage"
	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

func TestMain(m *testing.M) { testpg.Main(m) }

const fixture = "../../test/parity/fixture/"

// Storage for test servers: local by default; tests may add S3 settings.
var (
	testStorageEnv = map[string]string{}
	testFiles      api.FilesConfig
	testMail       = &mail.Memory{}
	testLogs       = api.NewLogRing(50)
)

// reference loads the Harbor Commons schema, rows and access rules, as the reference CMS served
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
func server(t *testing.T, pool *pgxpool.Pool, opts ...func(*api.App)) (*httptest.Server, *auth.Service) {
	t.Helper()
	box, err := auth.NewBox(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &auth.Service{DB: pool, Box: box}
	dir := t.TempDir()
	locations, err := storage.New(dir, func(k string) string { return testStorageEnv[k] })
	if err != nil {
		t.Fatal(err)
	}
	app := &api.App{DB: pool, Auth: svc, Version: "test", Key: []byte("cursor-key"), Storage: locations,
		StagingDir: filepath.Join(dir, "tus"), CacheDir: filepath.Join(dir, "cache"), Files: testFiles,
		Mail: testMail, Logs: testLogs, Origin: "http://studio.test", Events: events.NewBus(),
		Realtime: api.RealtimeConfig{AuthTimeout: 500 * time.Millisecond},
		Flows:    api.FlowsConfig{ScriptTimeout: 2 * time.Second, RequestAllowPrivate: true, EnvAllow: []string{"TSUZURI_FLOW_TEST"}}}
	listen, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go app.Events.Listen(listen, pool)
	app.Items = &items.Service{Engine: app.CurrentEngine, Hash: auth.HashPassword}
	for _, o := range opts {
		o(app)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	app.StartFlows(listen)
	return srv, svc
}

// TestParity replays the whole reference corpus (reads, then writes) over
// HTTP against the v2 API: the step 8 exit gate.
func TestParity(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)

	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	for name, id := range paritykit.Identities {
		_, secret, err := svc.CreateToken(ctx, users[id.Email], auth.TokenRequest{Name: "parity", Surfaces: []string{"api", "graphql", "realtime", "mcp"}})
		if err != nil {
			t.Fatalf("token for %s: %v", name, err)
		}
		paritykit.Tokens[name] = secret
	}
	t.Cleanup(func() { paritykit.Tokens = map[string]string{} })

	rows, err := paritykit.Compare("tsuzuri", srv.URL, "../../test/parity/corpus.json", "../../test/parity/golden/reference")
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
	// The published compatibility matrix comes from this run.
	if out := os.Getenv("PARITY_MATRIX"); out != "" {
		if err := paritykit.WriteMatrix(out, "tsuzuri", rows); err != nil {
			t.Fatal(err)
		}
	}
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
		"/items/tsuzuri_users":                                          403,
		"/items/tsuzuri_sessions":                                       403,
		"/users?fields=password":                                        403,
		"/users?fields=tfa_secret":                                      403,
		`/users?filter={"password":{"_nnull":true}}`:                    403,
		"/users?sort=auth_data":                                         403,
		"/users?fields=id,email":                                        200,
		"/files?fields=id,folder.name&limit=1":                          200,
		"/roles?fields=name,users.email&filter[name][_eq]=Shop%20Staff": 200,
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
	photos := users["photo-intake@example.com"]
	_, photosTok, err := svc.CreateToken(ctx, photos, auth.TokenRequest{Name: "photos"})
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
	if s, _ := call(photosTok, "GET", "/items/news_posts?limit=1", nil); s != 403 {
		t.Fatalf("photo intake reads news before the grant: %d", s)
	}
	s, env := call(admin, "POST", "/policies", map[string]any{"name": "News reader", "app_access": false})
	if s != 200 {
		t.Fatalf("create policy: %d %v", s, env)
	}
	if env["data"] == nil {
		_, dbg := call(admin, "GET", "/policies?limit=1", nil)
		t.Fatalf("policy not read back: %v / %v", env, dbg)
	}
	policy := env["data"].(map[string]any)["id"].(string)
	if s, env = call(admin, "POST", "/permissions", map[string]any{"policy": policy, "collection": "news_posts", "action": "read",
		"fields": []string{"id", "place"}}); s != 200 {
		t.Fatalf("create permission: %d %v", s, env)
	}
	if got := env["data"].(map[string]any)["fields"]; !reflectEqual(got, []any{"id", "place"}) {
		t.Errorf("permission fields read back as %v", got)
	}
	if s, env = call(admin, "POST", "/access", map[string]any{"user": photos, "policy": policy}); s != 200 {
		t.Fatalf("attach policy: %d %v", s, env)
	}
	if s, env = call(photosTok, "GET", "/items/news_posts?limit=1&fields=id,place", nil); s != 200 {
		t.Fatalf("photo intake after the grant: %d %v", s, env)
	}
	if s, _ = call(photosTok, "GET", "/items/news_posts?limit=1&fields=created_at", nil); s != 403 {
		t.Errorf("field outside the grant: %d", s)
	}
	s, env = call(admin, "GET", "/policies/"+policy+"?fields=name,permissions.collection,roles.user", nil)
	if s != 200 {
		t.Fatalf("policy with relations: %d %v", s, env)
	}
	if s, _ = call(photosTok, "POST", "/policies", map[string]any{"name": "self-granted"}); s != 403 {
		t.Errorf("non-admin creates a policy: %d", s)
	}
	if s, env = call(admin, "PATCH", "/users/"+photos, map[string]any{"status": "suspended"}); s != 200 {
		t.Fatalf("suspend: %d %v", s, env)
	}
	if s, _ = call(photosTok, "GET", "/items/news_posts?limit=1&fields=id", nil); s != 401 {
		t.Errorf("suspended user's token: %d", s)
	}
}

func reflectEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestSettings: public project settings on /server/info, full settings for
// studio users, admin-only updates with validation, and /permissions/me.
func TestSettings(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)
	var users map[string]string
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)
	tok := map[string]string{}
	for _, who := range []string{"parity-admin@example.com", "shop-staff@example.com", "photo-intake@example.com"} {
		_, s, err := svc.CreateToken(ctx, users[who], auth.TokenRequest{Name: "settings"})
		if err != nil {
			t.Fatal(err)
		}
		tok[who] = s
	}
	call := func(who, method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		}
		req, _ := http.NewRequest(method, srv.URL+"/api/v1"+path, rd)
		if who != "" {
			req.Header.Set("Authorization", "Bearer "+tok[who])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var env map[string]any
		_ = json.NewDecoder(res.Body).Decode(&env)
		data, _ := env["data"].(map[string]any)
		return res.StatusCode, data
	}
	s, info := call("", "GET", "/server/info", nil)
	project, _ := info["project"].(map[string]any)
	if s != 200 || project["project_color"] != "#2F5BEA" || project["project_name"] != "Tsuzuri" {
		t.Fatalf("server info: %d %v", s, info)
	}
	if _, has := project["modified_by"]; has {
		t.Error("server info leaks modified_by")
	}
	if s, _ = call("", "GET", "/settings", nil); s != 403 {
		t.Errorf("anonymous settings: %d", s)
	}
	if s, _ = call("photo-intake@example.com", "GET", "/settings", nil); s != 403 {
		t.Errorf("API-only user reads settings: %d", s)
	}
	if s, _ = call("shop-staff@example.com", "GET", "/settings", nil); s != 200 {
		t.Errorf("studio user reads settings: %d", s)
	}
	if s, _ = call("shop-staff@example.com", "PATCH", "/settings", map[string]any{"project_color": "#E5383B"}); s != 403 {
		t.Errorf("non-admin updates settings: %d", s)
	}
	for _, bad := range []map[string]any{{"project_color": "red"}, {"default_appearance": "sepia"}, {"modified_by": nil}, {"project_name": " "}} {
		if s, _ = call("parity-admin@example.com", "PATCH", "/settings", bad); s != 400 {
			t.Errorf("%v accepted: %d", bad, s)
		}
	}
	s, got := call("parity-admin@example.com", "PATCH", "/settings", map[string]any{"project_color": "#E5383B", "project_name": "Harbor Commons",
		"theme_light_overrides": map[string]any{"--theme--border-radius": "4px"}})
	if s != 200 || got["project_color"] != "#E5383B" || got["modified_by"] != users["parity-admin@example.com"] {
		t.Fatalf("update: %d %v", s, got)
	}
	if _, info = call("", "GET", "/server/info", nil); info["project"].(map[string]any)["project_name"] != "Harbor Commons" {
		t.Errorf("server info after update: %v", info)
	}
	_, me := call("shop-staff@example.com", "GET", "/permissions/me", nil)
	cols, _ := me["collections"].(map[string]any)
	if me["admin"] != false || me["app"] != true || cols["shop_coupons"] == nil {
		t.Errorf("shop permissions: %v", me)
	}
	if _, me = call("photo-intake@example.com", "GET", "/permissions/me", nil); me["app"] != false {
		t.Errorf("photo intake app access: %v", me)
	}
	if _, me = call("parity-admin@example.com", "GET", "/permissions/me", nil); me["admin"] != true || me["app"] != true {
		t.Errorf("admin: %v", me)
	}
}
