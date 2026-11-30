package content

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/policy"
)

const (
	maxLimit         = 100
	maxFilters       = 16
	maxInValues      = 100
	maxSort          = 4
	maxExpand        = 8
	maxSearch        = 200 // characters
	maxValue         = 1024
	maxJunctionItems = 20
	maxIdentityDepth = 4 // FK-valued primary keys followed when checking visibility
)

var (
	uuidRe    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	decimalRe = regexp.MustCompile(`^-?[0-9]{1,64}(\.[0-9]{1,64})?$`)
	allOps    = []string{"eq", "ne", "lt", "lte", "gt", "gte", "in", "contains", "is_null", "not_null"}
)

// coll is one readable collection of the principal's policy snapshot.
type coll struct {
	model enrollment.Model
	grant policy.Grant
}

func (c *coll) readable(name string) (*enrollment.ModelField, bool) {
	if !c.grant.Read[name] {
		return nil, false
	}
	return c.model.Field(name)
}

// view memoizes collection lookups in one policy snapshot.
type view struct {
	g      policy.Grants
	colls  map[string]*coll
	public bool
}

func newView(g policy.Grants, public ...bool) *view {
	return &view{g: g, colls: make(map[string]*coll), public: len(public) > 0 && public[0]}
}

func (v *view) get(name string) *coll {
	if c, ok := v.colls[name]; ok {
		return c
	}
	var c *coll
	m, ok := v.g.Model(name)
	gr, ok2 := v.g.Collection(name)
	if ok && ok2 {
		c = &coll{model: m, grant: gr}
	}
	v.colls[name] = c
	return c
}

// target returns a relation's target if its identity is exposable: the
// collection is readable and so is its primary key.
func (v *view) target(f *enrollment.ModelField) *coll {
	if !f.Relation || f.TargetCollection == "" {
		return nil
	}
	t := v.get(f.TargetCollection)
	if t == nil || !t.grant.Read[t.model.PrimaryKey] {
		return nil
	}
	return t
}

// output is one projected field.
type output struct {
	field    *enrollment.ModelField
	target   *coll                    // relations only
	expanded []*enrollment.ModelField // expanded relations: target's readable non-relation fields
	expand   bool
}

type sortKey struct {
	name    string // API name ("" for an unmapped primary key)
	column  string
	sqlType string
	desc    bool
}

type filter struct {
	field  *enrollment.ModelField
	target *coll // FK filters: visibility of the referenced row
	op     string
	values []string // normalized
}

type plan struct {
	view    *view
	coll    *coll
	outputs []output
	sort    []sortKey // the primary key is always last
	filters []filter
	search  []*enrollment.ModelField
	pattern string // escaped ILIKE pattern; "" without search
	binding []byte // what a cursor is bound to (besides principal)
}

// Operators lists the filter operators a field supports, for documentation
// and validation. Junctions are not filterable.
func Operators(f enrollment.Field) []string {
	return operators(f.Type, f.Widget == "relation", f.Type == "relation-list")
}

func operators(typ string, relation, junction bool) []string {
	switch {
	case junction:
		return nil
	case relation:
		return []string{"eq", "in", "is_null", "not_null"}
	}
	switch typ {
	case "string":
		return slices.Clone(allOps)
	case "integer", "number", "bigint-string", "decimal-string", "date", "datetime", "time":
		return []string{"eq", "ne", "lt", "lte", "gt", "gte", "in", "is_null", "not_null"}
	case "uuid":
		return []string{"eq", "ne", "in", "is_null", "not_null"}
	case "boolean":
		return []string{"eq", "ne", "is_null", "not_null"}
	}
	return []string{"is_null", "not_null"}
}

func sortable(f *enrollment.ModelField) bool {
	return !f.Relation && !f.Junction && f.Type != "json"
}

// CheckQuery authorizes and validates a list query against a policy snapshot
// without touching the database. It returns the same ErrNotFound,
// ErrForbidden or ValidationError List would; Limit, Cursor and Count are
// not checked.
func CheckQuery(g policy.Grants, r ListRequest) error {
	_, err := planList(newView(g), r)
	return err
}

func planList(v *view, r ListRequest) (*plan, error) {
	c := v.get(r.Collection)
	if c == nil {
		return nil, ErrNotFound
	}
	// Authorization first, over every name the query mentions, so that an
	// unreadable field and an unmapped one are indistinguishable.
	names := slices.Concat(r.Fields, r.Expand)
	for _, s := range r.Sort {
		names = append(names, strings.TrimPrefix(s, "-"))
	}
	for _, f := range r.Filters {
		names = append(names, f.Field)
	}
	for _, name := range names {
		if _, ok := c.readable(name); !ok {
			return nil, ErrForbidden
		}
	}
	p := &plan{view: v, coll: c}
	bad := make(map[string]string)
	if err := p.project(r.Fields, r.Expand, bad); err != nil {
		return nil, err
	}
	p.order(r.Sort, bad)
	p.filter(r.Filters, bad)
	p.searchFor(r.Search, bad)
	if len(bad) > 0 {
		return nil, ValidationError{Fields: bad}
	}
	p.bind(r.Collection, r.Search)
	return p, nil
}

func planGet(v *view, collection string, fields, expand []string) (*plan, error) {
	c := v.get(collection)
	if c == nil {
		return nil, ErrNotFound
	}
	for _, name := range slices.Concat(fields, expand) {
		if _, ok := c.readable(name); !ok {
			return nil, ErrForbidden
		}
	}
	// Rows are addressable by id only when the identity itself is readable.
	if !c.grant.Read[c.model.PrimaryKey] {
		return nil, ErrForbidden
	}
	p := &plan{view: v, coll: c}
	bad := make(map[string]string)
	if err := p.project(fields, expand, bad); err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, ValidationError{Fields: bad}
	}
	return p, nil
}

func (p *plan) project(fields, expand []string, bad map[string]string) error {
	c := p.coll
	if fields != nil && len(fields) == 0 {
		bad["fields"] = "must name at least one field"
	}
	if hasDuplicates(fields) {
		bad["fields"] = "must not repeat a field"
	}
	if len(expand) > maxExpand {
		bad["expand"] = "at most 8 fields can be expanded"
	} else if hasDuplicates(expand) {
		bad["expand"] = "must not repeat a field"
	}
	expanded := make(map[string]bool, len(expand))
	for _, name := range expand {
		f, _ := c.readable(name)
		switch {
		case !f.Relation:
			bad["expand"] = "only relation fields can be expanded"
		case fields != nil && !slices.Contains(fields, name):
			bad["expand"] = "expanded fields must also be selected"
		}
		expanded[name] = true
	}
	for i := range c.model.Fields {
		f := &c.model.Fields[i]
		if !c.grant.Read[f.Name] || fields != nil && !slices.Contains(fields, f.Name) {
			continue
		}
		o := output{field: f, expand: expanded[f.Name] && f.Relation}
		if f.Relation {
			o.target = p.view.target(f)
			if o.target == nil {
				return ErrForbidden // policy removes such relations; fail closed
			}
		}
		if o.expand {
			t := o.target
			for j := range t.model.Fields {
				tf := &t.model.Fields[j]
				if t.grant.Read[tf.Name] && !tf.Relation {
					o.expanded = append(o.expanded, tf)
				}
			}
		}
		p.outputs = append(p.outputs, o)
	}
	return nil
}

func (p *plan) order(entries []string, bad map[string]string) {
	m := &p.coll.model
	seen := make(map[string]bool, len(entries))
	if len(entries) > maxSort {
		bad["sort"] = "at most 4 sort fields"
	}
	pkSorted := false
	for _, e := range entries {
		name, desc := strings.TrimPrefix(e, "-"), strings.HasPrefix(e, "-")
		f, _ := p.coll.readable(name)
		switch {
		case seen[name]:
			bad["sort"] = "must not repeat a field"
		case !sortable(f):
			bad["sort"] = "relation and JSON fields are not sortable"
		}
		seen[name] = true
		pkSorted = pkSorted || f.Name == m.PrimaryKey
		p.sort = append(p.sort, sortKey{name: name, column: f.Name, sqlType: f.SQLType, desc: desc})
	}
	if pkSorted {
		return
	}
	// The primary key is always the final tiebreaker, even when unreadable.
	desc := len(p.sort) > 0 && p.sort[0].desc
	pk := sortKey{column: m.PrimaryKey, sqlType: m.PrimaryKeySQL, desc: desc}
	if p.coll.grant.Read[m.PrimaryKey] {
		pk.name = m.PrimaryKey
	}
	p.sort = append(p.sort, pk)
}

func (p *plan) filter(filters []Filter, bad map[string]string) {
	if len(filters) > maxFilters {
		bad["filter"] = "at most 16 filters"
		return
	}
	for _, in := range filters {
		key := "filter[" + in.Field + "][" + in.Op + "]"
		f, _ := p.coll.readable(in.Field)
		if !slices.Contains(operators(f.Type, f.Relation && !f.Junction, f.Junction), in.Op) {
			bad[key] = "operator is not supported for this field"
			continue
		}
		out := filter{field: f, op: in.Op}
		if f.Relation {
			if out.target = p.view.target(f); out.target == nil {
				bad[key] = "operator is not supported for this field"
				continue
			}
		}
		values, msg := filterValues(f, in.Op, in.Values)
		if msg != "" {
			bad[key] = msg
			continue
		}
		out.values = values
		p.filters = append(p.filters, out)
	}
}

func filterValues(f *enrollment.ModelField, op string, raw []string) ([]string, string) {
	switch op {
	case "is_null", "not_null":
		if len(raw) > 1 || len(raw) == 1 && raw[0] != "" && raw[0] != "true" {
			return nil, "value must be empty or true"
		}
		return nil, ""
	case "in":
		if len(raw) < 1 || len(raw) > maxInValues {
			return nil, "requires 1 to 100 values"
		}
	case "contains":
		if len(raw) != 1 || !validText(raw[0]) || raw[0] == "" {
			return nil, "requires one non-empty string of at most 1024 bytes"
		}
		return []string{likePattern(raw[0])}, ""
	default:
		if len(raw) != 1 {
			return nil, "requires exactly one value"
		}
	}
	values := make([]string, len(raw))
	for i, s := range raw {
		v, ok := typedValue(f.Type, f.SQLType, s)
		if !ok {
			return nil, "value does not match the field type " + f.Type
		}
		values[i] = v
	}
	return values, ""
}

func validText(s string) bool {
	return len(s) <= maxValue && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// typedValue normalizes a raw query value to the text form PostgreSQL casts
// to the column type. There is no coercion between JSON types.
func typedValue(typ, sqlType, s string) (string, bool) {
	switch typ {
	case "integer", "bigint-string":
		bits := map[string]int{"int2": 16, "int4": 32, "int8": 64}[sqlType]
		if bits == 0 {
			return "", false
		}
		i, err := strconv.ParseInt(s, 10, bits)
		return strconv.FormatInt(i, 10), err == nil
	case "number":
		bits := 64
		if sqlType == "float4" {
			bits = 32
		}
		x, err := strconv.ParseFloat(s, bits)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || strings.ContainsAny(s, "xXpP_") {
			return "", false
		}
		return strconv.FormatFloat(x, 'g', -1, bits), true
	case "decimal-string":
		return s, decimalRe.MatchString(s)
	case "string":
		return s, validText(s)
	case "uuid":
		return strings.ToLower(s), uuidRe.MatchString(s)
	case "boolean":
		return s, s == "true" || s == "false"
	case "date":
		d, err := time.Parse(time.DateOnly, s)
		return d.Format(time.DateOnly), err == nil
	case "datetime":
		t, err := time.Parse(time.RFC3339Nano, s)
		// Sessions run in UTC; timestamp-without-time-zone columns are UTC.
		return t.UTC().Format("2006-01-02 15:04:05.999999999"), err == nil
	case "time":
		t, err := time.Parse(time.TimeOnly, s)
		return t.Format("15:04:05.999999999"), err == nil
	}
	return "", false
}

// likePattern matches s as a substring; LIKE metacharacters are literal.
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func (p *plan) searchFor(q string, bad map[string]string) {
	if q == "" {
		return
	}
	if utf8.RuneCountInString(q) > maxSearch || !utf8.ValidString(q) || strings.ContainsRune(q, 0) {
		bad["search"] = "must be at most 200 characters"
		return
	}
	c := p.coll
	for i := range c.model.Fields {
		f := &c.model.Fields[i]
		if c.grant.Read[f.Name] && f.Type == "string" && !f.Relation {
			p.search = append(p.search, f)
		}
	}
	if len(p.search) == 0 {
		bad["search"] = "this collection has no searchable fields"
		return
	}
	p.pattern = likePattern(q)
}

// bind records the normalized query a cursor may continue. Filters are
// order-independent.
func (p *plan) bind(collection, search string) {
	type entry = []string
	sorts := make([]string, len(p.sort))
	for i, k := range p.sort {
		sorts[i] = k.column
		if k.desc {
			sorts[i] = "-" + k.column
		}
	}
	filters := make([]entry, len(p.filters))
	for i, f := range p.filters {
		filters[i] = slices.Concat(entry{f.field.Name, f.op}, f.values)
	}
	slices.SortFunc(filters, func(a, b entry) int { return slices.Compare(a, b) })
	p.binding = canonical(map[string]any{"c": collection, "s": sorts, "f": filters, "q": search})
}

func hasDuplicates(list []string) bool {
	seen := make(map[string]bool, len(list))
	for _, s := range list {
		if seen[s] {
			return true
		}
		seen[s] = true
	}
	return false
}
