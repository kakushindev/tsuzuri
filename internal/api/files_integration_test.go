//go:build integration

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"tsuzuri/internal/auth"
)

const productsFolder = "9708f912-3e2e-5cee-a9e5-312a50a726ca" // "Products", public in the fixture

func pngOf(w, h int, c color.RGBA) []byte {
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

type raw struct {
	status int
	header http.Header
	body   []byte
}

func send(t *testing.T, method, url, token string, body io.Reader, header map[string]string) raw {
	t.Helper()
	req, _ := http.NewRequest(method, url, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return raw{res.StatusCode, res.Header, b}
}

func multipartBody(fields map[string]string, filename string, content []byte) (io.Reader, string) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(content)
	_ = mw.Close()
	return &b, mw.FormDataContentType()
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// TestFilesAndAssets: the AST matrix on local storage (step 12 exit gate):
// upload → original → transform → replace → permission denial → delete.
func TestFilesAndAssets(t *testing.T) {
	ctx := context.Background()
	pool := reference(t)
	srv, svc := server(t, pool)
	var users map[string]string
	b, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(b, &users)
	_, admin, err := svc.CreateToken(ctx, users["parity-admin@example.com"], auth.TokenRequest{Name: "files"})
	if err != nil {
		t.Fatal(err)
	}
	_, shop, _ := svc.CreateToken(ctx, users["shop-staff@example.com"], auth.TokenRequest{Name: "files"})
	_, photos, _ := svc.CreateToken(ctx, users["photo-intake@example.com"], auth.TokenRequest{Name: "files"})
	api := srv.URL + "/api/v1"

	upload := func(token, folder, name string, content []byte) raw {
		fields := map[string]string{"title": "Red square"}
		if folder != "" {
			fields["folder"] = folder
		}
		body, ct := multipartBody(fields, name, content)
		return send(t, "POST", api+"/files?fields=id,title,type,width,height,filesize,checksum,folder,filename_download,uploaded_by", token, body, map[string]string{"Content-Type": ct})
	}

	// Upload.
	red := pngOf(400, 200, color.RGBA{220, 30, 30, 255})
	res := upload(admin, productsFolder, "red-square.png", red)
	if res.status != 200 {
		t.Fatalf("upload: %d %s", res.status, res.body)
	}
	var env struct {
		Data struct {
			ID, Title, Type, Checksum, Folder, FilenameDownload string
			Width, Height                                       int
			Filesize                                            json.Number
			UploadedBy                                          string `json:"uploaded_by"`
		}
	}
	_ = json.Unmarshal(res.body, &env)
	f := env.Data
	if f.Type != "image/png" || f.Width != 400 || f.Height != 200 || f.Checksum != sum(red) || f.Filesize.String() != itoa(len(red)) ||
		f.UploadedBy != users["parity-admin@example.com"] {
		t.Fatalf("file row: %s", res.body)
	}

	// The original: same bytes, no redirect, ranges and ETags.
	asset := srv.URL + "/assets/" + f.ID
	got := send(t, "GET", asset, admin, nil, nil)
	if got.status != 200 || sum(got.body) != sum(red) || got.header.Get("Content-Type") != "image/png" || got.header.Get("ETag") != `"`+sum(red)+`"` {
		t.Fatalf("original: %d %v", got.status, got.header)
	}
	if r := send(t, "GET", asset, admin, nil, map[string]string{"Range": "bytes=0-7"}); r.status != 206 || string(r.body) != "\x89PNG\r\n\x1a\n" {
		t.Errorf("range: %d %q", r.status, r.body)
	}
	if r := send(t, "GET", asset, admin, nil, map[string]string{"If-None-Match": got.header.Get("ETag")}); r.status != 304 {
		t.Errorf("etag: %d", r.status)
	}
	if r := send(t, "GET", asset+"?access_token="+admin, "", nil, nil); r.status != 200 {
		t.Errorf("access_token: %d", r.status)
	}

	// Transforms.
	tr := send(t, "GET", asset+"?width=100&height=100&fit=cover&format=webp", admin, nil, nil)
	if tr.status != 200 || tr.header.Get("Content-Type") != "image/webp" {
		t.Fatalf("transform: %d %s", tr.status, tr.body)
	}
	small := send(t, "GET", asset+"?width=100", admin, nil, nil)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(small.body))
	if err != nil || cfg.Width != 100 || cfg.Height != 50 {
		t.Errorf("width=100: %v %+v", err, cfg)
	}
	if again := send(t, "GET", asset+"?width=100", admin, nil, nil); !bytes.Equal(again.body, small.body) {
		t.Error("cached transform differs")
	}
	for _, q := range []string{"fit=stretch&width=10", "width=-5", "width=99999", "format=bmp&width=10", "quality=0x&width=10"} {
		if r := send(t, "GET", asset+"?"+q, admin, nil, nil); r.status != 400 {
			t.Errorf("%s: %d", q, r.status)
		}
	}
	// Presets only, then none.
	c := client{t, srv.URL, admin}
	c.ok("PATCH", "/settings", map[string]any{"storage_asset_transform": "presets", "storage_asset_presets": []any{
		map[string]any{"key": "thumb", "fit": "cover", "width": 64, "height": 64, "format": "jpg"}}})
	if r := send(t, "GET", asset+"?key=thumb", admin, nil, nil); r.status != 200 || r.header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("preset: %d %s", r.status, r.body)
	}
	if r := send(t, "GET", asset+"?width=10", admin, nil, nil); r.status != 403 {
		t.Errorf("ad-hoc transform under presets: %d", r.status)
	}
	c.ok("PATCH", "/settings", map[string]any{"storage_asset_transform": "none"})
	if r := send(t, "GET", asset+"?key=thumb", admin, nil, nil); r.status != 403 {
		t.Errorf("transform with none: %d", r.status)
	}
	c.ok("PATCH", "/settings", map[string]any{"storage_asset_transform": "all"})

	// Permissions: the public can read files in its folders only.
	if r := send(t, "GET", asset, "", nil, nil); r.status != 200 {
		t.Errorf("public folder, anonymous: %d", r.status)
	}
	private := upload(admin, "", "secret.png", pngOf(10, 10, color.RGBA{0, 0, 0, 255}))
	var p struct{ Data struct{ ID string } }
	_ = json.Unmarshal(private.body, &p)
	if r := send(t, "GET", srv.URL+"/assets/"+p.Data.ID, "", nil, nil); r.status != 404 {
		t.Errorf("private file, anonymous: %d", r.status)
	}
	if r := send(t, "GET", srv.URL+"/assets/"+p.Data.ID, photos, nil, nil); r.status != 200 {
		t.Errorf("photo intake reads every file: %d", r.status)
	}

	// Risky types download instead of rendering; the allow-list refuses others.
	html := upload(admin, "", "page.html", []byte("<html><script>alert(1)</script></html>"))
	var hp struct{ Data struct{ ID, Type string } }
	_ = json.Unmarshal(html.body, &hp)
	if r := send(t, "GET", srv.URL+"/assets/"+hp.Data.ID, admin, nil, nil); !strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(r.header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("html served inline: %v", r.header)
	}
	if r := send(t, "GET", srv.URL+"/assets/"+hp.Data.ID+"?width=10", admin, nil, nil); r.status != 400 {
		t.Errorf("transforming html: %d", r.status)
	}
	c.ok("PATCH", "/settings", map[string]any{"files_mime_type_allow_list": []any{"image/*", "application/pdf"}})
	if r := upload(admin, "", "notes.txt", []byte("hello there")); r.status != 400 || !strings.Contains(string(r.body), "text/plain") {
		t.Errorf("disallowed type: %d %s", r.status, r.body)
	}
	c.ok("PATCH", "/settings", map[string]any{"files_mime_type_allow_list": nil})

	// Replace: same id, new bytes, transforms follow.
	blue := pngOf(300, 300, color.RGBA{30, 30, 220, 255})
	body, ct := multipartBody(nil, "blue.png", blue)
	if r := send(t, "PATCH", api+"/files/"+f.ID+"?fields=id,width,checksum,filename_download", admin, body, map[string]string{"Content-Type": ct}); r.status != 200 ||
		!strings.Contains(string(r.body), sum(blue)) || !strings.Contains(string(r.body), `"width":300`) || !strings.Contains(string(r.body), "blue.png") {
		t.Fatalf("replace: %d %s", r.status, r.body)
	}
	if r := send(t, "GET", asset, admin, nil, nil); sum(r.body) != sum(blue) {
		t.Error("original after replace")
	}
	if r := send(t, "GET", asset+"?width=100", admin, nil, nil); bytes.Equal(r.body, small.body) {
		t.Error("stale cached transform after replace")
	}
	// Someone without update rights can't replace.
	body, ct = multipartBody(nil, "x.png", red)
	if r := send(t, "PATCH", api+"/files/"+f.ID, photos, body, map[string]string{"Content-Type": ct}); r.status != 403 {
		t.Errorf("photo intake replaces: %d", r.status)
	}
	// Metadata edits still take JSON.
	c.ok("PATCH", "/files/"+f.ID, map[string]any{"title": "Blue square", "focal_point_x": 250, "focal_point_y": 150})

	// URL import: private networks are refused.
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(red) }))
	defer origin.Close()
	if s, _, msg := c.do("POST", "/files/import", map[string]any{"url": origin.URL + "/pic.png"}); s != 400 || !strings.Contains(msg, "private network") {
		t.Errorf("SSRF guard: %d %s", s, msg)
	}

	// Delete: row and bytes.
	_ = shop
	c.ok("DELETE", "/files/"+f.ID, nil)
	if r := send(t, "GET", asset, admin, nil, nil); r.status != 404 {
		t.Errorf("after delete: %d", r.status)
	}
}

// TestTusAndImport: resumable uploads in chunks, and URL imports when
// private addresses are allowed (development only).
func TestTusAndImport(t *testing.T) {
	testFiles.ImportAllowPrivate = true
	defer func() { testFiles.ImportAllowPrivate = false }()
	c, svc := admin(t)
	other := c.ok("POST", "/users", map[string]any{"email": "other@example.com", "password": "other password 1"})
	var o struct{ ID string }
	_ = json.Unmarshal(other, &o)
	_, otherTok, _ := svc.CreateToken(context.Background(), o.ID, auth.TokenRequest{Name: "o"})

	content := pngOf(120, 80, color.RGBA{10, 200, 10, 255})
	meta := "filename " + base64.StdEncoding.EncodeToString([]byte("green.png")) + ",title " + base64.StdEncoding.EncodeToString([]byte("Green"))
	api := c.url + "/api/v1"
	created := send(t, "POST", api+"/files/tus", c.tok, nil, map[string]string{"Tus-Resumable": "1.0.0", "Upload-Length": itoa(len(content)), "Upload-Metadata": meta})
	loc := created.header.Get("Location")
	if created.status != 201 || loc == "" {
		t.Fatalf("tus create: %d %s", created.status, created.body)
	}
	id := loc[strings.LastIndex(loc, "/")+1:]
	if r := send(t, "GET", c.url+"/assets/"+id, c.tok, nil, nil); r.status != 404 {
		t.Errorf("incomplete upload served: %d", r.status)
	}
	chunk := func(token string, offset int, b []byte) raw {
		return send(t, "PATCH", c.url+loc, token, bytes.NewReader(b), map[string]string{"Tus-Resumable": "1.0.0",
			"Content-Type": "application/offset+octet-stream", "Upload-Offset": itoa(offset)})
	}
	half := len(content) / 2
	if r := chunk(c.tok, 0, content[:half]); r.status != 204 || r.header.Get("Upload-Offset") != itoa(half) {
		t.Fatalf("chunk 1: %d %v %s", r.status, r.header, r.body)
	}
	if r := send(t, "HEAD", c.url+loc, c.tok, nil, nil); r.header.Get("Upload-Offset") != itoa(half) {
		t.Errorf("resume offset: %v", r.header)
	}
	if r := send(t, "HEAD", c.url+loc, otherTok, nil, nil); r.status != 404 {
		t.Errorf("someone else's upload: %d", r.status)
	}
	if r := chunk(c.tok, 0, content[:half]); r.status != 409 {
		t.Errorf("wrong offset: %d", r.status)
	}
	if r := chunk(c.tok, half, content[half:]); r.status != 204 {
		t.Fatalf("chunk 2: %d %s", r.status, r.body)
	}
	if r := send(t, "GET", c.url+"/assets/"+id, c.tok, nil, nil); r.status != 200 || sum(r.body) != sum(content) {
		t.Errorf("completed upload: %d", r.status)
	}
	if row := c.ok("GET", "/files/"+id+"?fields=title,width,type,filename_download", nil); !sameJSONText(row,
		`{"title":"Green","width":120,"type":"image/png","filename_download":"green.png"}`) {
		t.Errorf("tus row: %s", row)
	}

	// Import from a URL (allowed here because this test opts into private addresses).
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="logo.png"`)
		_, _ = w.Write(content)
	}))
	defer origin.Close()
	imported := c.ok("POST", "/files/import?fields=filename_download,type,checksum", map[string]any{"url": origin.URL + "/x", "data": map[string]any{"title": "Logo"}})
	if !strings.Contains(string(imported), "logo.png") || !strings.Contains(string(imported), sum(content)) {
		t.Errorf("import: %s", imported)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
