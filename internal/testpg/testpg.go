//go:build integration || e2e

// Package testpg runs a disposable PostgreSQL cluster for integration tests
// (IMPLEMENTATION.md §3 "Go integration tests"). One cluster per test binary,
// started from TestMain with Main; each test gets its own database cloned
// from a migrated template, so tests can run in parallel.
//
// It needs initdb and pg_ctl on PATH (or in `pg_config --bindir`).
package testpg

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/db"
)

var (
	socketDir string
	counter   atomic.Int64
)

// Main starts the cluster, migrates a template database and runs the tests.
func Main(m *testing.M) {
	code, err := run(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "testpg:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run(m *testing.M) (int, error) {
	bin, err := binDir()
	if err != nil {
		return 0, err
	}
	dir, err := os.MkdirTemp("", "tsuzuri-pg-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	data := filepath.Join(dir, "data")
	if out, err := exec.Command(filepath.Join(bin, "initdb"), "-A", "trust", "--locale=C", "--locale-provider=icu", "--icu-locale=en-US-u-ka-shifted", "-E", "UTF8", "-U", "tsuzuri", "-D", data).CombinedOutput(); err != nil {
		return 0, fmt.Errorf("initdb: %v\n%s", err, out)
	}
	socketDir = dir
	ctl := filepath.Join(bin, "pg_ctl")
	opts := fmt.Sprintf("-k %s -c listen_addresses='' -c fsync=off -c synchronous_commit=off -c full_page_writes=off", dir)
	start := exec.Command(ctl, "-D", data, "-o", opts, "-l", filepath.Join(dir, "log"), "-w", "start")
	// macOS builds refuse to start without a valid locale in the environment.
	start.Env = append(os.Environ(), "LC_ALL=C")
	if out, err := start.CombinedOutput(); err != nil {
		log, _ := os.ReadFile(filepath.Join(dir, "log"))
		return 0, fmt.Errorf("pg_ctl start: %v\n%s\n%s", err, out, log)
	}
	defer exec.Command(ctl, "-D", data, "-m", "immediate", "-w", "stop").Run()

	ctx := context.Background()
	if err := exec_(ctx, "postgres", "CREATE DATABASE template_tsuzuri"); err != nil {
		return 0, err
	}
	if err := db.Migrate(ctx, URL("template_tsuzuri"), "up"); err != nil {
		return 0, fmt.Errorf("migrate template: %w", err)
	}
	return m.Run(), nil
}

func binDir() (string, error) {
	if p, err := exec.LookPath("initdb"); err == nil {
		return filepath.Dir(p), nil
	}
	out, err := exec.Command("pg_config", "--bindir").Output()
	if err != nil {
		return "", fmt.Errorf("initdb not found on PATH and pg_config unavailable: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// URL is the connection string for a database in the test cluster.
func URL(database string) string {
	return fmt.Sprintf("postgres:///%s?host=%s&user=tsuzuri", database, socketDir)
}

func exec_(ctx context.Context, database, sql string) error {
	pool, err := pgxpool.New(ctx, URL(database))
	if err != nil {
		return err
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, sql)
	return err
}

// Database creates a fresh migrated database for one test, dropped
// afterwards, and returns its name.
func Database(t testing.TB) string {
	t.Helper()
	name := fmt.Sprintf("t%d_%d", os.Getpid(), counter.Add(1))
	if err := exec_(context.Background(), "postgres", "CREATE DATABASE "+name+" TEMPLATE template_tsuzuri"); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		_ = exec_(context.Background(), "postgres", "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})
	return name
}

// EmptyDatabase creates an empty, unmigrated database (the cluster's default
// locale) for one test, dropped afterwards, and returns its name.
func EmptyDatabase(t testing.TB) string {
	t.Helper()
	name := fmt.Sprintf("e%d_%d", os.Getpid(), counter.Add(1))
	if err := exec_(context.Background(), "postgres", "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create empty database: %v", err)
	}
	t.Cleanup(func() {
		_ = exec_(context.Background(), "postgres", "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})
	return name
}

// SocketDir is the cluster's Unix socket directory.
func SocketDir() string { return socketDir }

// BinDir is where the PostgreSQL client programs (psql) are.
func BinDir() (string, error) { return binDir() }

// DB creates a fresh migrated database for one test and drops it afterwards.
func DB(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	name := Database(t)
	pool, err := pgxpool.New(ctx, URL(name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
