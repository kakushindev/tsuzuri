// Package db owns the embedded migrations for Tsuzuri's metadata schema.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"tsuzuri/internal/policy"
)

//go:embed migrations/*.sql
var files embed.FS

// Migrate operates on the dedicated Tsuzuri database; fixtures are never embedded.
func Migrate(ctx context.Context, dsn, command string) error {
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	if command != "up" && command != "down" && command != "status" {
		return errors.New("migration command must be up, down or status")
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer conn.Close()
	migrations, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}
	// 004 converts enrollment documents and recomputes catalog fingerprints,
	// which needs the Go catalog resolver, so it is a Go migration.
	policyMigration := goose.NewGoMigration(4, &goose.GoFunc{RunDB: inTx(policy.MigrateUp)}, &goose.GoFunc{RunDB: inTx(policy.MigrateDown)})
	p, err := goose.NewProvider(goose.DialectPostgres, conn, migrations, goose.WithSessionLocker(locker),
		goose.WithTableName("public.tsuzuri_goose_version"), goose.WithGoMigrations(policyMigration))
	if err != nil {
		return err
	}
	switch command {
	case "up":
		_, err = p.Up(ctx)
	case "down":
		_, err = p.Down(ctx)
	case "status":
		states, err := p.Status(ctx)
		if err != nil {
			return err
		}
		for _, state := range states {
			if _, err := fmt.Fprintf(os.Stdout, "%d\t%s\t%s\n", state.Source.Version, state.State, state.Source.Path); err != nil {
				return err
			}
		}
	}
	return err
}

// inTx runs a Go migration in one pgx transaction on a dedicated connection.
// goose records the version afterwards; rerunning a committed migration fails
// loudly on its DDL instead of converting twice.
func inTx(fn func(context.Context, pgx.Tx) error) func(context.Context, *sql.DB) error {
	return func(ctx context.Context, db *sql.DB) error {
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		return conn.Raw(func(driverConn any) error {
			c, ok := driverConn.(*stdlib.Conn)
			if !ok {
				return errors.New("unexpected database driver")
			}
			return pgx.BeginTxFunc(ctx, c.Conn(), pgx.TxOptions{}, func(tx pgx.Tx) error { return fn(ctx, tx) })
		})
	}
}

// Latest returns the highest migration version embedded in this binary.
// Readiness requires it, so a binary never serves a database that is behind.
func Latest() int64 {
	entries, err := fs.ReadDir(files, "migrations")
	if err != nil {
		panic(err) // embedded at build time
	}
	var latest int64 = 4 // the Go migration
	for _, e := range entries {
		var v int64
		if _, err := fmt.Sscanf(e.Name(), "%d_", &v); err == nil && v > latest {
			latest = v
		}
	}
	return latest
}
