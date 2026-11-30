package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/fx"
)

func TestGraphs(t *testing.T) {
	for _, m := range []string{"api", "worker"} {
		t.Run(m, func(t *testing.T) {
			if err := fx.ValidateApp(Options(m)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalVolumeIsolation(t *testing.T) {
	base := t.TempDir()
	v, err := openVolumes(base)
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	for _, root := range []*os.Root{v.private, v.public} {
		if err := probe(root); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(root.Name())
		if err != nil || len(files) != 0 {
			t.Fatalf("probe left files: %v %v", files, err)
		}
	}
	if err := os.Rename(filepath.Join(base, "public"), filepath.Join(base, "originalPublic")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("private", filepath.Join(base, "public")); err != nil {
		t.Fatal(err)
	}
	if v, err := openVolumes(base); err == nil {
		v.close()
		t.Fatal("accepted private/public alias")
	}
	if disjoint(base, filepath.Join(base, "public")) || disjoint(filepath.Join(base, "public"), filepath.Join(base, "private")) {
		t.Fatal("overlapping roots accepted")
	}
	if !disjoint(base, t.TempDir()) {
		t.Fatal("disjoint roots rejected")
	}
}

func TestAPI(t *testing.T) {
	base, _ := testAPI(t)
	v, err := openVolumes(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	studio, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer studio.Close()
	for _, entry := range []struct {
		root       *os.Root
		file, data string
	}{{studio, "index.html", "shell"}, {v.private, "draft", "classified"}, {v.public, "v1/image.png", "public original"}, {studio, "studio-static/app.js", "script"}} {
		if err := entry.root.MkdirAll(filepath.Dir(entry.file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := entry.root.WriteFile(entry.file, []byte(entry.data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.public.Symlink("../../private/draft", "v1/leak"); err != nil {
		t.Fatal(err)
	}
	a := *base
	a.studio, a.public, a.ready = studio, v.public, func(context.Context) error { return nil }
	t.Run("enrollment discovery", func(t *testing.T) { checkDiscovery(t, a) })
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, url, nil)
		r.Header.Set("X-Request-ID", "client-supplied")
		a.ServeHTTP(w, r)
		return w
	}
	for url, want := range map[string]string{"/": "shell", "/studio-static/app.js": "script", "/assets/v1/image.png": "public original", "/healthz": `{"status":"ok"}`, "/readyz": `{"status":"ready"}`} {
		if w := get(url); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s = %d %q", url, w.Code, w.Body.String())
		}
	}
	for _, url := range []string{"/private/draft", "/index.html", "/studio-static/../index.html", "/assets/v1/leak", "/assets/v1/", "/assets/v1/image.png?width=64", "/assets/%2e%2e/private/draft"} {
		if w := get(url); w.Code != 404 || strings.Contains(w.Body.String(), "classified") {
			t.Errorf("unexpected response to %s: %d %s", url, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		url, code string
		status    int
	}{{"/api/v1/studio/drafts", "not_found", 404}, {"/preview/assets/v1", "unauthorized", 401}} {
		w := get(tc.url)
		var e map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		var meta responseMeta
		var failure responseError
		if err := json.Unmarshal(e["meta"], &meta); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(e["error"], &failure); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || len(e) != 3 || string(e["data"]) != "null" || failure.Code != tc.code || meta.RequestID == "" || meta.RequestID == "client-supplied" || meta.RequestID != w.Header().Get("X-Request-ID") || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("%s: %d %s", tc.url, w.Code, w.Body.String())
		}
	}
	a.ready = func(context.Context) error { return errors.New("database unavailable") }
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
