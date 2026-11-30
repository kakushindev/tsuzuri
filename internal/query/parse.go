package query

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Query is one parsed item query.
type Query struct {
	Fields    []string
	Filter    map[string]any
	Search    string
	Sort      []string
	Limit     int // -1: no limit
	Offset    int
	Meta      []string            // total_count, filter_count
	Aggregate map[string][]string // function → fields ("*" for count(*))
	GroupBy   []string
	Deep      map[string]any
	Alias     map[string]string
	// Cursor continues a keyset page (Tsuzuri extension, PRD API-8). It is
	// the decoded token: the sort values and primary key of the last row.
	Cursor []any
	// WantCursor asks List to return the next cursor (set when the request
	// uses `cursor`, including an empty first-page `cursor=`).
	WantCursor bool
	// WithRevision selects a row version for an individual item read.
	WithRevision bool
}

// Error is a query problem. Status 400 for malformed queries; 403 for
// fields or collections the caller can't use (which includes unknown ones,
// so their existence doesn't leak).
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func invalid(format string, a ...any) error {
	return &Error{Status: 400, Code: "invalid_query", Msg: fmt.Sprintf(format, a...)}
}

func forbidden(format string, a ...any) error {
	return &Error{Status: 403, Code: "forbidden", Msg: fmt.Sprintf(format, a...)}
}

// Limits bounds what a query may ask for.
type Limits struct {
	DefaultLimit int // applied when limit is absent (reference: 100)
	MaxLimit     int // -1 allows limit=-1
	MaxDepth     int // relational path depth
}

// DefaultLimits match the reference defaults with a depth bound.
var DefaultLimits = Limits{DefaultLimit: 100, MaxLimit: -1, MaxDepth: 8}

var bracket = regexp.MustCompile(`\[([^\]]*)\]`)

// Parse reads the reference query parameters.
func Parse(v url.Values, lim Limits) (*Query, error) {
	q := &Query{Limit: lim.DefaultLimit}
	q.Fields = list(v, "fields")
	q.Sort = list(v, "sort")
	q.GroupBy = list(v, "groupBy")
	q.Meta = list(v, "meta")
	q.Search = v.Get("search")

	if raw := v.Get("filter"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &q.Filter); err != nil {
			return nil, invalid("filter isn't valid JSON")
		}
	}
	if raw := v.Get("deep"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &q.Deep); err != nil {
			return nil, invalid("deep isn't valid JSON")
		}
	}
	if raw := v.Get("alias"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &q.Alias); err != nil {
			return nil, invalid("alias isn't a JSON object of strings")
		}
	}
	// Bracket notation: filter[a][b][_eq]=x, deep[...], aggregate[count]=id.
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		root, _, _ := strings.Cut(k, "[")
		path := bracket.FindAllStringSubmatch(k, -1)
		if len(path) == 0 || !strings.HasPrefix(k[len(root):], "[") {
			continue
		}
		parts := make([]string, len(path))
		for i, p := range path {
			parts[i] = p[1]
		}
		switch root {
		case "filter":
			if q.Filter == nil {
				q.Filter = map[string]any{}
			}
			setPath(q.Filter, parts, bracketValue(v[k]))
		case "deep":
			if q.Deep == nil {
				q.Deep = map[string]any{}
			}
			setPath(q.Deep, parts, bracketValue(v[k]))
		case "aggregate":
			if q.Aggregate == nil {
				q.Aggregate = map[string][]string{}
			}
			for _, val := range v[k] {
				q.Aggregate[parts[0]] = append(q.Aggregate[parts[0]], splitList(val)...)
			}
		case "alias":
			if q.Alias == nil {
				q.Alias = map[string]string{}
			}
			q.Alias[parts[0]] = v.Get(k)
		}
	}
	if raw := v.Get("aggregate"); raw != "" {
		var agg map[string]any
		if err := json.Unmarshal([]byte(raw), &agg); err != nil {
			return nil, invalid("aggregate isn't valid JSON")
		}
		q.Aggregate = map[string][]string{}
		for fn, f := range agg {
			switch t := f.(type) {
			case string:
				q.Aggregate[fn] = splitList(t)
			case []any:
				for _, x := range t {
					q.Aggregate[fn] = append(q.Aggregate[fn], fmt.Sprint(x))
				}
			}
		}
	}

	var err error
	if s := v.Get("limit"); s != "" {
		if q.Limit, err = strconv.Atoi(s); err != nil || q.Limit < -1 {
			return nil, invalid("limit must be an integer ≥ -1")
		}
		if q.Limit == -1 && lim.MaxLimit != -1 {
			q.Limit = lim.MaxLimit
		} else if lim.MaxLimit > 0 && q.Limit > lim.MaxLimit {
			return nil, invalid("limit can't exceed %d", lim.MaxLimit)
		}
	}
	if _, ok := v["cursor"]; ok {
		q.WantCursor = true
		if v.Get("offset") != "" || v.Get("page") != "" {
			return nil, invalid("cursor can't be combined with offset or page")
		}
	}
	if s := v.Get("offset"); s != "" {
		if q.Offset, err = strconv.Atoi(s); err != nil || q.Offset < 0 {
			return nil, invalid("offset must be a non-negative integer")
		}
	}
	if s := v.Get("page"); s != "" {
		page, err := strconv.Atoi(s)
		if err != nil || page < 1 {
			return nil, invalid("page must be a positive integer")
		}
		if q.Limit > 0 {
			q.Offset = q.Limit * (page - 1)
		}
	}
	for fn := range q.Aggregate {
		switch fn {
		case "count", "countDistinct", "countAll", "sum", "sumDistinct", "avg", "avgDistinct", "min", "max":
		default:
			return nil, invalid("unknown aggregate function %q", fn)
		}
	}
	return q, nil
}

// list reads a comma-separated parameter or its repeated [] form.
func list(v url.Values, key string) []string {
	var out []string
	for _, s := range append(v[key], v[key+"[]"]...) {
		out = append(out, splitList(s)...)
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func setPath(m map[string]any, path []string, val any) {
	for i, p := range path {
		if i == len(path)-1 {
			m[p] = val
			return
		}
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
}

// bracketValue: repeated values become a list (for _in); single values stay
// strings, and comma lists stay strings (the compiler splits _in strings).
func bracketValue(vals []string) any {
	if len(vals) == 1 {
		return vals[0]
	}
	out := make([]any, len(vals))
	for i, s := range vals {
		out[i] = s
	}
	return out
}
