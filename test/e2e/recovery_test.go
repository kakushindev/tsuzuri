//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

// TestRecovery is release gate 8: back up with deploy/backup.sh, wipe the
// database and files, restore with deploy/restore.sh into an empty database,
// then check that revisions, permissions (including tokens issued before the
// backup) and asset bytes survived.
func TestRecovery(t *testing.T) {
	e := setup(t, "")
	e.run("shop-password-0001\n", "auth", "set-password", "shop-staff@example.com")
	login := func(base, email, password string) string {
		body, _ := json.Marshal(map[string]string{"email": email, "password": password})
		res, err := http.Post(base+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			Data struct {
				AccessToken string `json:"access_token"`
			}
		}
		_ = json.NewDecoder(res.Body).Decode(&out)
		if out.Data.AccessToken == "" {
			t.Fatalf("login %s: %d", email, res.StatusCode)
		}
		return out.Data.AccessToken
	}
	call := func(base, token, method, path string, body io.Reader, ct string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, base+path, body)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b
	}
	jsonBody := func(v any) io.Reader { b, _ := json.Marshal(v); return bytes.NewReader(b) }

	// State worth recovering: revisions, a file, and sessions.
	admin := login(e.base, "owner@example.com", "correct horse battery staple")
	shop := login(e.base, "shop-staff@example.com", "shop-password-0001")
	coupon := "/api/v1/items/shop_coupons/" + paritykit.ID("coupon", 1)
	for _, n := range []int{11, 12} {
		if s, b := call(e.base, admin, "PATCH", coupon, jsonBody(map[string]any{"uses_left": n}), "application/json"); s != 200 {
			t.Fatalf("update: %d %s", s, b)
		}
	}
	s, revisionsBefore := call(e.base, admin, "GET", coupon+"/revisions", nil, "")
	if s != 200 || !bytes.Contains(revisionsBefore, []byte(`"uses_left":12`)) {
		t.Fatalf("revisions before: %d %s", s, revisionsBefore)
	}
	img := pngBytes(120, 80, color.RGBA{30, 140, 90, 255})
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("folder", paritykit.ID("folder", "Products"))
	fw, _ := mw.CreateFormFile("file", "green.png")
	_, _ = fw.Write(img)
	_ = mw.Close()
	s, b := call(e.base, admin, "POST", "/api/v1/files?fields=id", &form, mw.FormDataContentType())
	var up struct{ Data struct{ ID string } }
	if s != 200 || json.Unmarshal(b, &up) != nil || up.Data.ID == "" {
		t.Fatalf("upload: %d %s", s, b)
	}

	// Back up with the operator script (owner credential).
	bin, err := testpg.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	script := func(name string, envs ...string) {
		t.Helper()
		abs, _ := filepath.Abs(root + "deploy/" + name)
		cmd := exec.Command("bash", append([]string{abs}, envs[len(envs)-1])...)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		cmd.Env = append(cmd.Env, envs[:len(envs)-1]...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	backup := filepath.Join(t.TempDir(), "backup")
	storage := filepath.Join(e.dir, "storage")
	script("backup.sh", "DATABASE_URL="+e.owner, "STORAGE_DIR="+storage, backup)

	// Wipe: a new empty database and an empty storage directory.
	target := testpg.EmptyDatabase(t)
	restored := filepath.Join(t.TempDir(), "storage")
	script("restore.sh", "DATABASE_URL="+testpg.URL(target), "STORAGE_DIR="+restored, "TSUZURI_RUNTIME_PASSWORD=e2e-runtime", backup)
	runtimeURL := "postgres:///" + target + "?host=" + testpg.SocketDir() + "&user=tsuzuri_runtime&password=e2e-runtime"
	base := e.start(runtimeURL, restored)

	// Revisions, sessions issued before the backup, permissions and bytes.
	dataOf := func(body []byte) string {
		var env struct{ Data json.RawMessage }
		_ = json.Unmarshal(body, &env)
		return string(env.Data)
	}
	if s, after := call(base, admin, "GET", coupon+"/revisions", nil, ""); s != 200 || dataOf(after) != dataOf(revisionsBefore) {
		t.Errorf("revisions after restore: %d\n%s\nwant\n%s", s, after, revisionsBefore)
	}
	if s, b := call(base, shop, "GET", coupon+"?fields=uses_left", nil, ""); s != 200 || !bytes.Contains(b, []byte(`"uses_left":12`)) {
		t.Errorf("shop staff reads its coupon after restore: %d %s", s, b)
	}
	if s, _ := call(base, shop, "GET", "/api/v1/items/poll_votes", nil, ""); s != 403 {
		t.Errorf("shop staff reads poll votes after restore: %d", s)
	}
	if s, got := call(base, admin, "GET", "/assets/"+up.Data.ID, nil, ""); s != 200 || sha(got) != sha(img) {
		t.Errorf("asset after restore: %d, %d bytes", s, len(got))
	}
	if s, _ := call(base, "", "GET", "/assets/"+up.Data.ID, nil, ""); s != 200 {
		t.Errorf("public folder read after restore: %d", s)
	}
	// A fresh sign-in works too.
	_ = login(base, "owner@example.com", "correct horse battery staple")
}
