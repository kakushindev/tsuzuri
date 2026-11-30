package paritykit

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// Verdict classifies one replayed request.
type Verdict string

const (
	Match      Verdict = "match"
	Documented Verdict = "documented difference"
	Mismatch   Verdict = "mismatch"
)

// documentedStatus lists reference status codes Tsuzuri deliberately answers
// differently (PRD API-8): hidden or missing items are 404, not 403.
var documentedStatus = map[[2]int]string{
	{403, 404}: "Tsuzuri returns 404 for missing or hidden items and unknown collections; the reference CMS returns 403.",
	{204, 200}: "Tsuzuri always returns an envelope; a create the caller can't read back has data: null.",
}

// Row is one replayed request and its verdict.
type Row struct {
	Key, Verdict, Detail string
}

// Compare replays the corpus against a running target ("tsuzuri" or
// "reference") at base and judges each response against its golden. Run it
// against a freshly seeded target: write cases change state.
func Compare(target, base, corpus, golden string) ([]Row, error) {
	prefix := ""
	if target == "tsuzuri" {
		prefix = "/api/v1"
	}
	reqs, err := LoadCorpus(corpus)
	if err != nil {
		return nil, err
	}
	adminID, err := lookupAdminID(base + prefix)
	if err != nil {
		return nil, err
	}
	resolve := slugResolver(base + prefix)

	var rows []Row

	for _, r := range reqs {
		raw, err := os.ReadFile(filepath.Join(golden, r.Key+".json"))
		if err != nil {
			return nil, fmt.Errorf("%s: no golden (re-record?): %v", r.Key, err)
		}
		var want Golden
		if err := json.Unmarshal(raw, &want); err != nil {
			return nil, err
		}
		u, err := r.URL(base+prefix, resolve)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.Key, err)
		}
		body, err := r.BodyJSON(resolve)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.Key, err)
		}
		status, resp, err := Do(r.Method, u, body, r.As)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.Key, err)
		}
		v, detail := judge(target, want, status, resp, adminID, r.Group == "write")
		rows = append(rows, Row{r.Key, string(v), detail})
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows, nil
}

func judge(target string, want Golden, status int, resp []byte, adminID string, write bool) (Verdict, string) {
	if target == "tsuzuri" {
		var env struct {
			Data  json.RawMessage `json:"data"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
			Errors []any `json:"errors"`
		}
		if err := json.Unmarshal(resp, &env); err != nil {
			return Mismatch, "response is not a JSON envelope"
		}
		// Re-wrap in the reference shape so the same normalizer applies.
		// GraphQL answers already have it ({data, errors}).
		if len(env.Errors) > 0 {
			// keep resp
		} else if env.Error != nil {
			resp = []byte(`{"errors":[{"extensions":{"code":"` + env.Error.Code + `"}}]}`)
		} else {
			resp = []byte(`{"data":` + string(orNull(env.Data)) + `}`)
		}
	}
	got, _, codes := Normalize(status, resp, adminID, write)
	if status != want.Status {
		if why, ok := documentedStatus[[2]int{want.Status, status}]; ok && target == "tsuzuri" {
			return Documented, why
		}
		return Mismatch, fmt.Sprintf("status %d, want %d", status, want.Status)
	}
	if len(want.Errors) > 0 || len(codes) > 0 {
		if target == "reference" && !reflect.DeepEqual(codes, want.Errors) {
			return Mismatch, fmt.Sprintf("error codes %v, want %v", codes, want.Errors)
		}
		return Match, "" // Tsuzuri error codes are mapped, not identical (API-8)
	}
	if !reflect.DeepEqual(roundTrip(got), roundTrip(want.Data)) {
		return Mismatch, firstDiff("data", roundTrip(want.Data), roundTrip(got))
	}
	return Match, ""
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

func lookupAdminID(base string) (string, error) {
	status, body, err := Do("GET", base+"/users/me?fields=id", nil, "admin")
	if err != nil || status != 200 {
		return "", fmt.Errorf("admin lookup: %d %v %s", status, err, body)
	}
	var r struct{ Data struct{ ID string } }
	_ = json.Unmarshal(body, &r)
	return r.Data.ID, nil
}

// SlugResolver resolves corpus placeholders against a running target.
func SlugResolver(base string) Resolver { return slugResolver(base) }

func slugResolver(base string) Resolver {
	return func(kind string, n int) (string, error) {
		q := url.Values{
			"filter": {fmt.Sprintf(`{"news_posts_id":{"_eq":"%s"},"languages_code":{"_eq":"en-US"}}`, ID("post", n))},
			"fields": {"slug"},
		}
		status, body, err := Do("GET", base+"/items/news_posts_translations?"+q.Encode(), nil, "admin")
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

// Count tallies rows by verdict.
func Count(rows []Row) map[Verdict]int {
	c := map[Verdict]int{}
	for _, r := range rows {
		c[Verdict(r.Verdict)]++
	}
	return c
}

// SDKCase is one GraphQL read, expanded, for the reference SDK check.
type SDKCase struct {
	Key       string         `json:"key"`
	As        string         `json:"as"`
	Scope     string         `json:"scope"` // items or system
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
	Golden    Golden         `json:"golden"`
}

// SDKCases lists the corpus's GraphQL reads with placeholders expanded
// against a target, with their goldens.
func SDKCases(target, base, corpus, golden string) ([]SDKCase, error) {
	prefix := ""
	if target == "tsuzuri" {
		prefix = "/api/v1"
	}
	reqs, err := LoadCorpus(corpus)
	if err != nil {
		return nil, err
	}
	resolve := slugResolver(base + prefix)
	var out []SDKCase
	for _, r := range reqs {
		if r.Group == "write" || !strings.HasPrefix(r.Path, "/graphql") {
			continue
		}
		body, err := r.BodyJSON(resolve)
		if err != nil {
			return nil, err
		}
		var b struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(body).Decode(&b); err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(filepath.Join(golden, r.Key+".json"))
		if err != nil {
			return nil, err
		}
		c := SDKCase{Key: r.Key, As: r.As, Scope: "items", Query: b.Query, Variables: b.Variables}
		if r.Path == "/graphql/system" {
			c.Scope = "system"
		}
		if err := json.Unmarshal(raw, &c.Golden); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// WriteMatrix writes the compatibility matrix (Markdown) for one run.
func WriteMatrix(path, target string, rows []Row) error {
	counts := Count(rows)
	var b strings.Builder
	fmt.Fprintf(&b, "# Reference compatibility matrix (%s)\n\n", target)
	fmt.Fprintf(&b, "Generated by `PARITY_MATRIX=$PWD/test/parity/MATRIX.md go test -tags integration ./internal/api -run TestParity` (or `go run ./test/parity/compare -matrix`). Do not edit by hand.\n\n")
	fmt.Fprintf(&b, "%d requests: **%d match**, %d documented differences, %d mismatches.\n\n", len(rows), counts[Match], counts[Documented], counts[Mismatch])
	fmt.Fprintf(&b, "| Request | Result | Detail |\n|---|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", r.Key, r.Verdict, strings.ReplaceAll(r.Detail, "|", "\\|"))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
