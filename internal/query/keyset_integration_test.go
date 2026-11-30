//go:build integration

package query_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
)

// Keyset pages never skip or repeat rows, whatever the duplicates and NULLs
// in the sort columns (IMPLEMENTATION.md step 5 exit gate).
func TestKeysetPagination(t *testing.T) {
	ctx := context.Background()
	pool := testpg.DB(t)
	if _, err := pool.Exec(ctx, `CREATE TABLE public.things (id serial PRIMARY KEY, a integer, b text, c timestamptz, n numeric(8,2))`); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(7, 11))
	var rows []string
	for i := 0; i < 300; i++ {
		a := "NULL"
		if r.IntN(5) != 0 {
			a = fmt.Sprint(r.IntN(6)) // few distinct values: many ties
		}
		b := "NULL"
		if r.IntN(4) != 0 {
			b = fmt.Sprintf("'%c'", 'a'+rune(r.IntN(4)))
		}
		c := "NULL"
		if r.IntN(3) != 0 {
			c = fmt.Sprintf("'2026-01-%02d 10:00:00+00'", 1+r.IntN(5))
		}
		rows = append(rows, fmt.Sprintf("(%s, %s, %s, %d.25)", a, b, c, r.IntN(3)))
	}
	if _, err := pool.Exec(ctx, "INSERT INTO public.things (a, b, c, n) VALUES "+strings.Join(rows, ", ")); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := schema.Configure(ctx, tx, []string{"things"}, schema.Options{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	live, _, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	e := &query.Engine{Model: query.NewModel(live), Limits: query.DefaultLimits}

	ids := func(raw json.RawMessage) []int {
		var items []struct{ ID int }
		if err := json.Unmarshal(raw, &items); err != nil {
			t.Fatal(err)
		}
		out := make([]int, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		return out
	}
	for _, sort := range []string{"", "a", "-a", "a,-b", "-b,a", "c", "-c,b", "n,-a,c", "-id"} {
		for _, size := range []int{1, 7, 50} {
			for _, filter := range []string{"", `{"a":{"_nnull":true}}`} {
				v := url.Values{"fields": {"id"}, "limit": {"-1"}}
				if sort != "" {
					v.Set("sort", sort)
				}
				if filter != "" {
					v.Set("filter", filter)
				}
				q, err := query.Parse(v, query.DefaultLimits)
				if err != nil {
					t.Fatal(err)
				}
				full, err := e.List(ctx, pool, "things", q, nil)
				if err != nil {
					t.Fatal(err)
				}
				want := ids(full.Data)

				var got []int
				var cursor []any
				for pages := 0; ; pages++ {
					if pages > 400 {
						t.Fatalf("sort=%q size=%d: no end", sort, size)
					}
					pv := url.Values{"fields": {"id"}, "limit": {fmt.Sprint(size)}, "cursor": {""}}
					if sort != "" {
						pv.Set("sort", sort)
					}
					if filter != "" {
						pv.Set("filter", filter)
					}
					pq, err := query.Parse(pv, query.DefaultLimits)
					if err != nil {
						t.Fatal(err)
					}
					pq.Cursor = cursor
					page, err := e.List(ctx, pool, "things", pq, nil)
					if err != nil {
						t.Fatalf("sort=%q size=%d: %v", sort, size, err)
					}
					got = append(got, ids(page.Data)...)
					if page.NextCursor == nil {
						break
					}
					cursor = page.NextCursor
				}
				if !slices.Equal(got, want) {
					t.Fatalf("sort=%q size=%d filter=%q: paged order differs from full order (%d vs %d rows)", sort, size, filter, len(got), len(want))
				}
			}
		}
	}
}

func TestQueryErrors(t *testing.T) {
	ctx := context.Background()
	pool, e := loadReference(t)
	for _, c := range []struct {
		params string
		status int
	}{
		{"fields=nope", 403},
		{`filter={"nope":{"_eq":1}}`, 403},
		{`filter={"name":{"_bogus":1}}`, 400},
		{`filter={"region":{"_eq":"not-a-number"}}`, 400},
		{"sort=translations", 400},
		{"limit=-2", 400},
		{"cursor=&offset=5", 400},
		{`deep={"translations":{"_filter":{"nope":{"_eq":1}}}}&fields=translations.*`, 403},
		{"fields=" + strings.Repeat("cluster.", 9) + "name", 403},
	} {
		v, _ := url.ParseQuery(c.params)
		q, err := query.Parse(v, query.DefaultLimits)
		if err == nil {
			_, err = e.List(ctx, pool, "organizations", q, nil)
		}
		qe, ok := err.(*query.Error)
		if !ok || qe.Status != c.status {
			t.Errorf("%s: got %v, want status %d", c.params, err, c.status)
		}
	}
	// Only system collections defined in schema.WithSystem are models;
	// credential tables never are. (/items/tsuzuri_* is refused by the API.)
	if _, err := e.List(ctx, pool, "tsuzuri_sessions", &query.Query{Limit: 1}, nil); err == nil {
		t.Error("credential tables must not be readable as collections")
	}
}
