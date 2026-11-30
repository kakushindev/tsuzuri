//go:build integration

package schema_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
)

func TestMain(m *testing.M) { testpg.Main(m) }

func harbor(t *testing.T) *schema.Snapshot {
	t.Helper()
	raw, err := os.ReadFile("../../test/parity/fixture/schema.snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := schema.Parse(raw)
	if err != nil {
		t.Fatalf("parse Harbor Commons snapshot: %v", err)
	}
	return s
}

func apply(t *testing.T, pool *pgxpool.Pool, s *schema.Snapshot, opts schema.Options) (schema.Plan, error) {
	t.Helper()
	ctx := context.Background()
	var plan schema.Plan
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		plan, err = schema.Apply(ctx, tx, s, opts)
		return err
	})
	return plan, err
}

// The step 3 exit gate: the Harbor Commons reference schema applies to an empty
// database as real tables, exports identically, and re-applying is a no-op.
func TestReferenceRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	want := harbor(t)

	plan, err := apply(t, pool, want, schema.Options{Origin: "import"})
	if err != nil {
		t.Fatalf("apply Harbor Commons snapshot: %v", err)
	}
	creates := 0
	for _, s := range plan.Steps {
		if s.Kind == "create_collection" {
			creates++
		}
		if s.Destructive {
			t.Errorf("empty database got a destructive step: %+v", s)
		}
	}
	if creates != 33 {
		t.Errorf("created %d tables, want 33", creates)
	}

	got, drift, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(drift) > 0 {
		t.Fatalf("drift after apply: %+v", drift)
	}
	if d := schema.Compare(want, got); d != "" {
		t.Fatalf("exported snapshot differs from Harbor Commons's: %s", d)
	}
	if want.Hash() == "" || got.Hash() == "" {
		t.Fatal("empty hash")
	}

	// Every non-folder collection is a real table.
	var tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables t
		JOIN public.tsuzuri_collections c ON c.collection = t.table_name AND c.has_table
		WHERE t.table_schema = 'public'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 33 {
		t.Errorf("%d collection tables in public, want 33", tables)
	}

	// Re-applying the same snapshot changes nothing.
	plan, err = apply(t, pool, want, schema.Options{})
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	for _, s := range plan.Steps {
		if len(s.SQL) > 0 {
			t.Errorf("re-apply planned DDL: %+v", s)
		}
	}
}

// Snapshot export from one database applies to another and round-trips.
func TestSnapshotPortable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, dst := testpg.DB(t), testpg.DB(t)
	if _, err := apply(t, src, harbor(t), schema.Options{}); err != nil {
		t.Fatal(err)
	}
	exported, _, err := schema.Read(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(t, dst, exported, schema.Options{}); err != nil {
		t.Fatalf("apply exported snapshot to a fresh database: %v", err)
	}
	again, _, err := schema.Read(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if exported.Hash() != again.Hash() {
		t.Fatalf("hash changed across databases: %s", schema.Compare(exported, again))
	}
}

func TestDestructiveNeedsForce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	full := harbor(t)
	if _, err := apply(t, pool, full, schema.Options{}); err != nil {
		t.Fatal(err)
	}
	// Drop one field and one collection from the desired snapshot.
	smaller := *full
	smaller.Fields, smaller.Relations, smaller.Collections = nil, nil, nil
	for _, c := range full.Collections {
		if c.Collection != "voting_votes" {
			smaller.Collections = append(smaller.Collections, c)
		}
	}
	for _, f := range full.Fields {
		if f.Collection != "voting_votes" && !(f.Collection == "venue_rooms" && f.Field == "location") {
			smaller.Fields = append(smaller.Fields, f)
		}
	}
	for _, r := range full.Relations {
		if r.Collection != "voting_votes" {
			smaller.Relations = append(smaller.Relations, r)
		}
	}
	_, err := apply(t, pool, &smaller, schema.Options{})
	var de *schema.DestructiveError
	if !errors.As(err, &de) || len(de.Steps) != 2 {
		t.Fatalf("want refusal with 2 destructive steps, got %v", err)
	}
	if _, err := pool.Exec(ctx, "SELECT location FROM public.venue_rooms LIMIT 0"); err != nil {
		t.Fatalf("refused plan still changed the database: %v", err)
	}
	if _, err := apply(t, pool, &smaller, schema.Options{Force: true}); err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	var exists bool
	_ = pool.QueryRow(ctx, "SELECT to_regclass('public.voting_votes') IS NOT NULL").Scan(&exists)
	if exists {
		t.Fatal("voting_votes still exists after forced drop")
	}
}

// External DDL is reported as drift, never silently accepted (MOD-13).
func TestDriftDetected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := apply(t, pool, harbor(t), schema.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"ALTER TABLE public.venue_buildings DROP COLUMN name",
		"ALTER TABLE public.venue_rooms ALTER COLUMN capacity TYPE text",
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	_, drift, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range drift {
		got[d.Collection+"."+d.Field] = true
	}
	if !got["venue_buildings.name"] || !got["venue_rooms.capacity"] || len(drift) != 2 {
		t.Fatalf("drift = %+v", drift)
	}
	// Re-applying the snapshot repairs it (the type change is destructive).
	if _, err := apply(t, pool, harbor(t), schema.Options{}); !errors.Is(err, schema.ErrDestructive) {
		t.Fatalf("repairing a type change should need force, got %v", err)
	}
	if _, err := apply(t, pool, harbor(t), schema.Options{Force: true}); err != nil {
		t.Fatalf("repair: %v", err)
	}
}

func TestUnconfiguredTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := pool.Exec(ctx, "CREATE TABLE public.legacy_things (id integer PRIMARY KEY, label text)"); err != nil {
		t.Fatal(err)
	}
	got, err := schema.Unconfigured(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "legacy_things" {
		t.Fatalf("unconfigured = %v (tsuzuri_* and ledger tables must be excluded)", got)
	}
	// Creating a collection over an existing table is refused.
	s := &schema.Snapshot{Version: 1, Vendor: "postgres",
		Collections: []schema.Collection{{Collection: "legacy_things", Schema: &schema.CollectionSchema{Name: "legacy_things"}}},
		Fields:      []schema.Field{{Collection: "legacy_things", Field: "id", Type: "integer", Schema: &schema.FieldSchema{IsPrimaryKey: true}}}}
	if _, err := apply(t, pool, s, schema.Options{}); err == nil {
		t.Fatal("creating a collection over an unconfigured table must be refused")
	}
}

func TestReservedNames(t *testing.T) {
	for _, name := range []string{"tsuzuri_users", "bad name", "1abc"} {
		s := &schema.Snapshot{Version: 1, Collections: []schema.Collection{{Collection: name}}}
		if err := s.Validate(); err == nil {
			t.Errorf("collection %q accepted", name)
		}
	}
}

// Managed mode needs CREATE on public; the v1-style runtime role is locked.
func TestManagedVsLocked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	owner, err := schema.Managed(ctx, pool)
	if err != nil || !owner {
		t.Fatalf("owner should be managed: %v %v", owner, err)
	}
	for _, stmt := range []string{
		"DO $$BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'locked_runtime') THEN CREATE ROLE locked_runtime; END IF; END$$",
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE ON SCHEMA public TO locked_runtime",
		"GRANT SELECT ON public.tsuzuri_collections, public.tsuzuri_fields, public.tsuzuri_relations TO locked_runtime",
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE locked_runtime"); err != nil {
			return err
		}
		managed, err := schema.Managed(ctx, tx)
		if err != nil {
			return err
		}
		if managed {
			t.Error("runtime role without CREATE reported as managed")
		}
		// It can still read the schema.
		if _, _, err := schema.Read(ctx, tx); err != nil {
			t.Errorf("locked role can't read metadata: %v", err)
		}
		// And an apply attempt fails on privileges, not silently.
		if _, err := schema.Apply(ctx, tx, harbor(t), schema.Options{}); err == nil {
			t.Error("locked role applied a schema change")
		}
		return errRollback // the failed apply aborted the transaction
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}

var errRollback = errors.New("rollback")
