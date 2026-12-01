package query

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is what the engine needs from pgx.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Engine runs queries against one model.
type Engine struct {
	Model  *Model
	Limits Limits
}

// Result of a read.
type Result struct {
	Data     json.RawMessage // array for lists, object for single items
	Meta     map[string]any  // total_count / filter_count when requested
	Revision string          // PostgreSQL row version for a conditional write
	// NextCursor holds the keyset position after the last row when the
	// query asked for cursors and more rows may follow; nil on the last page.
	NextCursor []any
}

// collection returns c when the caller may read it.
func (e *Engine) collection(name string, perms Permissions) (*Collection, error) {
	c := e.Model.Collections[name]
	if c == nil {
		return nil, forbidden("collection %q doesn't exist or isn't permitted", name)
	}
	if perms != nil && !perms.Admin() {
		if _, ok := perms.ReadRules(name); !ok {
			return nil, forbidden("collection %q doesn't exist or isn't permitted", name)
		}
	}
	return c, nil
}

// List reads items of a collection. perms limits rows and fields; nil reads
// everything.
func (e *Engine) List(ctx context.Context, db DB, collection string, q *Query, perms Permissions) (*Result, error) {
	c, err := e.collection(collection, perms)
	if err != nil {
		return nil, err
	}
	if len(q.Aggregate) > 0 || len(q.GroupBy) > 0 {
		return e.aggregate(ctx, db, c, q, perms)
	}
	b := &builder{m: e.Model, lim: e.Limits, perms: perms}
	sql, keys, err := e.selectSQLKeys(b, c, q, nil)
	if err != nil {
		return nil, err
	}
	var res *Result
	if q.WantCursor {
		res, err = collectKeyset(ctx, db, sql, b.args, len(keys), q.Limit)
	} else {
		var data json.RawMessage
		data, err = collect(ctx, db, sql, b.args)
		res = &Result{Data: data}
	}
	if err != nil {
		return nil, err
	}
	if res.Meta, err = e.meta(ctx, db, c, q, perms); err != nil {
		return nil, err
	}
	return res, nil
}

// One reads a single item by primary key. Missing items and items the
// caller can't read both return a 404 Error.
func (e *Engine) One(ctx context.Context, db DB, collection, id string, q *Query, perms Permissions) (*Result, error) {
	c, err := e.collection(collection, perms)
	if err != nil {
		return nil, err
	}
	b := &builder{m: e.Model, lim: e.Limits, perms: perms}
	one := *q
	one.Filter, one.Search, one.Sort, one.Offset, one.Limit = nil, "", nil, 0, 1
	sql, err := e.selectSQL(b, c, &one, &id)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, b.args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, dbError(err)
		}
		return nil, &Error{Status: 404, Code: "not_found", Msg: "item not found"}
	}
	var raw json.RawMessage
	result := &Result{}
	columns := []any{&raw}
	if one.WithRevision {
		columns = append(columns, &result.Revision)
	}
	if err := rows.Scan(columns...); err != nil {
		return nil, err
	}
	result.Data = raw
	return result, rows.Err()
}

func (e *Engine) selectSQL(b *builder, c *Collection, q *Query, id *string) (string, error) {
	sql, _, err := e.selectSQLKeys(b, c, q, id)
	return sql, err
}

// selectSQLKeys also returns the sort keys; with WantCursor the statement
// selects their values after the JSON column, as text.
func (e *Engine) selectSQLKeys(b *builder, c *Collection, q *Query, id *string) (string, []sortKey, error) {
	sql, keys, err := e.buildSelect(b, c, q, id)
	return sql, keys, err
}

func (e *Engine) buildSelect(b *builder, c *Collection, q *Query, id *string) (string, []sortKey, error) {
	ta := b.alias()
	tree := fieldTree(q.Fields)
	for name, real := range q.Alias {
		if c.Fields[real] == nil {
			return "", nil, forbidden("alias %q points to unknown field %q", name, real)
		}
	}
	obj, err := b.object(c, ta, tree, q.Deep, q.Alias)
	if err != nil {
		return "", nil, err
	}
	var where []string
	if id != nil {
		where = append(where, fmt.Sprintf("%s = %s", col(ta, c.PrimaryKey), b.arg(*id, castFor(c.Fields[c.PrimaryKey]))))
	}
	w, err := b.where(c, ta, q.Filter)
	if err != nil {
		return "", nil, err
	}
	if w != "" {
		where = append(where, w)
	}
	if s := b.search(c, ta, q.Search); s != "" {
		where = append(where, s)
	}
	if rc, err := b.rowCond(c, ta); err != nil {
		return "", nil, err
	} else if rc != "" {
		where = append(where, rc)
	}
	keys, err := b.sortKeys(c, ta, q.Sort)
	if err != nil {
		return "", nil, err
	}
	if q.Cursor != nil {
		cond, err := b.after(keys, q.Cursor)
		if err != nil {
			return "", nil, err
		}
		where = append(where, cond)
	}
	order := orderSQL(keys)
	sel := obj
	if id != nil && q.WithRevision {
		sel += ", " + RowRevision(ta)
	}
	if q.WantCursor {
		for _, k := range keys {
			sel += ", (" + k.expr + ")::text"
		}
	}
	page := ""
	if q.Limit >= 0 {
		limit := q.Limit
		if q.WantCursor {
			limit++ // one extra row tells whether another page exists
		}
		page += fmt.Sprintf(" LIMIT %d", limit)
	}
	if q.Offset > 0 {
		page += fmt.Sprintf(" OFFSET %d", q.Offset)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	if id != nil {
		// One item: the revision needs the physical row (tableoid, ctid).
		return fmt.Sprintf("SELECT %s FROM %s %s%s ORDER BY %s%s", sel, table(c.Name), ta, cond, order, page), keys, nil
	}
	// A page of items: choose the rows first, then build each row's JSON.
	// With the JSON (and its relational subqueries) in the same SELECT as
	// OFFSET, PostgreSQL builds it for every skipped row too: offset 40 000
	// with a few relations took 5.5 s instead of 0.2 s.
	return fmt.Sprintf("SELECT %s FROM (SELECT %s.* FROM %s %s%s ORDER BY %s%s) %s ORDER BY %s",
		sel, ta, table(c.Name), ta, cond, order, page, ta, order), keys, nil
}

// RowRevision identifies a PostgreSQL tuple version, including the physical
// table for partitioned collections. The alias is supplied by the compiler.
func RowRevision(alias string) string {
	return fmt.Sprintf("concat(%[1]s.tableoid, ':', %[1]s.xmin, ':', %[1]s.ctid)", alias)
}

func (e *Engine) meta(ctx context.Context, db DB, c *Collection, q *Query, perms Permissions) (map[string]any, error) {
	if len(q.Meta) == 0 {
		return nil, nil
	}
	out := map[string]any{}
	for _, m := range q.Meta {
		switch m {
		case "total_count", "*":
			// Counts only rows the caller may read.
			b := &builder{m: e.Model, lim: e.Limits, perms: perms}
			ta := b.alias()
			sql := fmt.Sprintf("SELECT count(*) FROM %s %s", table(c.Name), ta)
			rc, err := b.rowCond(c, ta)
			if err != nil {
				return nil, err
			}
			if rc != "" {
				sql += " WHERE " + rc
			}
			var n int64
			if err := db.QueryRow(ctx, sql, b.args...).Scan(&n); err != nil {
				return nil, dbError(err)
			}
			out["total_count"] = n
		}
		if m == "filter_count" || m == "*" {
			b := &builder{m: e.Model, lim: e.Limits, perms: perms}
			ta := b.alias()
			var where []string
			if rc, err := b.rowCond(c, ta); err != nil {
				return nil, err
			} else if rc != "" {
				where = append(where, rc)
			}
			w, err := b.where(c, ta, q.Filter)
			if err != nil {
				return nil, err
			}
			if w != "" {
				where = append(where, w)
			}
			if s := b.search(c, ta, q.Search); s != "" {
				where = append(where, s)
			}
			sql := fmt.Sprintf("SELECT count(*) FROM %s %s", table(c.Name), ta)
			if len(where) > 0 {
				sql += " WHERE " + strings.Join(where, " AND ")
			}
			var n int64
			if err := db.QueryRow(ctx, sql, b.args...).Scan(&n); err != nil {
				return nil, dbError(err)
			}
			out["filter_count"] = n
		}
	}
	return out, nil
}

// aggregate runs aggregate[fn]=field and groupBy queries.
func (e *Engine) aggregate(ctx context.Context, db DB, c *Collection, q *Query, perms Permissions) (*Result, error) {
	b := &builder{m: e.Model, lim: e.Limits, perms: perms}
	ta := b.alias()
	type kv struct{ k, v string }
	var outs []kv
	var groupExprs []string
	groupKey := map[string]string{} // sort name → expression
	for _, g := range q.GroupBy {
		if m := funcField.FindStringSubmatch(g); m != nil {
			expr, err := b.funcExpr(c, ta, m[1], m[2])
			if err != nil {
				return nil, err
			}
			outs = append(outs, kv{m[2] + "_" + m[1], expr + "::text"})
			groupExprs = append(groupExprs, expr)
			groupKey[g] = expr
			continue
		}
		f := c.Fields[g]
		if f == nil || (f.Kind != Column && f.Kind != ManyToOne) || !b.fieldAllowed(c, g) {
			return nil, forbidden("field %q can't be grouped", g)
		}
		outs = append(outs, kv{g, format(col(ta, g), f)})
		groupExprs = append(groupExprs, col(ta, g))
		groupKey[g] = col(ta, g)
	}
	fns := make([]string, 0, len(q.Aggregate))
	for fn := range q.Aggregate {
		fns = append(fns, fn)
	}
	slices.Sort(fns)
	for _, fn := range fns {
		fields := q.Aggregate[fn]
		if fn == "countAll" || (fn == "count" && slices.Contains(fields, "*") && len(fields) == 1) {
			outs = append(outs, kv{fn, "count(*)::text"})
			continue
		}
		var inner []string
		for _, name := range fields {
			f := c.Fields[name]
			if f == nil || f.Kind == Presentation || f.Kind == OneToMany || !b.fieldAllowed(c, name) {
				return nil, forbidden("field %q can't be aggregated", name)
			}
			x := col(ta, name)
			var expr string
			switch fn {
			case "count":
				expr = fmt.Sprintf("count(%s)::text", x)
			case "countDistinct":
				expr = fmt.Sprintf("count(DISTINCT %s)::text", x)
			case "sum":
				expr = fmt.Sprintf("sum(%s)::text", x)
			case "sumDistinct":
				expr = fmt.Sprintf("sum(DISTINCT %s)::text", x)
			case "avg":
				expr = fmt.Sprintf("avg(%s)::text", x)
			case "avgDistinct":
				expr = fmt.Sprintf("avg(DISTINCT %s)::text", x)
			case "min", "max":
				expr = format(fmt.Sprintf("%s(%s)", fn, x), f)
			}
			inner = append(inner, "'"+strings.ReplaceAll(name, "'", "''")+"'", expr)
		}
		outs = append(outs, kv{fn, "json_build_object(" + strings.Join(inner, ", ") + ")"})
	}
	obj := buildObject(func(yield func(k, v string)) {
		for _, o := range outs {
			yield(o.k, o.v)
		}
	})
	var where []string
	w, err := b.where(c, ta, q.Filter)
	if err != nil {
		return nil, err
	}
	if w != "" {
		where = append(where, w)
	}
	if s := b.search(c, ta, q.Search); s != "" {
		where = append(where, s)
	}
	if rc, err := b.rowCond(c, ta); err != nil {
		return nil, err
	} else if rc != "" {
		where = append(where, rc)
	}
	sql := fmt.Sprintf("SELECT %s FROM %s %s", obj, table(c.Name), ta)
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	if len(groupExprs) > 0 {
		sql += " GROUP BY " + strings.Join(groupExprs, ", ")
		var order []string
		for _, s := range q.Sort {
			desc := strings.HasPrefix(s, "-")
			expr, ok := groupKey[strings.TrimPrefix(s, "-")]
			if !ok {
				return nil, invalid("sort field %q must be in groupBy", s)
			}
			if desc {
				expr += " DESC"
			}
			order = append(order, expr)
		}
		order = append(order, groupExprs...)
		sql += " ORDER BY " + strings.Join(order, ", ")
		if q.Limit >= 0 {
			sql += fmt.Sprintf(" LIMIT %d", q.Limit)
		}
		if q.Offset > 0 {
			sql += fmt.Sprintf(" OFFSET %d", q.Offset)
		}
	}
	data, err := collect(ctx, db, sql, b.args)
	if err != nil {
		return nil, err
	}
	return &Result{Data: data}, nil
}

func collect(ctx context.Context, db DB, sql string, args []any) (json.RawMessage, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		items = append(items, raw)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(err)
	}
	return json.Marshal(items)
}

// dbError turns invalid input values (bad UUIDs, dates, numbers) into
// 400s instead of 500s.
func dbError(err error) error {
	var pg *pgconn.PgError
	if ok := asPg(err, &pg); ok {
		switch pg.Code[:2] {
		case "22": // data exception: invalid text representation, out of range…
			return invalid("invalid value in query: %s", pg.Message)
		}
	}
	return err
}

func asPg(err error, target **pgconn.PgError) bool {
	for err != nil {
		if pg, ok := err.(*pgconn.PgError); ok {
			*target = pg
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
