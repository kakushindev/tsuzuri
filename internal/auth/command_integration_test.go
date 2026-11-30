//go:build integration

package auth_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

// The operator CLI manages SSO providers and local sign-in, and never
// leaves the project without a sign-in method (AUTH-3).
func TestProviderCommands(t *testing.T) {
	ctx := context.Background()
	pool := testpg.DB(t)
	t.Setenv("TSUZURI_SECRET_KEY", "cli-test-key-32-bytes-long!!!!!!")
	run := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := auth.Command(ctx, pool, args, strings.NewReader(stdin), &out)
		return out.String(), err
	}
	file := filepath.Join(t.TempDir(), "harbor.json")
	if err := os.WriteFile(file, []byte(`{"key":"harbor","label":"Harbor ID","enabled":true,"issuer_url":"https://id.example.com","client_id":"tsuzuri"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("client-secret\n", "provider", "set", file); err != nil || !strings.Contains(out, "saved") {
		t.Fatalf("set: %q %v", out, err)
	}
	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT client_secret FROM public.tsuzuri_auth_providers WHERE key = 'harbor'`).Scan(&sealed); err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("client-secret")) {
		t.Fatalf("client secret stored as %q (%v)", sealed, err)
	}
	if out, _ := run("", "provider", "list"); !strings.HasPrefix(out, "harbor\tenabled\tHarbor ID\thttps://id.example.com") {
		t.Errorf("list: %q", out)
	}
	// Re-saving without a secret keeps the stored one.
	if _, err := run("\n", "provider", "set", file); err != nil {
		t.Fatal(err)
	}
	var again []byte
	_ = pool.QueryRow(ctx, `SELECT client_secret FROM public.tsuzuri_auth_providers WHERE key = 'harbor'`).Scan(&again)
	if !bytes.Equal(again, sealed) {
		t.Error("re-saving without a secret replaced it")
	}
	if _, err := run("", "disable-local"); err != nil {
		t.Fatalf("disable local with SSO enabled: %v", err)
	}
	for _, args := range [][]string{{"provider", "disable", "harbor"}, {"provider", "remove", "harbor"}} {
		if _, err := run("", args...); err == nil {
			t.Errorf("%v left no sign-in method", args)
		}
	}
	if _, err := run("", "enable-local"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("", "provider", "remove", "harbor"); err != nil {
		t.Fatalf("remove with local sign-in on: %v", err)
	}
	if _, err := run("", "provider", "enable", "nope"); err == nil {
		t.Error("enabled an unknown provider")
	}
}
