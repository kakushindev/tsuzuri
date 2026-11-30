//go:build integration

package schema_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
)

func TestMain(m *testing.M) { testpg.Main(m) }

func reference(t *testing.T) *schema.Snapshot {
	t.Helper()
	raw, err := os.ReadFile("../../test/parity/fixture/schema.snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := schema.Parse(raw)
	if err != nil {
		t.Fatalf("parse reference snapshot: %v", err)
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

// The step 3 exit gate: the reference schema applies to an empty
// database as real tables, exports identically, and re-applying is a no-op.
func TestReferenceRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	want := reference(t)

	plan, err := apply(t, pool, want, schema.Options{Origin: "import"})
	if err != nil {
		t.Fatalf("apply reference snapshot: %v", err)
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
	// Foreign keys Tsuzuri creates get an index; snapshots don't show it.
	var fkIndexes int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND indexname LIKE '%\_fk\_index'`).Scan(&fkIndexes); err != nil {
		t.Fatal(err)
	}
	var translations bool
	_ = pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'clubs_translations_clubs_id_fk_index')`).Scan(&translations)
	if fkIndexes < 30 || !translations {
		t.Errorf("foreign key indexes: %d, clubs_translations.clubs_id indexed: %v", fkIndexes, translations)
	}

	got, drift, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(drift) > 0 {
		t.Fatalf("drift after apply: %+v", drift)
	}
	if d := schema.Compare(want, got); d != "" {
		t.Fatalf("exported snapshot differs from the reference: %s", d)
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
	if _, err := apply(t, src, reference(t), schema.Options{}); err != nil {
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
	full := reference(t)
	if _, err := apply(t, pool, full, schema.Options{}); err != nil {
		t.Fatal(err)
	}
	// Drop one field and one collection from the desired snapshot.
	smaller := *full
	smaller.Fields, smaller.Relations, smaller.Collections = nil, nil, nil
	for _, c := range full.Collections {
		if c.Collection != "poll_votes" {
			smaller.Collections = append(smaller.Collections, c)
		}
	}
	for _, f := range full.Fields {
		if f.Collection != "poll_votes" && !(f.Collection == "venue_rooms" && f.Field == "address") {
			smaller.Fields = append(smaller.Fields, f)
		}
	}
	for _, r := range full.Relations {
		if r.Collection != "poll_votes" {
			smaller.Relations = append(smaller.Relations, r)
		}
	}
	_, err := apply(t, pool, &smaller, schema.Options{})
	var de *schema.DestructiveError
	if !errors.As(err, &de) || len(de.Steps) != 2 {
		t.Fatalf("want refusal with 2 destructive steps, got %v", err)
	}
	if _, err := pool.Exec(ctx, "SELECT address FROM public.venue_rooms LIMIT 0"); err != nil {
		t.Fatalf("refused plan still changed the database: %v", err)
	}
	if _, err := apply(t, pool, &smaller, schema.Options{Force: true}); err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	var exists bool
	_ = pool.QueryRow(ctx, "SELECT to_regclass('public.poll_votes') IS NOT NULL").Scan(&exists)
	if exists {
		t.Fatal("poll_votes still exists after forced drop")
	}
}

// External DDL is reported as drift, never silently accepted (MOD-13).
func TestDriftDetected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := apply(t, pool, reference(t), schema.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"ALTER TABLE public.venue_buildings DROP COLUMN name",
		"ALTER TABLE public.venue_rooms ALTER COLUMN seats TYPE text",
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
	if !got["venue_buildings.name"] || !got["venue_rooms.seats"] || len(drift) != 2 {
		t.Fatalf("drift = %+v", drift)
	}
	// Re-applying the snapshot repairs it (the type change is destructive).
	if _, err := apply(t, pool, reference(t), schema.Options{}); !errors.Is(err, schema.ErrDestructive) {
		t.Fatalf("repairing a type change should need force, got %v", err)
	}
	if _, err := apply(t, pool, reference(t), schema.Options{Force: true}); err != nil {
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
	// A snapshot naming an existing table with a different key is refused.
	s := &schema.Snapshot{Version: 1, Vendor: "postgres",
		Collections: []schema.Collection{{Collection: "legacy_things", Schema: &schema.CollectionSchema{Name: "legacy_things"}}},
		Fields:      []schema.Field{{Collection: "legacy_things", Field: "label", Type: "text", Schema: &schema.FieldSchema{IsPrimaryKey: true, IsNullable: true}}}}
	if _, err := apply(t, pool, s, schema.Options{}); err == nil {
		t.Fatal("a snapshot whose key doesn't match the existing table must be refused")
	}
}

// legacyDDL is an existing application's schema, adopted without changes.
const legacyDDL = `
CREATE TABLE public.authors (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text NOT NULL, email varchar(120) UNIQUE);
CREATE TABLE public.articles (
    id bigserial PRIMARY KEY,
    title varchar(200) NOT NULL,
    body text,
    author_id uuid REFERENCES public.authors (id) ON DELETE SET NULL,
    price numeric(12,2),
    published boolean NOT NULL DEFAULT false,
    published_at timestamptz,
    tags jsonb,
    search tsvector,
    client_ip inet,
    slug_upper text GENERATED ALWAYS AS (upper(title)) STORED
);
CREATE TABLE public.tags (code varchar(40) PRIMARY KEY, label text NOT NULL);
CREATE TABLE public.article_tags (article_id bigint REFERENCES public.articles (id), tag text REFERENCES public.tags (code), PRIMARY KEY (article_id, tag));
CREATE TABLE public.audit_log (at timestamptz NOT NULL, message text);
INSERT INTO public.authors (id, name) VALUES ('00000000-0000-4000-8000-000000000001', 'Ada');
INSERT INTO public.articles (title, author_id, price) VALUES ('Hello', '00000000-0000-4000-8000-000000000001', 1234567890.25);
`

func TestConfigureExistingTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := pool.Exec(ctx, legacyDDL); err != nil {
		t.Fatal(err)
	}
	ddlBefore := tableDDL(t, pool)

	// Tables without a usable single-column key are refused with a reason,
	// and nothing is configured.
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := schema.Configure(ctx, tx, []string{"articles", "article_tags", "audit_log"}, schema.Options{})
		return err
	})
	if err == nil || !contains(err.Error(), "article_tags: needs a single-column primary key") || !contains(err.Error(), "audit_log") {
		t.Fatalf("want refusal for composite and missing keys, got %v", err)
	}

	var report []schema.Adoption
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		report, _, err = schema.Configure(ctx, tx, []string{"authors", "articles", "tags"}, schema.Options{})
		return err
	})
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	if ddl := tableDDL(t, pool); ddl != ddlBefore {
		t.Fatalf("configure changed the tables:\nbefore %s\nafter  %s", ddlBefore, ddl)
	}

	byName := map[string]schema.Adoption{}
	for _, a := range report {
		byName[a.Collection] = a
	}
	types := map[string]string{}
	unsupported := map[string]bool{}
	for _, f := range byName["articles"].Fields {
		types[f.Field] = f.Type
		unsupported[f.Field] = f.Unsupported != ""
	}
	for field, want := range map[string]string{"id": "bigInteger", "title": "string", "body": "text", "author_id": "uuid",
		"price": "decimal", "published": "boolean", "published_at": "timestamp", "tags": "json", "search": "unknown", "client_ip": "unknown"} {
		if types[field] != want {
			t.Errorf("articles.%s type = %q, want %q", field, types[field], want)
		}
	}
	if !unsupported["search"] || !unsupported["client_ip"] || unsupported["title"] {
		t.Errorf("unsupported columns not reported correctly: %v", unsupported)
	}
	if rel := byName["articles"].Relations; len(rel) != 1 || rel[0] != "author_id → authors" {
		t.Errorf("relations = %v", rel)
	}

	s, drift, err := schema.Read(ctx, pool)
	if err != nil || len(drift) > 0 {
		t.Fatalf("read after configure: %v %+v", err, drift)
	}
	if len(s.Collections) != 3 {
		t.Fatalf("collections = %d", len(s.Collections))
	}
	for _, f := range s.Fields {
		if f.Collection == "articles" && (f.Field == "search" || f.Field == "slug_upper") && (f.Meta == nil || !f.Meta.Readonly) {
			t.Errorf("articles.%s should be read-only", f.Field)
		}
	}
	// Rows are untouched and readable, including an exact numeric.
	var price string
	if err := pool.QueryRow(ctx, "SELECT price::text FROM public.articles").Scan(&price); err != nil || price != "1234567890.25" {
		t.Fatalf("row after configure: %q %v", price, err)
	}
	// The remaining table is still unconfigured.
	rest, _ := schema.Unconfigured(ctx, pool)
	if len(rest) != 2 {
		t.Errorf("unconfigured after = %v, want article_tags and audit_log", rest)
	}
	// Exporting and re-applying the adopted schema is a no-op.
	plan, err := apply(t, pool, s, schema.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range plan.Steps {
		if len(st.SQL) > 0 {
			t.Errorf("re-apply after configure planned DDL: %+v", st)
		}
	}
	// Configuring twice is refused.
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := schema.Configure(ctx, tx, []string{"tags"}, schema.Options{})
		return err
	})
	if err == nil {
		t.Fatal("configuring a collection twice must be refused")
	}
}

func tableDDL(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var out string
	err := pool.QueryRow(context.Background(), `SELECT string_agg(format('%s.%s %s %s %s', table_name, column_name, data_type,
		is_nullable, coalesce(column_default, '')), ';' ORDER BY table_name, ordinal_position)
		FROM information_schema.columns WHERE table_schema = 'public' AND table_name NOT LIKE 'tsuzuri\_%'`).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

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
		if _, err := schema.Apply(ctx, tx, reference(t), schema.Options{}); err == nil {
			t.Error("locked role applied a schema change")
		}
		return errRollback // the failed apply aborted the transaction
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}

var errRollback = errors.New("rollback")
