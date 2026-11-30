// Package paritykit is shared by the parity seeder, the golden recorder and
// (later) the Tsuzuri parity runner: deterministic IDs, test identities, the
// request corpus and response normalization.
package paritykit

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ID derives a stable UUID (version-5 layout) from a name, so every system
// loaded with the fixture has identical primary keys.
func ID(parts ...any) string {
	h := sha1.Sum([]byte(fmt.Sprint(parts...)))
	h[6] = h[6]&0x0f | 0x50
	h[8] = h[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// Identity is a corpus caller. Tokens are local test values for disposable
// instances only.
type Identity struct{ Email, Token, Role, Policy string }

// Identities used by the corpus. "anon" sends no credentials and "invalid"
// sends a token that doesn't exist.
var Identities = map[string]Identity{
	"admin":   {"parity-admin@example.com", "parity-token-admin", "", ""},
	"shop":    {"shop-staff@example.com", "parity-token-shop", "Shop Staff", ""},
	"newsroom":     {"newsroom-editor@example.com", "parity-token-newsroom", "Newsroom", ""},
	"gallery": {"photo-intake@example.com", "parity-token-gallery", "", "Photo Intake API"},
	"voting":  {"poll-ballots@example.com", "parity-token-voting", "", "Poll Ballots API"},
}

// Tokens overrides identity tokens, for targets whose tokens have their own
// format (Tsuzuri's personal access tokens).
var Tokens = map[string]string{}

// Token returns the bearer token for an identity name ("" for anon).
func Token(as string) string {
	if t, ok := Tokens[as]; ok {
		return t
	}
	switch as {
	case "anon":
		return ""
	case "invalid":
		return "parity-token-does-not-exist"
	}
	return Identities[as].Token
}

// Case is one corpus entry.
type Case struct {
	Name   string            `json:"name"`
	Group  string            `json:"group,omitempty"`
	Method string            `json:"method,omitempty"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query,omitempty"`
	Body   any               `json:"body,omitempty"`
	As     []string          `json:"as"`
}

// Request is a case expanded for one identity.
type Request struct {
	Key string // name@identity, the golden file name
	As  string
	Case
}

// LoadCorpus reads the corpus and expands it: reads first, then writes, in
// file order, one request per identity.
func LoadCorpus(path string) ([]Request, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c struct{ Cases []Case }
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	var reads, writes []Request
	seen := map[string]bool{}
	for _, cs := range c.Cases {
		if cs.Method == "" {
			cs.Method = "GET"
		}
		for _, as := range cs.As {
			key := cs.Name + "@" + as
			if seen[key] {
				return nil, fmt.Errorf("duplicate corpus key %s", key)
			}
			seen[key] = true
			r := Request{Key: key, As: as, Case: cs}
			if cs.Group == "write" {
				writes = append(writes, r)
			} else {
				reads = append(reads, r)
			}
		}
	}
	return append(reads, writes...), nil
}

var placeholder = regexp.MustCompile(`\{(org|article|voucher|file:root|slug):(\d+)\}`)

// Resolver looks up values that aren't derivable from IDs alone, such as a
// generated slug, using an admin call against the system under test.
type Resolver func(kind string, n int) (string, error)

// Expand replaces {kind:n} placeholders in s.
func Expand(s string, resolve Resolver) (string, error) {
	var firstErr error
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		p := placeholder.FindStringSubmatch(m)
		n, _ := strconv.Atoi(p[2])
		switch p[1] {
		case "org":
			return ID("org", n)
		case "article":
			return ID("article", n)
		case "voucher":
			return ID("voucher", n)
		case "file:root":
			return ID("file", "root", n)
		default:
			v, err := resolve(p[1], n)
			if err != nil && firstErr == nil {
				firstErr = err
			}
			return v
		}
	})
	return out, firstErr
}

// URL builds the request URL with expanded placeholders. Query keys are
// sorted so recorded URLs are stable.
func (r Request) URL(base string, resolve Resolver) (string, error) {
	path, err := Expand(r.Path, resolve)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	keys := make([]string, 0, len(r.Query))
	for k := range r.Query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, err := Expand(r.Query[k], resolve)
		if err != nil {
			return "", err
		}
		q.Set(k, v)
	}
	u := base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u, nil
}

// BodyJSON returns the expanded JSON body, or nil.
func (r Request) BodyJSON(resolve Resolver) (io.Reader, error) {
	if r.Body == nil {
		return nil, nil
	}
	raw, _ := json.Marshal(r.Body)
	s, err := Expand(string(raw), resolve)
	return strings.NewReader(s), err
}

// Golden is what the recorder stores and the runner compares.
type Golden struct {
	Key    string `json:"key"`
	Method string `json:"method"`
	URL    string `json:"url"` // path and query only
	As     string `json:"as"`
	Status int    `json:"status"`
	// Data is the Directus `data` member (or the whole body for errors),
	// normalized. Errors keep only their codes because messages differ.
	Data   any      `json:"data,omitempty"`
	Meta   any      `json:"meta,omitempty"`
	Errors []string `json:"errorCodes,omitempty"`
}

// volatile fields differ between runs and systems and are replaced.
var volatile = map[string]bool{
	"date_created": true, "date_updated": true, "created_at": true,
	"uploaded_on": true, "modified_on": true, "created_on": true,
	"filename_disk": true, "last_access": true, "last_page": true,
}

// Normalize prepares a Directus JSON body for storage and comparison.
// adminID is replaced by "<admin>" because the bootstrap admin's UUID is
// random per instance; generated integer IDs of rows created by write cases
// are replaced with "<new>".
func Normalize(status int, body []byte, adminID string, write bool) (data any, meta any, codes []string) {
	var env map[string]any
	if json.Unmarshal(body, &env) != nil {
		return string(body), nil, nil
	}
	if errs, ok := env["errors"].([]any); ok {
		for _, e := range errs {
			if m, ok := e.(map[string]any); ok {
				if ext, ok := m["extensions"].(map[string]any); ok {
					codes = append(codes, fmt.Sprint(ext["code"]))
				}
			}
		}
		return nil, nil, codes
	}
	data = scrub(env["data"], adminID, write)
	meta = env["meta"]
	return data, meta, nil
}

func scrub(v any, adminID string, write bool) any {
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			switch {
			case volatile[k] && c != nil:
				t[k] = "<volatile>"
			case write && k == "id":
				if _, isNum := c.(float64); isNum {
					t[k] = "<new>"
				}
			default:
				t[k] = scrub(c, adminID, write)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = scrub(t[i], adminID, write)
		}
		return t
	case string:
		if adminID != "" && t == adminID {
			return "<admin>"
		}
		return t
	}
	return v
}

// Do sends a request with the identity's token and returns status and body.
func Do(method, u string, body io.Reader, as string) (int, []byte, error) {
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t := Token(as); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	return res.StatusCode, raw, err
}
