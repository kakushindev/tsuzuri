// Command load fills a migrated, empty Tsuzuri database with the Harbor
// Commons reference fixture: the schema snapshot, the rows the goldens were
// recorded against, and the roles, policies and permissions, with each corpus
// identity's user. It's for local demos and manual checks; the test suites
// load the fixture themselves.
//
//	DATABASE_URL=postgres://owner@host/db go run ./test/parity/load
//
// Use the owner credential: applying the schema runs DDL.
package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/schema"
	"tsuzuri/test/parity/paritykit"
)

func main() {
	fixture := flag.String("fixture", "test/parity/fixture/", "fixture directory")
	flag.Parse()
	log.SetFlags(0)
	ctx := context.Background()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		log.Fatal("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	raw, err := os.ReadFile(*fixture + "schema.snapshot.json")
	if err != nil {
		log.Fatal(err)
	}
	snap, err := schema.Parse(raw)
	if err != nil {
		log.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := schema.Apply(ctx, tx, snap, schema.Options{Origin: "import"})
		return err
	}); err != nil {
		log.Fatalf("apply schema: %v", err)
	}
	data, err := os.ReadFile(*fixture + "data.sql")
	if err != nil {
		log.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(data)); err != nil {
		log.Fatalf("load rows: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return paritykit.LoadAccess(ctx, tx, *fixture) }); err != nil {
		log.Fatalf("load access: %v", err)
	}
	log.Println("loaded the Harbor Commons reference fixture")
}
