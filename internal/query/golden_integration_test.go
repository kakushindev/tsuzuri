//go:build integration

package query_test

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/access"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
	"tsuzuri/test/parity/paritykit"
)

func TestMain(m *testing.M) { testpg.Main(m) }

const fixture = "../../test/parity/fixture/"

// loadReference applies the Harbor Commons schema and the seeded rows the reference CMS served
// when the goldens were recorded.
func loadReference(t *testing.T) (*pgxpool.Pool, *query.Engine) {
	t.Helper()
	ctx := context.Background()
	pool := testpg.DB(t)
	raw, err := os.ReadFile(fixture + "schema.snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := schema.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := schema.Apply(ctx, tx, snap, schema.Options{Origin: "import"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fixture + "data.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(data)); err != nil {
		t.Fatalf("load data: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return paritykit.LoadAccess(ctx, tx, fixture)
	}); err != nil {
		t.Fatalf("load access: %v", err)
	}
	live, _, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return pool, &query.Engine{Model: query.NewModel(schema.WithSystem(live)), Limits: query.DefaultLimits}
}

func adminID(t *testing.T) string {
	raw, err := os.ReadFile(fixture + "users.json")
	if err != nil {
		t.Fatal(err)
	}
	var users map[string]string
	_ = json.Unmarshal(raw, &users)
	return users[paritykit.Identities["admin"].Email]
}

// skip lists goldens that depend on later steps.
func skipReason(path string, q url.Values) string {
	switch {
	case !strings.HasPrefix(path, "/items/"):
		return "system collection (files, folders, users: steps 7 and 12)"
	}
	for _, f := range strings.Split(q.Get("fields"), ",") {
		for _, rel := range []string{"cover.", "image.", "photo.", "icon.", "logo.", "author."} {
			if strings.HasPrefix(f, rel) {
				return "field of a system collection (" + strings.TrimSuffix(rel, ".") + ")"
			}
		}
	}
	return ""
}

// TestGoldenReads replays every read in the reference corpus, for every
// identity, through access resolution and the engine against the same rows
// (step 5 and step 6 exit gates).
func TestGoldenReads(t *testing.T) {
	ctx := context.Background()
	pool, engine := loadReference(t)
	admin := adminID(t)
	users := map[string]string{}
	raw, _ := os.ReadFile(fixture + "users.json")
	_ = json.Unmarshal(raw, &users)

	files, _ := filepath.Glob("../../test/parity/golden/reference/*.json")
	sort.Strings(files)
	matched, skipped, mismatched := map[string]int{}, 0, 0
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		var g paritykit.Golden
		_ = json.Unmarshal(raw, &g)
		if g.Method != "GET" {
			continue
		}
		u, _ := url.Parse(g.URL)
		why := skipReason(u.Path, u.Query())
		if g.As == "invalid" {
			why = "token authentication (step 7)"
		}
		if why != "" {
			skipped++
			t.Logf("skip %s: %s", g.Key, why)
			continue
		}
		var acc *access.Accountability
		var err error
		if g.As == "anon" {
			acc, err = access.Public(ctx, pool, localhost)
		} else {
			acc, err = access.ForUser(ctx, pool, users[paritykit.Identities[g.As].Email], localhost)
		}
		if err != nil {
			t.Fatalf("%s: resolve %s: %v", g.Key, g.As, err)
		}
		perms, err := access.Load(ctx, pool, acc)
		if err != nil {
			t.Fatalf("%s: load permissions: %v", g.Key, err)
		}
		parts := strings.Split(strings.TrimPrefix(u.Path, "/items/"), "/")
		status, body := run(ctx, t, engine, pool, parts, u.Query(), perms)
		gotData, gotMeta, _ := paritykit.Normalize(status, body, admin, false)

		switch {
		case g.Status >= 400 || status >= 400:
			if !statusOK(g.Status, status) {
				mismatched++
				t.Errorf("%s: status %d, golden %d (%s)", g.Key, status, g.Status, trunc(string(body)))
				continue
			}
		case !same(g.Data, gotData):
			mismatched++
			t.Errorf("%s: data differs: %s", g.Key, firstDiff("data", round(g.Data), round(gotData)))
			continue
		case g.Meta != nil && !same(g.Meta, gotMeta):
			mismatched++
			t.Errorf("%s: meta %v, golden %v", g.Key, gotMeta, g.Meta)
			continue
		}
		matched[g.As]++
	}
	total := 0
	for _, n := range matched {
		total += n
	}
	t.Logf("reads: %d match %v, %d skipped (later steps), %d mismatch", total, matched, skipped, mismatched)
	for _, as := range []string{"admin", "anon", "shop", "newsroom", "photos", "polls"} {
		if matched[as] == 0 {
			t.Errorf("no goldens compared for %s", as)
		}
	}
}

var localhost = netip.MustParseAddr("127.0.0.1")

// statusOK: Tsuzuri answers 404 where the reference CMS says 403 for missing items
// and unknown collections (PRD API-8).
func statusOK(golden, got int) bool {
	return golden == got || (golden == 403 && got == 404)
}

func run(ctx context.Context, t *testing.T, e *query.Engine, db *pgxpool.Pool, parts []string, v url.Values, perms query.Permissions) (int, []byte) {
	q, err := query.Parse(v, query.DefaultLimits)
	if err == nil {
		var res *query.Result
		if len(parts) == 2 {
			res, err = e.One(ctx, db, parts[0], parts[1], q, perms)
		} else {
			res, err = e.List(ctx, db, parts[0], q, perms)
		}
		if err == nil {
			body, _ := json.Marshal(map[string]any{"data": res.Data, "meta": res.Meta})
			return 200, body
		}
	}
	if qe, ok := err.(*query.Error); ok {
		body, _ := json.Marshal(map[string]any{"errors": []any{map[string]any{"message": qe.Msg, "extensions": map[string]any{"code": qe.Code}}}})
		return qe.Status, body
	}
	t.Fatalf("engine error: %v", err)
	return 0, nil
}

func round(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func same(a, b any) bool { return reflect.DeepEqual(round(a), round(b)) }

func firstDiff(path string, want, got any) string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return path + ": not an object"
		}
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		var ks []string
		for k := range keys {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			if !reflect.DeepEqual(w[k], g[k]) {
				if _, ok := g[k]; !ok {
					return path + "." + k + " missing"
				}
				if _, ok := w[k]; !ok {
					return path + "." + k + " unexpected"
				}
				return firstDiff(path+"."+k, w[k], g[k])
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			return path + ": not an array"
		}
		if len(g) != len(w) {
			return path + ": length " + itoa(len(g)) + ", want " + itoa(len(w))
		}
		for i := range w {
			if !reflect.DeepEqual(w[i], g[i]) {
				return firstDiff(path+"["+itoa(i)+"]", w[i], g[i])
			}
		}
	}
	b1, _ := json.Marshal(got)
	b2, _ := json.Marshal(want)
	return path + ": got " + trunc(string(b1)) + ", want " + trunc(string(b2))
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }
func trunc(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

// The reference Newsroom role grants content permissions without app access;
// it's the only role the warning should flag.
func TestRoleWarnings(t *testing.T) {
	pool, _ := loadReference(t)
	w, err := access.Warnings(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 1 || w[0].Role != "Newsroom" {
		t.Fatalf("warnings = %+v", w)
	}
}
