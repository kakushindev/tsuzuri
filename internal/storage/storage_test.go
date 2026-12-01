package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestLocal(t *testing.T) {
	ctx := context.Background()
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("tsuzuri ", 1000)
	n, sum, err := l.Put(ctx, "abc", strings.NewReader(body))
	want := sha256.Sum256([]byte(body))
	if err != nil || n != int64(len(body)) || sum != hex.EncodeToString(want[:]) {
		t.Fatalf("put: %d %s %v", n, sum, err)
	}
	obj, info, err := l.Open(ctx, "abc")
	if err != nil || info.Size != int64(len(body)) {
		t.Fatalf("open: %v %v", info, err)
	}
	if _, err := obj.Seek(8, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 7)
	_, _ = io.ReadFull(obj, b)
	obj.Close()
	if string(b) != "tsuzuri" {
		t.Errorf("seek read: %q", b)
	}
	for _, bad := range []string{"", "../x", "a/b", ".hidden", `a\b`} {
		if _, _, err := l.Put(ctx, bad, strings.NewReader("x")); err == nil {
			t.Errorf("key %q accepted", bad)
		}
	}
	if err := l.Delete(ctx, "abc"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Open(ctx, "abc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if err := l.Delete(ctx, "abc"); err != nil {
		t.Errorf("delete twice: %v", err)
	}
}

func TestNewLocations(t *testing.T) {
	env := map[string]string{"STORAGE_DEFAULT": "s3"}
	if _, err := New(t.TempDir(), func(k string) string { return env[k] }); err == nil {
		t.Error("default without s3 accepted")
	}
	l, err := New(t.TempDir(), func(string) string { return "" })
	if err != nil || l.Default != "local" {
		t.Fatalf("%v %v", l, err)
	}
}

// fakeS3 answers the multipart upload calls minio-go makes for a stream of
// unknown length, and keeps the uploaded bytes.
func fakeS3(t *testing.T) (*httptest.Server, *bytes.Buffer) {
	var got bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>u1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Has("partNumber"):
			_, _ = io.Copy(&got, r.Body)
			w.Header().Set("ETag", `"part"`)
		case r.Method == http.MethodPost && q.Has("uploadId"):
			fmt.Fprint(w, `<CompleteMultipartUploadResult><Bucket>bucket</Bucket><Key>abc</Key><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// A small upload of unknown length must not allocate a huge part buffer:
// minio-go sizes it for a 5 TiB object (~537 MiB) unless told otherwise.
func TestS3PutMemory(t *testing.T) {
	srv, got := fakeS3(t)
	s3, err := NewS3(S3Config{Endpoint: srv.URL, Bucket: "bucket", Region: "us-east-1", AccessKey: "k", SecretKey: "s", Insecure: true})
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("tsuzuri ", 6000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	n, sum, err := s3.Put(context.Background(), "abc", strings.NewReader(body))
	runtime.ReadMemStats(&after)
	want := sha256.Sum256([]byte(body))
	if err != nil || n != int64(len(body)) || sum != hex.EncodeToString(want[:]) || !strings.Contains(got.String(), body) {
		t.Fatalf("put: %d %s %v (%d bytes stored)", n, sum, err, got.Len())
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Errorf("a %d-byte upload allocated %d MiB", len(body), alloc>>20)
	}
}
