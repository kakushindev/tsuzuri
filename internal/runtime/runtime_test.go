package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/zap"
)

func TestGraph(t *testing.T) {
	if err := fx.ValidateApp(Options("api")); err != nil {
		t.Fatal(err)
	}
	if err := fx.ValidateApp(Options("worker")); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestStorageIsolation(t *testing.T) {
	base := t.TempDir()
	root, err := openStorage(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := probe(root); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(root.Name()); err != nil || len(files) != 0 {
		t.Fatalf("probe left files: %v %v", files, err)
	}
	root.Close()
	other := t.TempDir()
	if err := os.Remove(filepath.Join(base, "private")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(base, "private")); err != nil {
		t.Fatal(err)
	}
	if root, err := openStorage(base); err == nil {
		root.Close()
		t.Fatal("accepted a linked private directory")
	}
	if err := os.Mkdir(filepath.Join(base, "inner"), 0700); err != nil {
		t.Fatal(err)
	}
	if disjoint(base, filepath.Join(base, "inner")) {
		t.Fatal("overlapping roots accepted")
	}
	if !disjoint(base, t.TempDir()) {
		t.Fatal("disjoint roots rejected")
	}
}

func TestHandler(t *testing.T) {
	studio, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer studio.Close()
	for file, data := range map[string]string{"index.html": "shell", "studio-static/app.js": "script", ".secret": "hidden"} {
		if err := studio.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := studio.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tele, err := newTelemetry("api", fxtest.NewLifecycle(t))
	if err != nil {
		t.Fatal(err)
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("api " + r.URL.Path)) })
	h := &v2Handler{cors: map[string]bool{"https://app.example.com": true}, api: api, studio: studio,
		ready: func(context.Context) error { return nil }, tele: tele, log: zap.NewNop()}
	get := func(url string, header ...string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, url, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		h.ServeHTTP(w, r)
		return w
	}
	for url, want := range map[string]string{
		"/": "shell", "/admin/content/x": "shell", "/studio-static/app.js": "script",
		"/healthz": `{"status":"ok"}`, "/readyz": `{"status":"ready"}`,
		"/api/v1/items/a": "api /api/v1/items/a", "/assets/abc": "api /assets/abc", "/websocket": "api /websocket",
	} {
		if w := get(url); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s = %d %q", url, w.Code, w.Body.String())
		}
	}
	for _, url := range []string{"/studio-static/../index.html", "/studio-static/.secret", "/studio-static/missing.js"} {
		if w := get(url); w.Code != 404 || strings.Contains(w.Body.String(), "hidden") {
			t.Errorf("unexpected response to %s: %d %s", url, w.Code, w.Body.String())
		}
	}
	if w := get("/api/v1/server/info", "Origin", "https://app.example.com"); w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Error("allowed origin not echoed")
	}
	if w := get("/api/v1/server/info", "Origin", "https://evil.example"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("unknown origin allowed")
	}
	if w := get("/"); w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing")
	}
	h.ready = func(context.Context) error { return errors.New("database unavailable") }
	if w := get("/readyz"); w.Code != 503 || w.Body.String() != `{"status":"unavailable"}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("/healthz"); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestCORSOrigins(t *testing.T) {
	got, err := corsOrigins(" https://app.example.com, http://localhost:5173 ,")
	if err != nil || len(got) != 2 || !got["https://app.example.com"] || !got["http://localhost:5173"] {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"*", "https://app.example.com/", "app.example.com", "ftp://x"} {
		if _, err := corsOrigins(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
