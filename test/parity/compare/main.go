// Command compare replays the parity corpus against a target system and
// compares each response's data with the recorded Directus golden, field by
// field, then writes a compatibility matrix.
//
//	go run ./test/parity/compare -target tsuzuri -url http://127.0.0.1:8080
//	go run ./test/parity/compare -target directus   # self-check of the harness
//
// For Tsuzuri, paths get the /api/v1 prefix, `data` is read from the
// {meta, data, error} envelope, and documented differences (PRD API-8) are
// classified separately from regressions. Run against a freshly seeded
// target: write cases change state.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"tsuzuri/test/parity/paritykit"
)

type verdict string

const (
	match      verdict = "match"
	documented verdict = "documented difference"
	mismatch   verdict = "mismatch"
)

// documentedStatus lists Directus status codes Tsuzuri deliberately answers
// differently (PRD API-8): hidden or missing items are 404, not 403.
var documentedStatus = map[[2]int]string{
	{403, 404}: "Tsuzuri returns 404 for missing or hidden items and unknown collections; Directus returns 403.",
	{204, 200}: "Tsuzuri always returns an envelope; a create the caller can't read back has data: null.",
}

type row struct {
	Key, Verdict, Detail string
}

func main() {
	target := flag.String("target", "tsuzuri", "tsuzuri or directus")
	base := flag.String("url", "", "target base URL (default per target)")
	corpus := flag.String("corpus", "test/parity/corpus.json", "corpus file")
	golden := flag.String("golden", "test/parity/golden/directus", "golden directory")
	matrix := flag.String("matrix", "", "write the compatibility matrix (Markdown) here")
	flag.Parse()
	log.SetFlags(0)
	if *base == "" {
		*base = map[string]string{"tsuzuri": "http://127.0.0.1:8080", "directus": "http://127.0.0.1:18055"}[*target]
	}
	prefix := ""
	if *target == "tsuzuri" {
		prefix = "/api/v1"
	}

	reqs, err := paritykit.LoadCorpus(*corpus)
	if err != nil {
		log.Fatal(err)
	}
	adminID := ""
	if *target == "directus" {
		adminID = lookupAdminID(*base)
	}
	resolve := slugResolver(*base + prefix)

	var rows []row
	counts := map[verdict]int{}
	for _, r := range reqs {
		raw, err := os.ReadFile(filepath.Join(*golden, r.Key+".json"))
		if err != nil {
			log.Fatalf("%s: no golden (re-record?): %v", r.Key, err)
		}
		var want paritykit.Golden
		if err := json.Unmarshal(raw, &want); err != nil {
			log.Fatal(err)
		}
		u, err := r.URL(*base+prefix, resolve)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		body, err := r.BodyJSON(resolve)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		status, resp, err := paritykit.Do(r.Method, u, body, r.As)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		v, detail := judge(*target, want, status, resp, adminID, r.Group == "write")
		counts[v]++
		rows = append(rows, row{r.Key, string(v), detail})
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	for _, rw := range rows {
		if rw.Verdict == string(mismatch) {
			fmt.Printf("MISMATCH %-55s %s\n", rw.Key, rw.Detail)
		}
	}
	fmt.Printf("%d requests: %d match, %d documented differences, %d mismatches\n", len(rows), counts[match], counts[documented], counts[mismatch])
	if *matrix != "" {
		writeMatrix(*matrix, *target, rows, counts)
	}
	if counts[mismatch] > 0 {
		os.Exit(1)
	}
}

func judge(target string, want paritykit.Golden, status int, resp []byte, adminID string, write bool) (verdict, string) {
	if target == "tsuzuri" {
		var env struct {
			Data  json.RawMessage `json:"data"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(resp, &env); err != nil {
			return mismatch, "response is not a JSON envelope"
		}
		// Re-wrap as Directus shape so the same normalizer applies.
		if env.Error != nil {
			resp = []byte(`{"errors":[{"extensions":{"code":"` + env.Error.Code + `"}}]}`)
		} else {
			resp = []byte(`{"data":` + string(orNull(env.Data)) + `}`)
		}
	}
	got, _, codes := paritykit.Normalize(status, resp, adminID, write)
	if status != want.Status {
		if why, ok := documentedStatus[[2]int{want.Status, status}]; ok && target == "tsuzuri" {
			return documented, why
		}
		return mismatch, fmt.Sprintf("status %d, want %d", status, want.Status)
	}
	if len(want.Errors) > 0 || len(codes) > 0 {
		if target == "directus" && !reflect.DeepEqual(codes, want.Errors) {
			return mismatch, fmt.Sprintf("error codes %v, want %v", codes, want.Errors)
		}
		return match, "" // Tsuzuri error codes are mapped, not identical (API-8)
	}
	if !reflect.DeepEqual(roundTrip(got), roundTrip(want.Data)) {
		return mismatch, firstDiff("data", roundTrip(want.Data), roundTrip(got))
	}
	return match, ""
}

func orNull(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

func roundTrip(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// firstDiff describes the first differing path, for readable reports.
func firstDiff(path string, want, got any) string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want object", path, got)
		}
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			if !reflect.DeepEqual(w[k], g[k]) {
				if _, has := g[k]; !has {
					return fmt.Sprintf("%s.%s missing", path, k)
				}
				if _, has := w[k]; !has {
					return fmt.Sprintf("%s.%s unexpected", path, k)
				}
				return firstDiff(path+"."+k, w[k], g[k])
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want array", path, got)
		}
		if len(g) != len(w) {
			return fmt.Sprintf("%s: %d items, want %d", path, len(g), len(w))
		}
		for i := range w {
			if !reflect.DeepEqual(w[i], g[i]) {
				return firstDiff(fmt.Sprintf("%s[%d]", path, i), w[i], g[i])
			}
		}
	}
	return fmt.Sprintf("%s: got %v, want %v", path, truncate(got), truncate(want))
}

func truncate(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 80 {
		return string(b[:80]) + "…"
	}
	return string(b)
}

func writeMatrix(path, target string, rows []row, counts map[verdict]int) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Directus 11.16 compatibility matrix (%s)\n\n", target)
	fmt.Fprintf(&b, "Generated by `go run ./test/parity/compare -target %s -matrix %s`. Do not edit by hand.\n\n", target, path)
	fmt.Fprintf(&b, "%d requests: **%d match**, %d documented differences, %d mismatches.\n\n", len(rows), counts[match], counts[documented], counts[mismatch])
	fmt.Fprintf(&b, "| Request | Result | Detail |\n|---|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", r.Key, r.Verdict, strings.ReplaceAll(r.Detail, "|", "\\|"))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}

func lookupAdminID(base string) string {
	status, body, err := paritykit.Do("GET", base+"/users/me?fields=id", nil, "admin")
	if err != nil || status != 200 {
		log.Fatalf("admin lookup: %d %v %s", status, err, body)
	}
	var r struct{ Data struct{ ID string } }
	_ = json.Unmarshal(body, &r)
	return r.Data.ID
}

func slugResolver(base string) paritykit.Resolver {
	return func(kind string, n int) (string, error) {
		q := url.Values{
			"filter": {fmt.Sprintf(`{"news_posts_id":{"_eq":"%s"},"languages_code":{"_eq":"en-US"}}`, paritykit.ID("article", n))},
			"fields": {"slug"},
		}
		status, body, err := paritykit.Do("GET", base+"/items/news_posts_translations?"+q.Encode(), nil, "admin")
		if err != nil || status != 200 {
			return "", fmt.Errorf("resolve slug %d: %d %v", n, status, err)
		}
		var r struct{ Data []struct{ Slug string } }
		if json.Unmarshal(body, &r) != nil || len(r.Data) != 1 {
			return "", fmt.Errorf("resolve slug %d: %s", n, body)
		}
		return r.Data[0].Slug, nil
	}
}
