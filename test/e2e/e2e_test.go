//go:build e2e

// Package e2e tests the built binary end to end: migrations, the operator
// CLI, the least-privilege runtime role and the v2 HTTP surface, then the
// whole reference parity corpus over the running server.
//
//	LC_ALL=C go test -tags e2e ./test/e2e/
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

func TestMain(m *testing.M) { testpg.Main(m) }

// extraEnv is added to the API's environment by setup (storage settings).
var extraEnv []string

const (
	root    = "../../"
	fixture = root + "test/parity/fixture/"
	secret  = "e2e-instance-key-32-bytes-long!!"
)

type env struct {
	t        *testing.T
	bin, dir string
	owner    string // owner connection string
	runtime  string // runtime role connection string
	base     string // http://127.0.0.1:port
	studio   string // studio build directory
	pool     *pgxpool.Pool
}

// run executes the binary with the owner credential.
func (e *env) run(stdin string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Env = append(os.Environ(), "DATABASE_URL="+e.owner, "TSUZURI_SECRET_KEY="+secret, "OTEL_EXPORTER_OTLP_ENDPOINT=")
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("tsuzuri %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// setup builds the binary, loads the fixture and starts the API. With
// managed, the API runs as the database owner (schema editing allowed, as in
// development); otherwise as the locked-down runtime role (production).
func setup(t *testing.T, studioDir string, managed ...bool) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{t: t, dir: t.TempDir()}
	e.bin = filepath.Join(e.dir, "tsuzuri")
	if out, err := exec.Command("go", "build", "-o", e.bin, root+"cmd/tsuzuri").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	name := testpg.Database(t)
	e.owner = testpg.URL(name)
	e.runtime = fmt.Sprintf("postgres:///%s?host=%s&user=tsuzuri_runtime&password=e2e-runtime", name, testpg.SocketDir())
	pool, err := pgxpool.New(ctx, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e.pool = pool

	// Owner-side setup, the way an operator does it.
	if out := e.run("", "migrate", "up"); strings.Contains(out, "error") {
		t.Fatal(out)
	}
	// bootstrap refuses once any administrator exists, so it comes first.
	if out := e.run("correct horse battery staple\n", "auth", "bootstrap", "owner@example.com"); !strings.Contains(out, "created administrator") {
		t.Fatal(out)
	}
	e.run("", "schema", "apply", fixture+"schema.snapshot.json")
	data, err := os.ReadFile(fixture + "data.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(data)); err != nil {
		t.Fatalf("load data: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return paritykit.LoadAccess(ctx, tx, fixture) }); err != nil {
		t.Fatal(err)
	}
	bin, err := testpg.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	psql := exec.Command(filepath.Join(bin, "psql"), "-Xq", "-v", "ON_ERROR_STOP=1", "-d", e.owner, "-f", root+"deploy/runtime-role.sql")
	psql.Env = append(os.Environ(), "TSUZURI_RUNTIME_PASSWORD=e2e-runtime")
	if out, err := psql.CombinedOutput(); err != nil {
		t.Fatalf("runtime role: %v\n%s", err, out)
	}

	// The locked-mode API uses the restricted runtime role.
	studio := studioDir
	if studio == "" {
		studio = filepath.Join(e.dir, "studio")
		_ = os.MkdirAll(filepath.Join(studio, "studio-static"), 0o755)
		_ = os.WriteFile(filepath.Join(studio, "index.html"), []byte("<!doctype html><title>Tsuzuri</title>"), 0o644)
		_ = os.WriteFile(filepath.Join(studio, "studio-static", "app.js"), []byte("console.log(1)"), 0o644)
	}
	dbURL := e.runtime
	if len(managed) > 0 && managed[0] {
		dbURL = e.owner
	}
	e.studio = studio
	e.base = e.start(dbURL, filepath.Join(e.dir, "storage"))
	return e
}

// start runs the API against a database and storage directory, waits until
// it's ready and returns its base URL. It stops when the test ends.
func (e *env) start(dbURL, storage string) string {
	t := e.t
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	base := "http://" + addr
	api := exec.Command(e.bin, "api")
	api.Env = append(append(os.Environ(), extraEnv...), "DATABASE_URL="+dbURL, "TSUZURI_SECRET_KEY="+secret, "HTTP_ADDR="+addr,
		"PUBLIC_ORIGIN="+base, "STUDIO_DIR="+e.studio, "STORAGE_DIR="+storage, "OTEL_EXPORTER_OTLP_ENDPOINT=")
	var log bytes.Buffer
	api.Stdout, api.Stderr = &log, &log
	if err := api.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = api.Process.Signal(os.Interrupt)
		_ = api.Wait()
		if t.Failed() {
			t.Logf("api log:\n%s", log.String())
		}
	})
	deadline := time.Now().Add(15 * time.Second)
	for {
		res, err := http.Get(base + "/readyz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return base
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("api not ready\n%s", log.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type response struct {
	Status int
	Header http.Header
	Data   json.RawMessage
	Error  *struct{ Code, Message string }
}

func do(t *testing.T, c *http.Client, method, url string, body any, header ...string) response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := response{Status: res.StatusCode, Header: res.Header}
	if strings.Contains(url, "/api/v1/") && !strings.HasSuffix(url, "/openapi.json") {
		var env struct {
			Data  json.RawMessage
			Error *struct{ Code, Message string }
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("%s %s: not JSON: %s", method, url, raw)
		}
		out.Data, out.Error = env.Data, env.Error
	} else {
		out.Data = raw
	}
	return out
}

func TestEndToEnd(t *testing.T) {
	e := setup(t, "")
	api := e.base + "/api/v1"
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// The corpus runs first: its goldens assume the fixture rows only.
	t.Run("parity corpus", func(t *testing.T) {
		ctx := context.Background()
		svc := &auth.Service{DB: e.pool}
		var users map[string]string
		raw, _ := os.ReadFile(fixture + "users.json")
		_ = json.Unmarshal(raw, &users)
		for name, id := range paritykit.Identities {
			_, tok, err := svc.CreateToken(ctx, users[id.Email], auth.TokenRequest{Name: "parity", Surfaces: []string{"api", "graphql", "realtime", "mcp"}})
			if err != nil {
				t.Fatal(err)
			}
			paritykit.Tokens[name] = tok
		}
		// the reference SDK's GraphQL client with staticToken() (TOK-6) replays
		// the corpus's GraphQL reads before writes change the data.
		sdk(t, e, "graphql")
		rows, err := paritykit.Compare("tsuzuri", e.base, root+"test/parity/corpus.json", root+"test/parity/golden/reference")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Verdict == string(paritykit.Mismatch) {
				t.Errorf("%s: %s", r.Key, r.Detail)
			}
		}
		c := paritykit.Count(rows)
		t.Logf("%d requests: %d match, %d documented, %d mismatches", len(rows), c[paritykit.Match], c[paritykit.Documented], c[paritykit.Mismatch])
		// The SDK's realtime client: init matches the REST golden, then
		// create and delete events arrive.
		sdk(t, e, "realtime")
	})

	t.Run("studio and probes", func(t *testing.T) {
		for path, want := range map[string]string{"/": "<title>Tsuzuri</title>", "/admin/content/x": "<title>Tsuzuri</title>",
			"/studio-static/app.js": "console.log(1)", "/healthz": `{"status":"ok"}`} {
			r := do(t, plain, "GET", e.base+path, nil)
			if r.Status != 200 || !strings.Contains(string(r.Data), want) {
				t.Errorf("%s: %d %s", path, r.Status, r.Data)
			}
		}
		if r := do(t, plain, "GET", e.base+"/studio-static/missing.js", nil); r.Status != 404 {
			t.Errorf("missing asset: %d", r.Status)
		}
	})

	t.Run("json login", func(t *testing.T) {
		r := do(t, plain, "POST", api+"/auth/login", map[string]any{"email": "owner@example.com", "password": "wrong password here"})
		if r.Status != 401 {
			t.Fatalf("bad password: %d", r.Status)
		}
		r = do(t, plain, "POST", api+"/auth/login", map[string]any{"email": "owner@example.com", "password": "correct horse battery staple"})
		if r.Status != 200 {
			t.Fatalf("login: %d %+v", r.Status, r.Error)
		}
		var tok struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		}
		_ = json.Unmarshal(r.Data, &tok)
		me := do(t, plain, "GET", api+"/users/me?fields=email,role.name", nil, "Authorization", "Bearer "+tok.AccessToken)
		if me.Status != 200 || !strings.Contains(string(me.Data), "owner@example.com") || !strings.Contains(string(me.Data), "Administrator") {
			t.Fatalf("me: %d %s", me.Status, me.Data)
		}
		if me.Header.Get("X-Request-ID") == "" || me.Header.Get("Cache-Control") != "private, no-store" {
			t.Errorf("headers: %v", me.Header)
		}
		t.Run("locked mode rejects schema edits", func(t *testing.T) {
			r := do(t, plain, http.MethodPost, api+"/collections", map[string]any{
				"collection": "locked_mode_probe",
				"schema":     map[string]any{},
			}, "Authorization", "Bearer "+tok.AccessToken)
			if r.Status != http.StatusForbidden || r.Error == nil || r.Error.Code != "schema_locked" {
				t.Fatalf("create collection in locked mode: %d %+v", r.Status, r.Error)
			}
		})
		ref := do(t, plain, "POST", api+"/auth/refresh", map[string]any{"refresh_token": tok.RefreshToken})
		if ref.Status != 200 {
			t.Fatalf("refresh: %d %+v", ref.Status, ref.Error)
		}
		if again := do(t, plain, "POST", api+"/auth/refresh", map[string]any{"refresh_token": tok.RefreshToken}); again.Status != 401 {
			t.Errorf("refresh token reuse: %d", again.Status)
		}
	})

	t.Run("session cookie and csrf", func(t *testing.T) {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		r := do(t, c, "POST", api+"/auth/login", map[string]any{"email": "owner@example.com", "password": "correct horse battery staple", "mode": "session"},
			"Origin", e.base)
		if r.Status != 200 {
			t.Fatalf("session login: %d %+v", r.Status, r.Error)
		}
		if me := do(t, c, "GET", api+"/users/me?fields=email", nil); me.Status != 200 {
			t.Fatalf("cookie me: %d", me.Status)
		}
		folder := map[string]any{"name": "E2E"}
		if r := do(t, c, "POST", api+"/folders", folder, "Origin", "https://evil.example"); r.Status != 403 || r.Error.Code != "csrf" {
			t.Errorf("cross-site write: %d %+v", r.Status, r.Error)
		}
		if r := do(t, c, "POST", api+"/folders", folder, "Origin", e.base); r.Status != 200 {
			t.Errorf("same-origin write: %d %+v", r.Status, r.Error)
		}
		if r := do(t, c, "POST", api+"/auth/logout", nil, "Origin", e.base); r.Status != 200 {
			t.Errorf("logout: %d %+v", r.Status, r.Error)
		}
		if me := do(t, c, "GET", api+"/users/me", nil); me.Status != 401 {
			t.Errorf("after logout: %d", me.Status)
		}
	})

	t.Run("openapi", func(t *testing.T) {
		r := do(t, plain, "GET", api+"/openapi.json", nil)
		if r.Status != 200 || !strings.Contains(string(r.Data), "/items/news_posts") {
			t.Errorf("anonymous spec should list publicly readable collections: %d", r.Status)
		}
	})

}

// sdk runs studio/tests/sdk/check.ts against the instance with the parity
// tokens.
func sdk(t *testing.T, e *env, phase string) {
	t.Helper()
	arg, _ := filepath.Abs(root + "test/parity/golden/reference")
	if phase == "graphql" {
		cases, err := paritykit.SDKCases("tsuzuri", e.base, root+"test/parity/corpus.json", root+"test/parity/golden/reference")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(cases)
		arg = filepath.Join(t.TempDir(), "cases.json")
		if err := os.WriteFile(arg, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tokens, _ := json.Marshal(paritykit.Tokens)
	cmd := exec.Command("node", "--experimental-strip-types", "--no-warnings", "tests/sdk/check.ts", phase, arg)
	cmd.Dir = root + "studio"
	cmd.Env = append(os.Environ(), "SDK_URL="+e.base+"/api/v1", "SDK_WS=ws"+strings.TrimPrefix(e.base, "http")+"/websocket", "SDK_TOKENS="+string(tokens))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("reference SDK %s check: %v\n%s", phase, err, out)
		return
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
