package query

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// sortKey is one ORDER BY term. The last key is always the primary key.
type sortKey struct {
	expr string
	desc bool
	cast string // SQL type to bind cursor values back
}

// sortKeys resolves sort specs into keys, appending the primary key as the
// final tiebreaker so every row has a unique position.
func (b *builder) sortKeys(c *Collection, ta string, specs []string) ([]sortKey, error) {
	var keys []sortKey
	hasPK := false
	for _, s := range specs {
		desc := strings.HasPrefix(s, "-")
		name := strings.TrimPrefix(s, "-")
		expr, err := b.sortExpr(c, ta, name)
		if err != nil {
			return nil, err
		}
		cast := "text"
		if m := funcField.FindStringSubmatch(name); m != nil {
			cast = "integer"
		} else if f := fieldAt(b.m, c, name); f != nil {
			cast = castFor(f)
		}
		if name == c.PrimaryKey {
			hasPK = true
		}
		keys = append(keys, sortKey{expr: expr, desc: desc, cast: cast})
	}
	if !hasPK {
		keys = append(keys, sortKey{expr: col(ta, c.PrimaryKey), cast: castFor(c.Fields[c.PrimaryKey])})
	}
	return keys, nil
}

// fieldAt follows a many-to-one path to the field it sorts by.
func fieldAt(m *Model, c *Collection, path string) *Field {
	head, rest, nested := strings.Cut(path, ".")
	f := c.Fields[head]
	if f == nil || !nested {
		return f
	}
	if t := m.Collections[f.Related]; t != nil {
		return fieldAt(m, t, rest)
	}
	return nil
}

func orderSQL(keys []sortKey) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k.expr
		if k.desc {
			parts[i] += " DESC"
		}
	}
	return strings.Join(parts, ", ")
}

// after builds the keyset condition "row comes after cursor" for the ORDER
// BY above, following PostgreSQL's default NULL placement (NULLS LAST for
// ascending, NULLS FIRST for descending), as an OR of prefix-equal terms:
// (k1 > v1) OR (k1 = v1 AND k2 > v2) OR …
func (b *builder) after(keys []sortKey, cursor []any) (string, error) {
	if len(cursor) != len(keys) {
		return "", invalid("cursor doesn't match this query")
	}
	var ors []string
	for i, k := range keys {
		var ands []string
		for j := 0; j < i; j++ {
			ands = append(ands, b.equal(keys[j], cursor[j]))
		}
		ands = append(ands, b.beyond(k, cursor[i]))
		ors = append(ors, "("+strings.Join(ands, " AND ")+")")
	}
	return "(" + strings.Join(ors, " OR ") + ")", nil
}

func (b *builder) equal(k sortKey, v any) string {
	if v == nil {
		return k.expr + " IS NULL"
	}
	return fmt.Sprintf("%s = %s", k.expr, b.arg(v, k.cast))
}

// beyond: strictly after v in this key's direction.
func (b *builder) beyond(k sortKey, v any) string {
	switch {
	case !k.desc && v == nil:
		return "false" // NULLS LAST: nothing after NULL
	case !k.desc:
		return fmt.Sprintf("(%s > %s OR %s IS NULL)", k.expr, b.arg(v, k.cast), k.expr)
	case v == nil:
		return k.expr + " IS NOT NULL" // NULLS FIRST: every value follows NULL
	default:
		return fmt.Sprintf("%s < %s", k.expr, b.arg(v, k.cast))
	}
}

func collectKeyset(ctx context.Context, db DB, sql string, args []any, nkeys, limit int) (*Result, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	items := []json.RawMessage{}
	var last []any
	more := false
	for rows.Next() {
		if limit >= 0 && len(items) == limit {
			more = true
			break
		}
		vals := make([]any, 1+nkeys)
		var raw json.RawMessage
		vals[0] = &raw
		keys := make([]*string, nkeys)
		for i := range keys {
			vals[1+i] = &keys[i]
		}
		if err := rows.Scan(vals...); err != nil {
			return nil, err
		}
		items = append(items, raw)
		last = make([]any, nkeys)
		for i, k := range keys {
			if k != nil {
				last[i] = *k
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(err)
	}
	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	res := &Result{Data: data}
	if more {
		res.NextCursor = last
	}
	return res, nil
}
