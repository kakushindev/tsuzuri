package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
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
