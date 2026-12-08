package query

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type builder struct {
	m       *Model
	args    []any
	n       int
	lim     Limits
	depth   int
	perms   Permissions
	trusted int // >0 while compiling permission rules: no field checks
}

// unrestricted reports whether permission checks are off.
func (b *builder) unrestricted() bool {
	return b.perms == nil || b.perms.Admin() || b.trusted > 0
}

// readable returns c's read rules; ok is false when c can't be read.
// Unrestricted callers get (nil, true).
func (b *builder) readable(c *Collection) ([]ReadRule, bool) {
	if b.perms == nil || b.perms.Admin() {
		return nil, true
	}
	return b.perms.ReadRules(c.Name)
}

// fieldAllowed: may the caller read (or filter, sort, search by) field?
func (b *builder) fieldAllowed(c *Collection, field string) bool {
	if b.unrestricted() {
		return true
	}
	rules, ok := b.perms.ReadRules(c.Name)
	if !ok {
		return false
	}
	for _, r := range rules {
		if r.allows(field) {
			return true
		}
	}
	return false
}

// rowCond is the SQL condition for rows of c the caller may read: the OR of
// its rules' filters, "" when every row is readable. Rule filters may use
// fields the caller can't read themselves.
func (b *builder) rowCond(c *Collection, ta string) (string, error) {
	rules, ok := b.readable(c)
	if !ok {
		return "false", nil
	}
	return b.rulesCond(c, ta, rules)
}

func (b *builder) rulesCond(c *Collection, ta string, rules []ReadRule) (string, error) {
	if rules == nil {
		return "", nil
	}
	if len(rules) == 0 {
		return "false", nil
	}
	var ors []string
	for _, r := range rules {
		if len(r.Filter) == 0 {
			return "", nil // one unconditional rule makes every row readable
		}
		b.trusted++
		w, err := b.where(c, ta, r.Filter)
		b.trusted--
		if err != nil {
			return "", err
		}
		ors = append(ors, "("+orTrue(w)+")")
	}
	return "(" + strings.Join(ors, " OR ") + ")", nil
}

// fieldGuard wraps expr so the field shows only on rows whose rules allow
// it (reference field-level item permissions). "" means no guard needed.
func (b *builder) fieldGuard(c *Collection, ta, field string) (string, error) {
	rules, _ := b.readable(c)
	if rules == nil {
		return "", nil
	}
	var allowing []ReadRule
	for _, r := range rules {
		if r.allows(field) {
			allowing = append(allowing, r)
		}
	}
	if len(allowing) == len(rules) {
		return "", nil
	}
	return b.rulesCond(c, ta, allowing)
}

func ident(s string) string         { return pgx.Identifier{s}.Sanitize() }
func table(name string) string      { return pgx.Identifier{"public", name}.Sanitize() }
func col(alias, name string) string { return alias + "." + ident(name) }

func (b *builder) alias() string { b.n++; return "t" + strconv.Itoa(b.n) }

func (b *builder) arg(v any, cast string) string {
	b.args = append(b.args, v)
	if cast == "" {
		return "$" + strconv.Itoa(len(b.args))
	}
	return "$" + strconv.Itoa(len(b.args)) + "::" + cast
}

// ---------------------------------------------------------------- fields

// node is the requested field tree for one collection.
type node struct {
	all      bool
	children map[string]*node // nil child: field requested as a leaf
	order    []string
	funcs    []fieldFunc
}

type fieldFunc struct{ fn, field string }

var funcField = regexp.MustCompile(`^(year|month|week|day|weekday|hour|minute|second|count)\(([A-Za-z0-9_-]+)\)$`)

func fieldTree(paths []string) *node {
	root := &node{children: map[string]*node{}}
	if len(paths) == 0 {
		root.all = true
	}
	for _, p := range paths {
		if m := funcField.FindStringSubmatch(p); m != nil {
			root.funcs = append(root.funcs, fieldFunc{m[1], m[2]})
			continue
		}
		cur := root
		parts := strings.Split(p, ".")
		for i, part := range parts {
			if part == "*" {
				cur.all = true
				break
			}
			child, seen := cur.children[part]
			if !seen {
				cur.order = append(cur.order, part)
			}
			if i == len(parts)-1 {
				if !seen {
					cur.children[part] = nil
				}
				break
			}
			if child == nil {
				child = &node{children: map[string]*node{}}
				cur.children[part] = child
			}
			cur = child
		}
	}
	return root
}

// object renders the JSON object for one row of c (alias ta).
func (b *builder) object(c *Collection, ta string, n *node, deep map[string]any, alias map[string]string) (string, error) {
	b.depth++
	defer func() { b.depth-- }()
	if b.depth > b.lim.MaxDepth {
		return "", invalid("relational depth exceeds %d", b.lim.MaxDepth)
	}
	type out struct{ key, expr string }
	var outs []out
	emitted := map[string]bool{}
	emit := func(key string, child *node, explicit bool) error {
		if emitted[key] {
			return nil
		}
		name := key
		if real, ok := alias[key]; ok {
			name = real
		}
		f := c.Fields[name]
		if f == nil || !b.fieldAllowed(c, name) {
			if explicit {
				return forbidden("field %q doesn't exist or isn't permitted", key)
			}
			return nil
		}
		if f.Kind == Presentation {
			if explicit {
				return forbidden("field %q has no data", key)
			}
			return nil
		}
		if f.Kind == OneToMany || (f.Kind == ManyToOne && child != nil) {
			// Relations into collections the caller can't read are left out,
			// whether requested by "*" or by a nested path (the reference CMS does the
			// same); the many-to-one key itself stays a plain field.
			if t := b.m.Collections[f.Related]; t == nil {
				return nil
			} else if _, ok := b.readable(t); !ok {
				return nil
			}
		}
		expr, err := b.fieldValue(c, ta, f, child, deepFor(deep, name))
		if err != nil {
			return err
		}
		guard, err := b.fieldGuard(c, ta, name)
		if err != nil {
			return err
		}
		if guard != "" {
			expr = fmt.Sprintf("CASE WHEN %s THEN %s END", guard, expr)
		}
		emitted[key] = true
		outs = append(outs, out{key, expr})
		return nil
	}
	for _, key := range n.order {
		if err := emit(key, n.children[key], true); err != nil {
			return "", err
		}
	}
	if n.all {
		for _, name := range c.Order {
			if err := emit(name, nil, false); err != nil {
				return "", err
			}
		}
	}
	for _, fn := range n.funcs {
		expr, err := b.funcExpr(c, ta, fn.fn, fn.field)
		if err != nil {
			return "", err
		}
		outs = append(outs, out{fn.field + "_" + fn.fn, expr + "::text"})
	}
	return buildObject(func(yield func(k, v string)) {
		for _, o := range outs {
			yield(o.key, o.expr)
		}
	}), nil
}

// buildObject emits json_build_object, merging chunks because PostgreSQL
// functions take at most 100 arguments.
func buildObject(each func(func(k, v string))) string {
	var chunks []string
	var cur []string
	each(func(k, v string) {
		cur = append(cur, "'"+strings.ReplaceAll(k, "'", "''")+"'", v)
		if len(cur) == 100 {
			chunks = append(chunks, "json_build_object("+strings.Join(cur, ", ")+")")
			cur = nil
		}
	})
	if len(cur) > 0 || len(chunks) == 0 {
		chunks = append(chunks, "json_build_object("+strings.Join(cur, ", ")+")")
	}
	if len(chunks) == 1 {
		return chunks[0]
	}
	for i := range chunks {
		chunks[i] += "::jsonb"
	}
	return "(" + strings.Join(chunks, " || ") + ")::json"
}

func deepFor(deep map[string]any, field string) map[string]any {
	d, _ := deep[field].(map[string]any)
	return d
}

func (b *builder) fieldValue(c *Collection, ta string, f *Field, child *node, deep map[string]any) (string, error) {
	switch f.Kind {
	case Column:
		if child != nil {
			return "", forbidden("field %q isn't a relation", f.Name)
		}
		return format(col(ta, f.Name), f), nil
	case ManyToOne:
		if child == nil {
			return format(col(ta, f.Name), f), nil
		}
		target := b.m.Collections[f.Related]
		if target == nil {
			return "", forbidden("relation %q isn't available", f.Name)
		}
		if _, ok := b.readable(target); !ok {
			return "", forbidden("collection %q isn't permitted", target.Name)
		}
		tb := b.alias()
		obj, err := b.object(target, tb, child, deep, nil)
		if err != nil {
			return "", err
		}
		rc, err := b.rowCond(target, tb)
		if err != nil {
			return "", err
		}
		cond := fmt.Sprintf("%s = %s", col(tb, target.PrimaryKey), col(ta, f.Name))
		if rc != "" {
			cond += " AND " + rc
		}
		return fmt.Sprintf("(SELECT %s FROM %s %s WHERE %s)", obj, table(target.Name), tb, cond), nil
	case OneToMany:
		target := b.m.Collections[f.Related]
		if target == nil {
			return "", forbidden("relation %q isn't available", f.Name)
		}
		if _, ok := b.readable(target); !ok {
			return "", forbidden("collection %q isn't permitted", target.Name)
		}
		tb := b.alias()
		var item string
		if child == nil {
			item = format(col(tb, target.PrimaryKey), target.Fields[target.PrimaryKey])
		} else {
			var err error
			if item, err = b.object(target, tb, child, deep, nil); err != nil {
				return "", err
			}
		}
		where := []string{fmt.Sprintf("%s = %s", col(tb, f.RelatedOn), col(ta, c.PrimaryKey))}
		if rc, err := b.rowCond(target, tb); err != nil {
			return "", err
		} else if rc != "" {
			where = append(where, rc)
		}
		if flt, ok := deep["_filter"].(map[string]any); ok {
			w, err := b.where(target, tb, flt)
			if err != nil {
				return "", err
			}
			if w != "" {
				where = append(where, w)
			}
		}
		var sortSpec []string
		if s, ok := deep["_sort"]; ok {
			sortSpec = toStrings(s)
		} else if f.SortField != "" {
			sortSpec = []string{f.SortField}
		}
		order, err := b.orderBy(target, tb, sortSpec, true)
		if err != nil {
			return "", err
		}
		limit := ""
		if l, ok := number(deep["_limit"]); ok && l >= 0 {
			limit = fmt.Sprintf(" LIMIT %d", int(l))
		}
		if o, ok := number(deep["_offset"]); ok && o > 0 {
			limit += fmt.Sprintf(" OFFSET %d", int(o))
		}
		s := b.alias()
		return fmt.Sprintf("(SELECT coalesce(json_agg(%s.j ORDER BY %s.o), '[]'::json) FROM (SELECT %s AS j, row_number() OVER (ORDER BY %s) AS o FROM %s %s WHERE %s ORDER BY %s%s) %s)",
			s, s, item, order, table(target.Name), tb, strings.Join(where, " AND "), order, limit, s), nil
	}
	return "", forbidden("field %q has no data", f.Name)
}

// format renders a column as the reference CMS does in JSON.
func format(expr string, f *Field) string {
	if f == nil {
		return expr
	}
	if IsGeometry(f.Type) {
		return fmt.Sprintf("ST_AsGeoJSON(%s)::json", expr)
	}
	switch f.Type {
	case "timestamp":
		return fmt.Sprintf(`to_char(%s AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')`, expr)
	case "dateTime":
		return fmt.Sprintf(`to_char(%s, 'YYYY-MM-DD"T"HH24:MI:SS')`, expr)
	case "date":
		return fmt.Sprintf(`to_char(%s, 'YYYY-MM-DD')`, expr)
	case "time":
		return fmt.Sprintf(`to_char(%s, 'HH24:MI:SS')`, expr)
	case "bigInteger", "decimal", "unknown", "binary":
		return expr + "::text"
	case "csv":
		if strings.HasSuffix(f.DataType, "[]") { // native arrays (system collections)
			return fmt.Sprintf("to_json(%s)", expr)
		}
		return fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL ELSE to_json(string_to_array(%s, ',')) END", expr, expr)
	case "hash":
		return fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL ELSE '**********' END", expr)
	}
	return expr
}

// ---------------------------------------------------------------- filters

func (b *builder) where(c *Collection, ta string, filter map[string]any) (string, error) {
	if len(filter) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(filter))
	for k := range filter {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var conds []string
	for _, k := range keys {
		v := filter[k]
		switch k {
		case "_and", "_or":
			list, ok := v.([]any)
			if !ok {
				return "", invalid("%s needs an array of filters", k)
			}
			var parts []string
			for _, item := range list {
				m, ok := item.(map[string]any)
				if !ok {
					return "", invalid("%s items must be objects", k)
				}
				w, err := b.where(c, ta, m)
				if err != nil {
					return "", err
				}
				if w != "" {
					parts = append(parts, "("+w+")")
				}
			}
			if len(parts) == 0 {
				continue
			}
			op := " AND "
			if k == "_or" {
				op = " OR "
			}
			conds = append(conds, "("+strings.Join(parts, op)+")")
			continue
		}
		cond, err := b.fieldFilter(c, ta, k, v)
		if err != nil {
			return "", err
		}
		conds = append(conds, cond)
	}
	return strings.Join(conds, " AND "), nil
}

func (b *builder) fieldFilter(c *Collection, ta, key string, v any) (string, error) {
	ops, ok := v.(map[string]any)
	if !ok {
		return "", invalid("filter for %q must be an object", key)
	}
	if m := funcField.FindStringSubmatch(key); m != nil {
		expr, err := b.funcExpr(c, ta, m[1], m[2])
		if err != nil {
			return "", err
		}
		return b.operators(expr, &Field{Name: key, Type: "integer", DataType: "integer"}, ops)
	}
	f := c.Fields[key]
	if f == nil || !b.fieldAllowed(c, key) {
		return "", forbidden("field %q doesn't exist or isn't permitted", key)
	}
	nested := false
	for op := range ops {
		if !strings.HasPrefix(op, "_") {
			nested = true
		}
	}
	switch f.Kind {
	case Column:
		return b.operators(col(ta, f.Name), f, ops)
	case ManyToOne:
		if !nested {
			return b.operators(col(ta, f.Name), f, ops)
		}
		target := b.m.Collections[f.Related]
		if target == nil {
			return "", forbidden("relation %q isn't available", key)
		}
		tb := b.alias()
		w, err := b.relationWhere(target, tb, ops)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("EXISTS (SELECT 1 FROM %s %s WHERE %s = %s AND %s)", table(target.Name), tb, col(tb, target.PrimaryKey), col(ta, f.Name), orTrue(w)), nil
	case OneToMany:
		target := b.m.Collections[f.Related]
		if target == nil {
			return "", forbidden("relation %q isn't available", key)
		}
		quant, inner := "EXISTS", ops
		if s, ok := ops["_some"].(map[string]any); ok && len(ops) == 1 {
			inner = s
		} else if s, ok := ops["_none"].(map[string]any); ok && len(ops) == 1 {
			quant, inner = "NOT EXISTS", s
		}
		tb := b.alias()
		w, err := b.relationWhere(target, tb, inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s (SELECT 1 FROM %s %s WHERE %s = %s AND %s)", quant, table(target.Name), tb, col(tb, f.RelatedOn), col(ta, c.PrimaryKey), orTrue(w)), nil
	}
	return "", forbidden("field %q can't be filtered", key)
}

// relationWhere filters rows of a related collection: the caller must be
// able to read it, and only rows they can read count.
func (b *builder) relationWhere(target *Collection, tb string, filter map[string]any) (string, error) {
	if b.trusted == 0 {
		if _, ok := b.readable(target); !ok {
			return "", forbidden("collection %q isn't permitted", target.Name)
		}
	}
	w, err := b.where(target, tb, filter)
	if err != nil || b.trusted > 0 {
		return w, err
	}
	rc, err := b.rowCond(target, tb)
	if err != nil {
		return "", err
	}
	switch {
	case rc == "":
		return w, nil
	case w == "":
		return rc, nil
	}
	return w + " AND " + rc, nil
}

func orTrue(w string) string {
	if w == "" {
		return "true"
	}
	return w
}

// castFor is the SQL type used to bind a filter value against a field.
func castFor(f *Field) string {
	switch f.Type {
	case "uuid":
		return "uuid"
	case "integer":
		return "integer"
	case "bigInteger":
		return "bigint"
	case "float":
		return "double precision"
	case "decimal":
		return "numeric"
	case "boolean":
		return "boolean"
	case "timestamp":
		return "timestamptz"
	case "dateTime":
		return "timestamp"
	case "date":
		return "date"
	case "time":
		return "time"
	}
	return "text"
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (b *builder) operators(expr string, f *Field, ops map[string]any) (string, error) {
	keys := make([]string, 0, len(ops))
	for k := range ops {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	cast := castFor(f)
	isText := cast == "text"
	var conds []string
	for _, op := range keys {
		v := ops[op]
		if f.Type == "json" && op != "_null" && op != "_nnull" && op != "_empty" && op != "_nempty" {
			return "", invalid("operator %s isn't supported on JSON field %q", op, f.Name)
		}
		val := func(x any) (string, error) {
			if s, ok := x.(string); ok && strings.HasPrefix(s, "$NOW") {
				return nowExpr(s)
			}
			if x == nil {
				return "NULL", nil
			}
			return b.arg(scalar(x), cast), nil
		}
		like := func(pattern string, not, ci bool) (string, error) {
			s, ok := v.(string)
			if !ok {
				s = fmt.Sprint(v)
			}
			op := "LIKE"
			if ci {
				op = "ILIKE"
			}
			e := fmt.Sprintf("%s::text %s %s ESCAPE '\\'", expr, op, b.arg(strings.ReplaceAll(pattern, "{}", likeEscaper.Replace(s)), "text"))
			if not {
				e = fmt.Sprintf("(%s IS NULL OR NOT (%s))", expr, e)
			}
			return e, nil
		}
		var c string
		var err error
		switch op {
		case "_eq", "_neq", "_lt", "_lte", "_gt", "_gte":
			if v == nil {
				if op == "_eq" {
					c = expr + " IS NULL"
				} else if op == "_neq" {
					c = expr + " IS NOT NULL"
				} else {
					return "", invalid("%s needs a value", op)
				}
				break
			}
			var a string
			if a, err = val(v); err != nil {
				return "", err
			}
			sym := map[string]string{"_eq": "=", "_neq": "<>", "_lt": "<", "_lte": "<=", "_gt": ">", "_gte": ">="}[op]
			c = fmt.Sprintf("%s %s %s", expr, sym, a)
		case "_in", "_nin":
			list := toStrings(v)
			arr := b.arg(list, cast+"[]")
			if op == "_in" {
				c = fmt.Sprintf("%s = ANY(%s)", expr, arr)
			} else {
				c = fmt.Sprintf("(%s IS NULL OR NOT (%s = ANY(%s)))", expr, expr, arr)
			}
		case "_null", "_nnull":
			on := truthy(v)
			if (op == "_null") == on {
				c = expr + " IS NULL"
			} else {
				c = expr + " IS NOT NULL"
			}
		case "_empty", "_nempty":
			empty := expr + " IS NULL"
			if isText {
				empty = fmt.Sprintf("(%s IS NULL OR %s = '')", expr, expr)
			} else if f.Type == "json" {
				empty = fmt.Sprintf("(%s IS NULL OR %s::text IN ('[]', '{}', 'null'))", expr, expr)
			}
			if (op == "_empty") == truthy(v) {
				c = empty
			} else {
				c = "NOT " + empty
			}
		case "_contains":
			c, err = like("%{}%", false, false)
		case "_ncontains":
			c, err = like("%{}%", true, false)
		case "_icontains":
			c, err = like("%{}%", false, true)
		case "_nicontains":
			c, err = like("%{}%", true, true)
		case "_starts_with":
			c, err = like("{}%", false, false)
		case "_nstarts_with":
			c, err = like("{}%", true, false)
		case "_istarts_with":
			c, err = like("{}%", false, true)
		case "_nistarts_with":
			c, err = like("{}%", true, true)
		case "_ends_with":
			c, err = like("%{}", false, false)
		case "_nends_with":
			c, err = like("%{}", true, false)
		case "_iends_with":
			c, err = like("%{}", false, true)
		case "_niends_with":
			c, err = like("%{}", true, true)
		case "_between", "_nbetween":
			pair := toAnySlice(v)
			if len(pair) != 2 {
				return "", invalid("%s needs two values", op)
			}
			lo, err1 := val(pair[0])
			hi, err2 := val(pair[1])
			if err1 != nil || err2 != nil {
				return "", invalid("invalid %s bounds", op)
			}
			not := ""
			if op == "_nbetween" {
				not = "NOT "
			}
			c = fmt.Sprintf("%s %sBETWEEN %s AND %s", expr, not, lo, hi)
		case "_regex":
			s, _ := v.(string)
			s = strings.TrimSuffix(strings.TrimPrefix(s, "/"), "/")
			c = fmt.Sprintf("%s::text ~ %s", expr, b.arg(s, "text"))
		default:
			return "", invalid("unknown filter operator %q", op)
		}
		if err != nil {
			return "", err
		}
		conds = append(conds, c)
	}
	return strings.Join(conds, " AND "), nil
}

var nowOffset = regexp.MustCompile(`^\$NOW(?:\(([+-]?\d+)\s*(years?|months?|weeks?|days?|hours?|minutes?|seconds?)\))?$`)

func nowExpr(s string) (string, error) {
	m := nowOffset.FindStringSubmatch(s)
	if m == nil {
		return "", invalid("invalid dynamic value %q", s)
	}
	if m[1] == "" {
		return "now()", nil
	}
	n, _ := strconv.Atoi(m[1])
	return fmt.Sprintf("(now() + interval '%d %s')", n, m[2]), nil
}

func scalar(v any) any {
	switch t := v.(type) {
	case float64:
		if t == math.Trunc(t) && math.Abs(t) < 1<<53 {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case string:
		return t
	}
	return fmt.Sprint(v)
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	case float64:
		return t != 0
	}
	return v != nil
}

func toAnySlice(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case string:
		out := []any{}
		for _, s := range strings.Split(t, ",") {
			out = append(out, s)
		}
		return out
	}
	return nil
}

func toStrings(v any) []string {
	var out []string
	for _, x := range toAnySlice(v) {
		out = append(out, scalar(x).(string))
	}
	return out
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

// ---------------------------------------------------------------- functions, sort, search

func (b *builder) funcExpr(c *Collection, ta, fn, field string) (string, error) {
	f := c.Fields[field]
	if f == nil || !b.fieldAllowed(c, field) {
		return "", forbidden("field %q doesn't exist or isn't permitted", field)
	}
	if fn == "count" {
		if f.Kind != OneToMany {
			if f.Type == "json" {
				return fmt.Sprintf("json_array_length(%s)", col(ta, field)), nil
			}
			return "", invalid("count() needs a one-to-many or JSON field")
		}
		target := b.m.Collections[f.Related]
		tb := b.alias()
		return fmt.Sprintf("(SELECT count(*) FROM %s %s WHERE %s = %s)", table(target.Name), tb, col(tb, f.RelatedOn), col(ta, c.PrimaryKey)), nil
	}
	switch f.Type {
	case "timestamp", "dateTime", "date", "time":
	default:
		return "", invalid("%s() needs a date or time field", fn)
	}
	part := map[string]string{"year": "year", "month": "month", "week": "week", "day": "day", "weekday": "dow", "hour": "hour", "minute": "minute", "second": "second"}[fn]
	e := col(ta, field)
	if f.Type == "timestamp" {
		e += " AT TIME ZONE 'UTC'"
	}
	return fmt.Sprintf("extract(%s FROM %s)::int", part, e), nil
}

// orderBy renders ORDER BY for sort specs, always ending with the primary
// key so pages are stable.
func (b *builder) orderBy(c *Collection, ta string, specs []string, tiebreak bool) (string, error) {
	var parts []string
	hasPK := false
	for _, s := range specs {
		desc := strings.HasPrefix(s, "-")
		s = strings.TrimPrefix(s, "-")
		expr, err := b.sortExpr(c, ta, s)
		if err != nil {
			return "", err
		}
		if s == c.PrimaryKey {
			hasPK = true
		}
		if desc {
			expr += " DESC"
		}
		parts = append(parts, expr)
	}
	if tiebreak && !hasPK {
		parts = append(parts, col(ta, c.PrimaryKey))
	}
	return strings.Join(parts, ", "), nil
}

func (b *builder) sortExpr(c *Collection, ta, path string) (string, error) {
	if m := funcField.FindStringSubmatch(path); m != nil {
		return b.funcExpr(c, ta, m[1], m[2])
	}
	head, rest, nested := strings.Cut(path, ".")
	f := c.Fields[head]
	if f == nil || !b.fieldAllowed(c, head) {
		return "", forbidden("field %q doesn't exist or isn't permitted", head)
	}
	if !nested {
		if f.Kind != Column && f.Kind != ManyToOne {
			return "", invalid("can't sort by %q", head)
		}
		return col(ta, head), nil
	}
	if f.Kind != ManyToOne {
		return "", invalid("can only sort through many-to-one relations")
	}
	target := b.m.Collections[f.Related]
	if _, ok := b.readable(target); !ok {
		return "", forbidden("collection %q isn't permitted", target.Name)
	}
	tb := b.alias()
	inner, err := b.sortExpr(target, tb, rest)
	if err != nil {
		return "", err
	}
	cond := fmt.Sprintf("%s = %s", col(tb, target.PrimaryKey), col(ta, head))
	if rc, err := b.rowCond(target, tb); err != nil {
		return "", err
	} else if rc != "" {
		cond += " AND " + rc
	}
	return fmt.Sprintf("(SELECT %s FROM %s %s WHERE %s)", inner, table(target.Name), tb, cond), nil
}

var uuidLike = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// search matches string fields case-insensitively, and numeric and UUID
// fields exactly when the term has that shape.
func (b *builder) search(c *Collection, ta, term string) string {
	if term == "" {
		return ""
	}
	var conds []string
	_, numErr := strconv.ParseFloat(term, 64)
	for _, name := range c.Order {
		f := c.Fields[name]
		if (f.Kind != Column && f.Kind != ManyToOne) || !b.fieldAllowed(c, name) {
			continue
		}
		switch f.Type {
		case "string", "text", "csv":
			c := col(ta, name)
			if strings.HasSuffix(f.DataType, "[]") {
				c = "array_to_string(" + c + ", ',')"
			}
			conds = append(conds, fmt.Sprintf("%s ILIKE %s ESCAPE '\\'", c, b.arg("%"+likeEscaper.Replace(term)+"%", "text")))
		case "integer", "bigInteger", "float", "decimal":
			if numErr == nil {
				conds = append(conds, fmt.Sprintf("%s = %s", col(ta, name), b.arg(term, castFor(f))))
			}
		case "uuid":
			if uuidLike.MatchString(term) {
				conds = append(conds, fmt.Sprintf("%s = %s", col(ta, name), b.arg(term, "uuid")))
			}
		}
	}
	if len(conds) == 0 {
		return "false"
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}

var _ = time.Now
