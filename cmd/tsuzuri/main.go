package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/fx"
	"tsuzuri/db"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
	"tsuzuri/internal/runtime"
	"tsuzuri/internal/schema"
)

const usage = "usage: tsuzuri api|api-v1|worker|migrate up|status|down|schema snapshot|schema diff FILE|schema apply FILE [--force] [--dry-run]|schema unconfigured|schema configure TABLE...|schema inspect SCHEMA TABLE|schema remove NAME|schema sync-grants|account bootstrap EMAIL|auth bootstrap EMAIL|auth set-password EMAIL|auth unlock EMAIL|auth enable-local|policy apply FILE|policy remove ROLE COLLECTION|policy list"

// Offline operator commands; they use the operator DATABASE_URL, never an HTTP route.
var operatorCommands = map[string]func(context.Context, *pgxpool.Pool, []string) error{
	"schema": func(ctx context.Context, pool *pgxpool.Pool, args []string) error {
		// v2 snapshot commands; `schema apply FILE` routes by file format
		// while v1 enrollment documents still exist.
		if len(args) > 0 && (args[0] == "snapshot" || args[0] == "diff" || args[0] == "unconfigured" || args[0] == "configure" ||
			(args[0] == "apply" && len(args) >= 2 && schema.IsSnapshotFile(args[1]))) {
			return schema.Command(ctx, pool, args, os.Stdout, os.Stderr)
		}
		return enrollment.Command(ctx, pool, args, os.Stdout)
	},
	"account": func(ctx context.Context, pool *pgxpool.Pool, args []string) error {
		return identity.Command(ctx, pool, args, os.Stdin, os.Stdout)
	},
	"auth": func(ctx context.Context, pool *pgxpool.Pool, args []string) error {
		return auth.Command(ctx, pool, args, os.Stdin, os.Stdout)
	},
	"policy": func(ctx context.Context, pool *pgxpool.Pool, args []string) error {
		return policy.Command(ctx, pool, args, os.Stdout)
	},
}

func main() {
	if len(os.Args) >= 2 {
		if command, ok := operatorCommands[os.Args[1]]; ok {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			err := operatorCommand(ctx, command, os.Args[2:])
			cancel()
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) == 3 && os.Args[1] == "migrate" && (os.Args[2] == "up" || os.Args[2] == "down" || os.Args[2] == "status") {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := db.Migrate(ctx, os.Getenv("DATABASE_URL"), os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 2 || (os.Args[1] != "api" && os.Args[1] != "api-v1" && os.Args[1] != "worker") {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	fx.New(runtime.Options(os.Args[1])).Run()
}

func operatorCommand(ctx context.Context, command func(context.Context, *pgxpool.Pool, []string) error, args []string) error {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return fmt.Errorf("invalid DATABASE_URL")
	}
	defer pool.Close()
	return command(ctx, pool, args)
}
