//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestFilesMatrix is the step 12 exit gate through the built binary, on
// local disk and on MinIO (S3): upload → original (same hash, no redirect)
// → transform → invalid transform rejected → replace → permission denial →
// delete. MinIO runs in Docker; without Docker that leg is skipped.
func TestFilesMatrix(t *testing.T) {
	t.Run("local", func(t *testing.T) { filesJourney(t, nil) })
	t.Run("minio", func(t *testing.T) {
		endpoint := startMinIO(t)
		filesJourney(t, []string{"STORAGE_DEFAULT=s3", "STORAGE_S3_ENDPOINT=" + endpoint, "STORAGE_S3_BUCKET=tsuzuri-e2e",
			"STORAGE_S3_ACCESS_KEY=minio-e2e", "STORAGE_S3_SECRET_KEY=minio-e2e-secret", "STORAGE_S3_INSECURE=true",
			"STORAGE_S3_PREFIX=run-" + fmt.Sprint(time.Now().UnixNano()), "STORAGE_S3_CREATE_BUCKET=true"})
	})
}

func startMinIO(t *testing.T) string {
	t.Helper()
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker isn't available for MinIO")
	}
	image := os.Getenv("MINIO_IMAGE")
	if image == "" {
		// Docker Hub no longer publishes minio/minio; Chainguard builds MinIO.
		image = "cgr.dev/chainguard/minio:latest"
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	out, err := exec.Command("docker", "run", "-d", "--rm", "-p", fmt.Sprintf("127.0.0.1:%d:9000", port),
		"-e", "MINIO_ROOT_USER=minio-e2e", "-e", "MINIO_ROOT_PASSWORD=minio-e2e-secret", image, "server", "/data").CombinedOutput()
	if err != nil {
		t.Fatalf("minio: %v %s", err, out)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })
	endpoint := fmt.Sprintf("127.0.0.1:%d", port)
	for i := 0; i < 100; i++ {
		if res, err := http.Get("http://" + endpoint + "/minio/health/ready"); err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return endpoint
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("minio didn't start")
	return ""
}

func pngBytes(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func filesJourney(t *testing.T, env []string) {
	extraEnv = env
	defer func() { extraEnv = nil }()
	e := setup(t, "")
	login := func(email, password string) string {
		body, _ := json.Marshal(map[string]string{"email": email, "password": password})
		res, err := http.Post(e.base+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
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
		return out.Data.AccessToken
	}
	tok := login("owner@example.com", "correct horse battery staple")
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, url, token string, body io.Reader, ct string) (int, http.Header, []byte) {
		req, _ := http.NewRequest(method, url, body)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, b
	}
	form := func(name string, content []byte) (io.Reader, string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		_ = mw.WriteField("title", "Matrix")
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write(content)
		_ = mw.Close()
		return &b, mw.FormDataContentType()
	}

	red := pngBytes(320, 160, color.RGBA{200, 20, 20, 255})
	body, ct := form("red.png", red)
	s, _, b := do("POST", e.base+"/api/v1/files?fields=id,storage,checksum", tok, body, ct)
	var up struct {
		Data struct{ ID, Storage, Checksum string }
	}
	_ = json.Unmarshal(b, &up)
	want := "local"
	if env != nil {
		want = "s3"
	}
	if s != 200 || up.Data.Storage != want || up.Data.Checksum != sha(red) {
		t.Fatalf("upload: %d %s", s, b)
	}
	asset := e.base + "/assets/" + up.Data.ID
	if s, h, b := do("GET", asset, tok, nil, ""); s != 200 || sha(b) != sha(red) || h.Get("Location") != "" {
		t.Fatalf("original: %d %v", s, h)
	}
	if s, h, _ := do("GET", asset+"?width=80&format=webp", tok, nil, ""); s != 200 || h.Get("Content-Type") != "image/webp" {
		t.Errorf("transform: %d %v", s, h)
	}
	if s, _, _ := do("GET", asset+"?fit=nope&width=80", tok, nil, ""); s != 400 {
		t.Errorf("invalid transform: %d", s)
	}
	blue := pngBytes(100, 100, color.RGBA{20, 20, 200, 255})
	body, ct = form("blue.png", blue)
	if s, _, b := do("PATCH", e.base+"/api/v1/files/"+up.Data.ID, tok, body, ct); s != 200 {
		t.Fatalf("replace: %d %s", s, b)
	}
	if _, _, b := do("GET", asset, tok, nil, ""); sha(b) != sha(blue) {
		t.Error("replace didn't take")
	}
	if s, _, _ := do("GET", asset, "", nil, ""); s != 404 {
		t.Errorf("anonymous read of a private file: %d", s)
	}
	if s, _, b := do("DELETE", e.base+"/api/v1/files/"+up.Data.ID, tok, nil, ""); s != 200 {
		t.Fatalf("delete: %d %s", s, b)
	}
	if s, _, _ := do("GET", asset, tok, nil, ""); s != 404 {
		t.Errorf("after delete: %d", s)
	}
}
