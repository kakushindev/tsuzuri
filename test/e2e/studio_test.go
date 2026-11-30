//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStudio serves the production studio build with the parity fixture and
// runs the Playwright journeys (studio/tests) against it. It needs
// `npm ci && npm run build` and Playwright's Chromium in studio/.
func TestStudio(t *testing.T) {
	studio, _ := filepath.Abs(root + "studio")
	if _, err := os.Stat(filepath.Join(studio, "dist", "index.html")); err != nil {
		t.Skip("studio/dist is missing: run npm ci && npm run build in studio/")
	}
	if _, err := os.Stat(filepath.Join(studio, "node_modules", ".bin", "playwright")); err != nil {
		t.Skip("Playwright isn't installed in studio/")
	}
	mailDir := t.TempDir()
	extraEnv = []string{"EMAIL_TRANSPORT=file", "EMAIL_FILE_DIR=" + mailDir}
	defer func() { extraEnv = nil }()
	e := setup(t, filepath.Join(studio, "dist"), true) // managed: the data model studio edits the schema
	// A studio user with a role (app access) and an API-only user.
	e.run("shop-password-0001\n", "auth", "set-password", "shop-staff@example.com")
	e.run("gallery-password-01\n", "auth", "set-password", "photo-intake@example.com")

	args := []string{"playwright", "test"}
	if grep := os.Getenv("STUDIO_GREP"); grep != "" {
		args = append(args, "--grep", grep)
	}
	cmd := exec.Command(filepath.Join(studio, "node_modules", ".bin", args[0]), args[1:]...)
	cmd.Dir = studio
	cmd.Env = append(os.Environ(), "BASE_URL="+e.base,
		"E2E_ADMIN_EMAIL=owner@example.com", "E2E_ADMIN_PASSWORD=correct horse battery staple",
		"E2E_EDITOR_EMAIL=shop-staff@example.com", "E2E_EDITOR_PASSWORD=shop-password-0001",
		"E2E_API_EMAIL=photo-intake@example.com", "E2E_API_PASSWORD=gallery-password-01", "E2E_MAIL_DIR="+mailDir)
	out, err := cmd.CombinedOutput()
	t.Log(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("playwright: %v", err)
	}
}
