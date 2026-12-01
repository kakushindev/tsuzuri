//go:build integration

package query_test

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
)

// Relational fields are built for the rows on the page only, not for the
// rows OFFSET skips: offset 40 000 with a few relations once took 5.5 s.
func TestOffsetSkipsRelationalWork(t *testing.T) {
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := pool.Exec(ctx, `
		CREATE TABLE public.owners (id serial PRIMARY KEY, name text);
		INSERT INTO public.owners (name) SELECT 'owner ' || n FROM generate_series(1, 5) n;
		CREATE TABLE public.pets (id serial PRIMARY KEY, name text, owner integer REFERENCES public.owners (id));
		INSERT INTO public.pets (name, owner) SELECT 'pet ' || n, 1 + n % 5 FROM generate_series(1, 300) n;`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := schema.Configure(ctx, tx, []string{"owners", "pets"}, schema.Options{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	live, _, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	e := &query.Engine{Model: query.NewModel(live), Limits: query.DefaultLimits}
	q, err := query.Parse(url.Values{"fields": {"id,owner.name"}, "sort": {"id"}, "limit": {"10"}, "offset": {"250"}}, query.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	// Scans of owners while building the page: one per row whose owner was
	// built. (The counters also hold this session's earlier, unflushed
	// scans, such as the foreign key checks of the inserts, so take a delta.)
	scans := func(tx pgx.Tx) int {
		var n int
		if err := tx.QueryRow(ctx, `SELECT pg_stat_get_xact_numscans('public.owners'::regclass)
			+ pg_stat_get_xact_numscans('public.owners_pkey'::regclass)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		before := scans(tx)
		res, err := e.List(ctx, tx, "pets", q, nil)
		if err != nil {
			return err
		}
		if n := scans(tx) - before; n > 10 {
			t.Errorf("owners scanned %d times for a page of 10 at offset 250", n)
		}
		var items []struct {
			ID    int
			Owner struct{ Name string }
		}
		if err := json.Unmarshal(res.Data, &items); err != nil {
			return err
		}
		if len(items) != 10 || items[0].ID != 251 || items[0].Owner.Name == "" {
			t.Fatalf("page: %s", res.Data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
