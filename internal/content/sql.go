package content

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/postgres"
	"github.com/doug-martin/goqu/v9/exp"
	"tsuzuri/internal/enrollment"
)

// Queries are built with goqu (postgres dialect, prepared): identifiers come
// only from the resolved enrollment through goqu.S/T/C, which quote and
// escape them; every value is a $n placeholder cast from text to the column
// type. Type names and aliases are constants of this package.
var dialect = goqu.Dialect("postgres")

// sqlTypes is the closed set of casts; enrollment maps exactly these.
var sqlTypes = map[string]bool{
	"int2": true, "int4": true, "int8": true, "numeric": true, "float4": true, "float8": true,
	"text": true, "varchar": true, "bpchar": true, "uuid": true, "bool": true,
	"date": true, "time": true, "timestamp": true, "timestamptz": true, "json": true, "jsonb": true,
}

const timestampFormat = `YYYY-MM-DD"T"HH24:MI:SS.US"Z"`

func source(m *enrollment.Model) exp.IdentifierExpression { return goqu.S(m.Schema).Table(m.Table) }

func col(alias, column string) exp.IdentifierExpression { return goqu.T(alias).Col(column) }

var (
	sqlTrue  = goqu.L("TRUE")
	sqlFalse = goqu.L("FALSE")
)

func checkType(sqlType string) {
	if !sqlTypes[sqlType] {
		panic(fmt.Sprintf("content: unsupported column type %q", sqlType))
	}
}

// typed binds a normalized text value cast to the column type.
func typed(value, sqlType string) exp.Expression {
	checkType(sqlType)
	return goqu.Cast(goqu.Cast(goqu.V(value), "text"), sqlType)
}

type builder struct {
	aliases int
	public  bool
}

func (b *builder) alias() string {
	b.aliases++
	return "x" + strconv.Itoa(b.aliases)
}

// render converts a column to the text that becomes its JSON value. The
// session runs with TimeZone UTC and DateStyle ISO.
func render(e exp.Expression, sqlType string) exp.Expression {
	switch sqlType {
	case "timestamp", "timestamptz":
		return goqu.Func("to_char", goqu.Cast(e, "timestamptz"), goqu.V(timestampFormat))
	}
	return goqu.Cast(e, "text")
}

func and(conds []exp.Expression) exp.Expression {
	if len(conds) == 0 {
		return sqlTrue
	}
	return goqu.And(conds...)
}

func exists(ds *goqu.SelectDataset) exp.Expression    { return goqu.L("EXISTS ?", ds) }
func notExists(ds *goqu.SelectDataset) exp.Expression { return goqu.L("NOT EXISTS ?", ds) }

// rows is the conjunction of a collection's policy row predicates and, for
// anonymous callers, an explicit published workflow pointer. NULL never
// satisfies eq or ne (fail closed).
func (b *builder) rows(c *coll, alias string) []exp.Expression {
	var out []exp.Expression
	for _, p := range c.grant.Rows {
		f, ok := c.model.Field(p.Field)
		if !ok || f.Junction {
			out = append(out, sqlFalse)
			continue
		}
		column := col(alias, f.Name)
		switch p.Op {
		case "is_null":
			out = append(out, column.IsNull())
		case "not_null":
			out = append(out, column.IsNotNull())
		case "eq", "ne":
			var v string
			switch x := p.Value.(type) {
			case bool:
				v = strconv.FormatBool(x)
			case int64:
				v = strconv.FormatInt(x, 10)
			case string:
				v = x
			default:
				out = append(out, sqlFalse)
				continue
			}
			if p.Op == "eq" {
				out = append(out, column.Eq(typed(v, f.SQLType)))
			} else {
				out = append(out, column.Neq(typed(v, f.SQLType)))
			}
		default:
			out = append(out, sqlFalse)
		}
	}
	if c != nil && c.model.Editorial && b.public {
		items := goqu.S("cms").Table("editorial_items").As("workflow")
		published := dialect.From(items).Select(goqu.L("1")).Where(
			col("workflow", "collection").Eq(c.model.Name),
			col("workflow", "business_id").Eq(goqu.Cast(col(alias, c.model.PrimaryKey), "text")),
			col("workflow", "published_revision").IsNotNull(),
		)
		out = append(out, exists(published))
	}
	return out
}

// visible is the condition under which a row of a relation target, and
// hence its id, may be shown: the target's row predicates and, for a
// foreign-key primary key, the visibility of the row it identifies.
func (b *builder) visible(v *view, c *coll, alias string, depth int) exp.Expression {
	conds := b.rows(c, alias)
	if pk, ok := c.model.Field(c.model.PrimaryKey); ok && pk.Relation && !pk.Junction {
		t := v.get(pk.TargetCollection)
		if t == nil || depth >= maxIdentityDepth {
			conds = append(conds, sqlFalse)
		} else {
			conds = append(conds, exists(b.target(v, t, col(alias, c.model.PrimaryKey), depth+1)))
		}
	}
	return and(conds)
}

// target selects the visible row of collection c identified by id.
func (b *builder) target(v *view, c *coll, id exp.Expression, depth int) *goqu.SelectDataset {
	x := b.alias()
	return dialect.From(source(&c.model).As(x)).Select(goqu.L("1")).
		Where(col(x, c.model.PrimaryKey).Eq(id), b.visible(v, c, x, depth))
}

// where combines row predicates, filters and search on alias t.
func (b *builder) where(p *plan) []exp.Expression {
	conds := b.rows(p.coll, "t")
	for _, f := range p.filters {
		conds = append(conds, b.filter(p.view, f))
	}
	if p.pattern != "" {
		// Backslash is PostgreSQL's default LIKE escape; likePattern uses it.
		terms := make([]exp.Expression, len(p.search))
		for i, f := range p.search {
			terms[i] = col("t", f.Name).ILike(goqu.Cast(goqu.V(p.pattern), "text"))
		}
		conds = append(conds, goqu.Or(terms...))
	}
	return conds
}

func typedValues(values []string, sqlType string) []any {
	out := make([]any, len(values))
	for i, s := range values {
		out[i] = typed(s, sqlType)
	}
	return out
}

func (b *builder) filter(v *view, f filter) exp.Expression {
	column := col("t", f.field.Name)
	if f.target != nil {
		// Relations filter on the visible value: a hidden target is null.
		switch f.op {
		case "eq":
			return goqu.And(column.Eq(typed(f.values[0], f.field.SQLType)), exists(b.target(v, f.target, column, 0)))
		case "in":
			return goqu.And(column.In(typedValues(f.values, f.field.SQLType)...), exists(b.target(v, f.target, column, 0)))
		case "is_null":
			return goqu.Or(column.IsNull(), notExists(b.target(v, f.target, column, 0)))
		case "not_null":
			return exists(b.target(v, f.target, column, 0))
		}
		return sqlFalse
	}
	switch f.op {
	case "is_null":
		return column.IsNull()
	case "not_null":
		return column.IsNotNull()
	case "in":
		return column.In(typedValues(f.values, f.field.SQLType)...)
	case "contains":
		return column.ILike(goqu.Cast(goqu.V(f.values[0]), "text"))
	case "eq":
		return column.Eq(typed(f.values[0], f.field.SQLType))
	case "ne":
		// ne keeps rows whose value is NULL.
		return goqu.Or(column.Neq(typed(f.values[0], f.field.SQLType)), column.IsNull())
	case "lt":
		return column.Lt(typed(f.values[0], f.field.SQLType))
	case "lte":
		return column.Lte(typed(f.values[0], f.field.SQLType))
	case "gt":
		return column.Gt(typed(f.values[0], f.field.SQLType))
	case "gte":
		return column.Gte(typed(f.values[0], f.field.SQLType))
	}
	return sqlFalse
}

// Keyset condition kinds on one sort key, relative to the cursor value.
const (
	keyNull  = iota // key IS NULL (cursor value is NULL)
	keyEqual        // key = value
	keyAfter        // key strictly after value: > (asc) or < (desc), or NULL unless the key is the primary key
)

type keyCond struct{ key, kind int }

// keysetTerms describes the rows strictly after the cursor position in the
// order (k1 dir NULLS LAST, …, pk dir) as a disjunction of conjunctions.
// NULL sorts after every value in both directions, so nothing but later
// keys can follow a NULL position. The last key (primary key) is never NULL.
func keysetTerms(n int, values []*string) [][]keyCond {
	var terms [][]keyCond
	var equal []keyCond
	for i := range n {
		if values[i] == nil {
			equal = append(equal, keyCond{i, keyNull})
			continue
		}
		terms = append(terms, append(slices.Clone(equal), keyCond{i, keyAfter}))
		equal = append(equal, keyCond{i, keyEqual})
	}
	return terms
}

func keyset(keys []sortKey, alias string, values []*string) exp.Expression {
	terms := keysetTerms(len(keys), values)
	if len(terms) == 0 {
		return sqlFalse
	}
	or := make([]exp.Expression, len(terms))
	for i, term := range terms {
		conds := make([]exp.Expression, len(term))
		for j, c := range term {
			k := keys[c.key]
			column := col(alias, k.column)
			switch c.kind {
			case keyNull:
				conds[j] = column.IsNull()
			case keyEqual:
				conds[j] = column.Eq(typed(*values[c.key], k.sqlType))
			case keyAfter:
				v := typed(*values[c.key], k.sqlType)
				var after exp.Expression = column.Gt(v)
				if k.desc {
					after = column.Lt(v)
				}
				if c.key < len(keys)-1 {
					after = goqu.Or(after, column.IsNull())
				}
				conds[j] = after
			}
		}
		or[i] = goqu.And(conds...)
	}
	return goqu.Or(or...)
}

func orderBy(keys []sortKey, column func(i int, k sortKey) exp.IdentifierExpression) []exp.OrderedExpression {
	out := make([]exp.OrderedExpression, len(keys))
	for i, k := range keys {
		if k.desc {
			out[i] = column(i, k).Desc().NullsLast()
		} else {
			out[i] = column(i, k).Asc().NullsLast()
		}
	}
	return out
}

// outputSQL renders one projected field of inner row p as text (or NULL).
func (b *builder) outputSQL(v *view, o output, i int) exp.Expression {
	f := o.field
	inner := col("p", "c"+strconv.Itoa(i))
	if !f.Relation {
		return render(inner, f.SQLType)
	}
	t := o.target
	x := b.alias()
	pk := col(x, t.model.PrimaryKey)
	if f.Junction {
		j := b.alias()
		item := render(pk, t.model.PrimaryKeySQL)
		if o.expand {
			item = goqu.Func("to_json", array(x, o.expanded))
		}
		// Fetch one more than shown to compute hasMore; hidden targets are
		// filtered before the limit, so they are neither shown nor counted.
		z := dialect.From(goqu.S(f.JunctionSchema).Table(f.JunctionTable).As(j)).
			Join(source(&t.model).As(x), goqu.On(pk.Eq(col(j, f.TargetColumn)))).
			Select(goqu.L("?", item).As("v"), pk.As("o")).
			Where(col(j, f.SourceColumn).Eq(col("p", "k")), b.visible(v, t, x, 0)).
			Order(pk.Asc()).Limit(maxJunctionItems + 1)
		return dialect.From(z.As("z")).Select(goqu.Cast(goqu.L("json_agg(? ORDER BY ?)", col("z", "v"), col("z", "o")), "text"))
	}
	value := render(pk, t.model.PrimaryKeySQL)
	if o.expand {
		value = goqu.Cast(goqu.Func("to_json", array(x, o.expanded)), "text")
	}
	return dialect.From(source(&t.model).As(x)).Select(value).
		Where(pk.Eq(inner), b.visible(v, t, x, 0))
}

func array(alias string, fields []*enrollment.ModelField) exp.Expression {
	parts := make([]any, len(fields))
	for i, f := range fields {
		parts[i] = render(col(alias, f.Name), f.SQLType)
	}
	return goqu.Cast(goqu.L("ARRAY["+strings.TrimSuffix(strings.Repeat("?, ", len(parts)), ", ")+"]", parts...), "text[]")
}

// selectSQL builds the page query. The inner query finds the page (row
// predicates, filters, search, keyset, order, limit) reading only physical
// columns; the outer one renders it and resolves relations per page row.
// Result columns: one text per output, then one text per sort key.
func (b *builder) selectSQL(p *plan, conds []exp.Expression, limit int, sorted bool) (string, []any, error) {
	m := &p.coll.model
	var inner []any
	for i, o := range p.outputs {
		if !o.field.Junction {
			inner = append(inner, col("t", o.field.Name).As("c"+strconv.Itoa(i)))
		}
	}
	for i, k := range p.sort {
		inner = append(inner, col("t", k.column).As("s"+strconv.Itoa(i)))
	}
	inner = append(inner, col("t", m.PrimaryKey).As("k"))
	var outer []any
	for i, o := range p.outputs {
		outer = append(outer, b.outputSQL(p.view, o, i))
	}
	for i := range p.sort {
		outer = append(outer, goqu.Cast(col("p", "s"+strconv.Itoa(i)), "text"))
	}
	page := dialect.From(source(m).As("t")).Select(inner...).Where(conds...).Limit(uint(limit))
	if sorted {
		page = page.Order(orderBy(p.sort, func(_ int, k sortKey) exp.IdentifierExpression { return col("t", k.column) })...)
	}
	q := dialect.From(page.As("p"))
	if len(outer) > 0 {
		q = q.Select(outer...)
	} else {
		q = q.Select(goqu.L("1"))
	}
	if sorted {
		q = q.Order(orderBy(p.sort, func(i int, _ sortKey) exp.IdentifierExpression { return col("p", "s"+strconv.Itoa(i)) })...)
	}
	return q.Prepared(true).ToSQL()
}

// listSQL is the page query of plan p after the (optional) cursor values.
func listSQL(p *plan, after []*string, limit int) (string, []any, error) {
	b := &builder{public: p.view.public}
	conds := b.where(p)
	if after != nil {
		conds = append(conds, keyset(p.sort, "t", after))
	}
	return b.selectSQL(p, conds, limit+1, true)
}

func countSQL(p *plan) (string, []any, error) {
	b := &builder{public: p.view.public}
	return dialect.From(source(&p.coll.model).As("t")).Select(goqu.COUNT(goqu.Star())).
		Where(b.where(p)...).Prepared(true).ToSQL()
}

// getSQL selects one row by primary key, still under the row predicates.
func getSQL(p *plan, id string) (string, []any, error) {
	b := &builder{public: p.view.public}
	m := &p.coll.model
	conds := append(b.rows(p.coll, "t"), col("t", m.PrimaryKey).Eq(typed(id, m.PrimaryKeySQL)))
	return b.selectSQL(p, conds, 1, false)
}
