// Command perf is the release gate 7 performance qualification: 100k items,
// 50 concurrent readers and 5 editors against a running Tsuzuri, with the
// latency of permission-filtered list pages (p95 must be ≤ 250 ms).
//
// It needs a migrated database holding the Harbor Commons fixture
// (go run ./test/parity/load) and the API serving it:
//
//	DATABASE_URL=<owner URL> go run ./test/perf -url http://127.0.0.1:8090 -report perf.md
//
// Setup (idempotent) grows clubs to -items rows with translations and tag
// links, and adds two policies with row rules: readers see clubs in six of
// the twelve districts or in the Sports category; editors update clubs in
// the same districts. Each run uses fresh reader and editor users.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/auth"
	"tsuzuri/test/parity/paritykit"
)

var (
	base     = flag.String("url", "http://127.0.0.1:8090", "Tsuzuri base URL")
	items    = flag.Int("items", 100_000, "clubs to have in the database")
	readers  = flag.Int("readers", 50, "concurrent readers")
	editors  = flag.Int("editors", 5, "concurrent editors")
	duration = flag.Duration("duration", time.Minute, "measured load duration")
	warmup   = flag.Duration("warmup", 10*time.Second, "unmeasured warm-up")
	report   = flag.String("report", "", "write a Markdown report here")
	think    = flag.Duration("think", time.Second, "mean pause between one user's requests (uniform ±50%); 0 sends back to back")
)

const password = "perf-password-0001"

func main() {
	flag.Parse()
	log.SetFlags(0)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	grow(ctx, pool)
	readerIDs, editorIDs := users(ctx, pool)
	readerTokens := tokens(readerIDs)
	editorTokens := tokens(editorIDs)
	editable := editableClubs(ctx, pool)

	log.Printf("warming up for %s", *warmup)
	run(*warmup, readerTokens, editorTokens, editable)
	log.Printf("measuring for %s with %d readers and %d editors", *duration, *readers, *editors)
	res := run(*duration, readerTokens, editorTokens, editable)
	out := res.markdown()
	fmt.Print(out)
	if *report != "" {
		if err := os.WriteFile(*report, []byte(out), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

// ---------------------------------------------------------------- setup

func grow(ctx context.Context, pool *pgxpool.Pool) {
	var have int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.clubs`).Scan(&have); err != nil {
		log.Fatal(err)
	}
	// The sort columns are indexed, as an admin would set in the data model.
	for _, s := range []string{
		`CREATE INDEX IF NOT EXISTS clubs_name_index ON public.clubs (name)`,
		`CREATE INDEX IF NOT EXISTS clubs_code_index ON public.clubs (code)`,
	} {
		if _, err := pool.Exec(ctx, s); err != nil {
			log.Fatal(err)
		}
	}
	if have >= *items {
		log.Printf("clubs: %d rows already", have)
		return
	}
	n := *items - have
	start := time.Now()
	stmts := []string{
		`CREATE TEMP TABLE perf_new AS
		   SELECT gen_random_uuid() AS id, g AS n FROM generate_series(1, $1::int) g`,
		`INSERT INTO public.clubs (id, name, code, category, district, about, email_handle)
		   SELECT p.id, 'Perf club ' || p.n || ' ' || (ARRAY['harbor','garden','craft','lantern','river','market'])[1 + p.n % 6],
		          'P' || lpad(p.n::text, 6, '0'), c.id, 1 + p.n % 12, '<p>Perf club ' || p.n || '</p>', 'perf' || p.n
		   FROM perf_new p JOIN (SELECT id, row_number() OVER (ORDER BY name) - 1 AS k FROM public.club_categories) c ON c.k = p.n % 6`,
		`INSERT INTO public.clubs_translations (clubs_id, languages_code, summary)
		   SELECT id, l, '<p>[' || l || '] summary ' || n || '</p>' FROM perf_new, unnest(ARRAY['en-US','id-ID']) l`,
		`INSERT INTO public.club_tag_links (id, club, tag)
		   SELECT gen_random_uuid(), p.id, t.id FROM perf_new p
		   JOIN (SELECT id, row_number() OVER (ORDER BY name) - 1 AS k FROM public.club_tags) t ON t.k IN (p.n % 18, (p.n * 7) % 18)`,
		`ANALYZE public.clubs, public.clubs_translations, public.club_tag_links`,
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for i, s := range stmts {
		var err error
		if i == 0 {
			_, err = tx.Exec(ctx, s, n)
		} else {
			_, err = tx.Exec(ctx, s)
		}
		if err != nil {
			log.Fatalf("grow: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		log.Fatal(err)
	}
	log.Printf("clubs: added %d rows (with translations and tag links) in %s", n, time.Since(start).Round(time.Second))
}

var readerRule = map[string]any{"_or": []any{
	map[string]any{"district": map[string]any{"_lte": 6}},
	map[string]any{"category": map[string]any{"name": map[string]any{"_eq": "Sports"}}},
}}

func users(ctx context.Context, pool *pgxpool.Pool) (readerEmails, editorEmails []string) {
	hash, err := auth.HashPassword(ctx, password)
	if err != nil {
		log.Fatal(err)
	}
	readersPolicy, editorsPolicy := paritykit.ID("policy", "Perf readers"), paritykit.ID("policy", "Perf editors")
	rule, _ := json.Marshal(readerRule)
	editRule, _ := json.Marshal(map[string]any{"district": map[string]any{"_lte": 6}})
	setup := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO public.tsuzuri_policies (id, name, icon, app_access) VALUES ($1, 'Perf readers', 'speed', true), ($2, 'Perf editors', 'speed', true) ON CONFLICT (id) DO NOTHING`, []any{readersPolicy, editorsPolicy}},
		{`DELETE FROM public.tsuzuri_permissions WHERE policy IN ($1, $2)`, []any{readersPolicy, editorsPolicy}},
		{`INSERT INTO public.tsuzuri_permissions (policy, collection, action, permissions, fields)
		  VALUES ($1, 'clubs', 'read', $3, '{id,name,code,category,district,tags,translations,email_handle}'),
		         ($2, 'clubs', 'read', $4, '{*}'), ($2, 'clubs', 'update', $4, '{name,about,email_handle}')`, []any{readersPolicy, editorsPolicy, rule, editRule}},
		{`INSERT INTO public.tsuzuri_permissions (policy, collection, action, fields)
		  SELECT p, c, 'read', '{*}' FROM unnest(ARRAY[$1::uuid, $2::uuid]) p,
		         unnest(ARRAY['club_categories','districts','club_tags','club_tag_links','clubs_translations']) c`, []any{readersPolicy, editorsPolicy}},
	}
	for _, s := range setup {
		if _, err := pool.Exec(ctx, s.sql, s.args...); err != nil {
			log.Fatalf("perf access: %v", err)
		}
	}
	stamp := time.Now().UnixNano()
	mk := func(kind, policy string, n int) []string {
		var emails []string
		for i := 0; i < n; i++ {
			email := fmt.Sprintf("perf-%s-%d-%d@example.com", kind, stamp, i)
			var id string
			if err := pool.QueryRow(ctx, `INSERT INTO public.tsuzuri_users (id, email, password, status, first_name) VALUES (gen_random_uuid(), $1, $2, 'active', $3) RETURNING id`, email, hash, kind).Scan(&id); err != nil {
				log.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO public.tsuzuri_access ("user", policy) VALUES ($1, $2)`, id, policy); err != nil {
				log.Fatal(err)
			}
			emails = append(emails, email)
		}
		return emails
	}
	return mk("reader", readersPolicy, *readers), mk("editor", editorsPolicy, *editors)
}

func tokens(emails []string) []string {
	var out []string
	for _, e := range emails {
		body, _ := json.Marshal(map[string]string{"email": e, "password": password})
		res, err := http.Post(*base+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			log.Fatal(err)
		}
		var env struct {
			Data struct {
				AccessToken string `json:"access_token"`
			}
		}
		_ = json.NewDecoder(res.Body).Decode(&env)
		res.Body.Close()
		if env.Data.AccessToken == "" {
			log.Fatalf("login %s: %d", e, res.StatusCode)
		}
		out = append(out, env.Data.AccessToken)
	}
	return out
}

func editableClubs(ctx context.Context, pool *pgxpool.Pool) []string {
	rows, err := pool.Query(ctx, `SELECT id::text FROM public.clubs WHERE district <= 6 ORDER BY id LIMIT 5000`)
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

// ---------------------------------------------------------------- load

// pages are the permission-filtered list pages readers request.
var pages = []struct{ name, query string }{
	{"list sorted, relational fields, count", "limit=25&sort=name&fields=id,name,code,category.name,district.name&meta=filter_count"},
	{"filter by district, deep page", "limit=25&sort=-code&filter={\"district\":{\"_eq\":%d}}&page=%d&fields=id,name,code"},
	{"search", "limit=25&search=lantern&sort=id&fields=id,name&meta=filter_count"},
	{"o2m _some filter", "limit=25&sort=id&filter={\"tags\":{\"_some\":{\"tag\":{\"name\":{\"_eq\":\"Robotics\"}}}}}&fields=id,name,tags.tag.name"},
	{"translations with deep", "limit=25&sort=code&fields=id,name,translations.summary&deep={\"translations\":{\"_filter\":{\"languages_code\":{\"_eq\":\"id-ID\"}}}}"},
}

type sample struct {
	kind string
	d    time.Duration
	ok   bool
}

type result struct {
	samples []sample
	elapsed time.Duration
}

func run(d time.Duration, readerTokens, editorTokens, editable []string) result {
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 128}, Timeout: 30 * time.Second}
	var mu sync.Mutex
	var all []sample
	deadline := time.Now().Add(d)
	var wg sync.WaitGroup
	worker := func(seed uint64, fn func(r *rand.Rand) sample) {
		defer wg.Done()
		r := rand.New(rand.NewPCG(seed, 15))
		var local []sample
		if *think > 0 { // users don't all start at once
			time.Sleep(time.Duration(r.Int64N(int64(*think))))
		}
		for time.Now().Before(deadline) {
			local = append(local, fn(r))
			if *think > 0 {
				time.Sleep(*think/2 + time.Duration(r.Int64N(int64(*think))))
			}
		}
		mu.Lock()
		all = append(all, local...)
		mu.Unlock()
	}
	do := func(method, path, token string, body []byte) (time.Duration, bool) {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, _ := http.NewRequest(method, *base+path, rd)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		res, err := client.Do(req)
		if err != nil {
			return time.Since(start), false
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return time.Since(start), res.StatusCode == 200
	}
	start := time.Now()
	for i, tok := range readerTokens {
		wg.Add(1)
		go worker(uint64(i), func(r *rand.Rand) sample {
			p := pages[r.IntN(len(pages))]
			q := p.query
			if strings.Contains(q, "%d") {
				q = fmt.Sprintf(q, 1+r.IntN(6), 1+r.IntN(200))
			}
			v, _ := url.ParseQuery(q)
			d, ok := do("GET", "/api/v1/items/clubs?"+v.Encode(), tok, nil)
			return sample{"read: " + p.name, d, ok}
		})
	}
	for i, tok := range editorTokens {
		wg.Add(1)
		go worker(uint64(1000+i), func(r *rand.Rand) sample {
			id := editable[r.IntN(len(editable))]
			body, _ := json.Marshal(map[string]any{"email_handle": fmt.Sprintf("edit-%d", r.IntN(1_000_000))})
			d, ok := do("PATCH", "/api/v1/items/clubs/"+id+"?fields=id", tok, body)
			return sample{"write: update a club", d, ok}
		})
	}
	wg.Wait()
	return result{all, time.Since(start)}
}

func pct(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	return ds[min(len(ds)-1, int(float64(len(ds))*p))]
}

func (r result) markdown() string {
	by := map[string][]sample{}
	var reads []time.Duration
	readErr, readN := 0, 0
	for _, s := range r.samples {
		by[s.kind] = append(by[s.kind], s)
		if strings.HasPrefix(s.kind, "read") {
			reads = append(reads, s.d)
			readN++
			if !s.ok {
				readErr++
			}
		}
	}
	slices.Sort(reads)
	var b strings.Builder
	fmt.Fprintf(&b, "# Performance qualification (release gate 7)\n\n")
	pause := "no pause between requests (stress)"
	if *think > 0 {
		pause = fmt.Sprintf("%s ± 50%% pause between each user's requests", *think)
	}
	fmt.Fprintf(&b, "%d clubs, %d readers and %d editors for %s, %s, against %s. Go %s on %s/%s, %d CPUs; API, PostgreSQL and the load generator on the same machine.\n\n",
		*items, *readers, *editors, r.elapsed.Round(time.Second), pause, *base, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	verdict := "PASS"
	if pct(reads, 0.95) > 250*time.Millisecond {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "**Permission-filtered list pages: p95 %s (target ≤ 250 ms): %s.** %d reads, %.2f%% errors, %.0f reads/s.\n\n",
		ms(pct(reads, 0.95)), verdict, readN, 100*float64(readErr)/float64(max(readN, 1)), float64(readN)/r.elapsed.Seconds())
	fmt.Fprintf(&b, "| Request | Count | Errors | p50 | p95 | p99 | max |\n|---|---|---|---|---|---|---|\n")
	kinds := make([]string, 0, len(by))
	for k := range by {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	for _, k := range kinds {
		var ds []time.Duration
		errs := 0
		for _, s := range by[k] {
			ds = append(ds, s.d)
			if !s.ok {
				errs++
			}
		}
		slices.Sort(ds)
		fmt.Fprintf(&b, "| %s | %d | %d | %s | %s | %s | %s |\n", k, len(ds), errs, ms(pct(ds, 0.5)), ms(pct(ds, 0.95)), ms(pct(ds, 0.99)), ms(ds[len(ds)-1]))
	}
	return b.String()
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000) }
