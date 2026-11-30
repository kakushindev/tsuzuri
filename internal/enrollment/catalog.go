package enrollment

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

// Only catalog metadata is inspected, never expressions, comments, sample rows
// or statistics. All identifiers from the operator are query *values*.
type column struct {
	Number     int16  `json:"number"`
	Name       string `json:"name"`
	TypeSchema string `json:"typeSchema"`
	DBType     string `json:"dbType"`
	Modifier   int32  `json:"modifier"`
	NotNull    bool   `json:"notNull"`
	HasDefault bool   `json:"hasDefault"`
	Identity   string `json:"identity,omitempty"`
	Generated  string `json:"generated,omitempty"`
	Collation  uint32 `json:"collation"`
	Type       string `json:"type,omitempty"`
	Widget     string `json:"widget,omitempty"`
	Supported  bool   `json:"supported"`
	Reason     string `json:"reason,omitempty"`
}

type foreignKey struct {
	OID           uint32   `json:"oid"`
	Columns       []string `json:"columns"`
	Target        source   `json:"target"`
	TargetOID     uint32   `json:"targetOid"`
	TargetColumns []string `json:"targetColumns"`
	Usable        bool     `json:"usable"`
}

type table struct {
	source
	OID         uint32       `json:"oid"`
	Kind        string       `json:"kind"`
	Inherited   bool         `json:"inherited"`
	PrimaryKey  []string     `json:"primaryKey"`
	Columns     []column     `json:"columns"`
	ForeignKeys []foreignKey `json:"foreignKeys"`
	Supported   bool         `json:"supported"`
	Reason      string       `json:"reason,omitempty"`
}

func scalar(namespace, typ string) (string, string) {
	if namespace == "pg_catalog" {
		switch typ {
		case "int2", "int4":
			return "integer", "number"
		case "int8":
			return "bigint-string", "text"
		case "numeric":
			return "decimal-string", "text"
		case "float4", "float8":
			return "number", "number"
		case "text", "varchar", "bpchar":
			return "string", "text"
		case "uuid":
			return "uuid", "text"
		case "bool":
			return "boolean", "checkbox"
		case "date":
			return "date", "date"
		case "time":
			return "time", "time"
		case "timestamp", "timestamptz":
			return "datetime", "datetime"
		case "json", "jsonb":
			return "json", "json"
		}
	}
	return "", ""
}

func catalogName(table string) string {
	return pgx.Identifier{database.CatalogSchema, table}.Sanitize()
}

func tableQuery(schema, table string) (string, []any, error) {
	c, n := goqu.T("c"), goqu.T("n")
	inherits := database.Dialect.From(database.Catalog(database.PGInherits)).
		Select(goqu.L("1")).Where(goqu.Or(goqu.C("inhparent").Eq(c.Col("oid")), goqu.C("inhrelid").Eq(c.Col("oid"))))
	primary := goqu.L("ARRAY(SELECT a.attname::text FROM "+catalogName(database.PGConstraint)+
		" p, unnest(p.conkey) WITH ORDINALITY k(num,ord) JOIN "+catalogName(database.PGAttribute)+
		" a ON a.attrelid = ? AND a.attnum = k.num WHERE p.conrelid = ? AND p.contype = 'p' ORDER BY k.ord)",
		c.Col("oid"), c.Col("oid"))
	return database.Dialect.From(database.Catalog(database.PGClass).As("c")).
		Join(database.Catalog(database.PGNamespace).As("n"), goqu.On(n.Col("oid").Eq(c.Col("relnamespace")))).
		Select(c.Col("oid"), goqu.Cast(c.Col("relkind"), "text"), goqu.L("EXISTS ?", inherits), primary).
		Where(n.Col("nspname").Eq(schema), c.Col("relname").Eq(table)).Prepared(true).ToSQL()
}

func columnsQuery(oid uint32) (string, []any, error) {
	a, t, n := goqu.T("a"), goqu.T("t"), goqu.T("n")
	return database.Dialect.From(database.Catalog(database.PGAttribute).As("a")).
		Join(database.Catalog(database.PGType).As("t"), goqu.On(t.Col("oid").Eq(a.Col("atttypid")))).
		Join(database.Catalog(database.PGNamespace).As("n"), goqu.On(n.Col("oid").Eq(t.Col("typnamespace")))).
		Select(a.Col("attnum"), a.Col("attname"), n.Col("nspname"), t.Col("typname"), a.Col("atttypmod"),
			a.Col("attnotnull"), a.Col("atthasdef"), goqu.Cast(a.Col("attidentity"), "text"),
			goqu.Cast(a.Col("attgenerated"), "text"), a.Col("attcollation")).
		Where(a.Col("attrelid").Eq(oid), a.Col("attnum").Gt(0), a.Col("attisdropped").IsFalse()).
		Order(a.Col("attnum").Asc()).Prepared(true).ToSQL()
}

func foreignKeysQuery(oid uint32) (string, []any, error) {
	f, r, n := goqu.T("f"), goqu.T("r"), goqu.T("n")
	attributes := catalogName(database.PGAttribute)
	columns := goqu.L("ARRAY(SELECT a.attname::text FROM unnest(f.conkey) WITH ORDINALITY k(num,ord) JOIN " +
		attributes + " a ON a.attrelid=f.conrelid AND a.attnum=k.num ORDER BY k.ord)")
	targetColumns := goqu.L("ARRAY(SELECT a.attname::text FROM unnest(f.confkey) WITH ORDINALITY k(num,ord) JOIN " +
		attributes + " a ON a.attrelid=r.oid AND a.attnum=k.num ORDER BY k.ord)")
	inherited := database.Dialect.From(database.Catalog(database.PGInherits)).Select(goqu.L("1")).
		Where(goqu.Or(goqu.C("inhparent").Eq(r.Col("oid")), goqu.C("inhrelid").Eq(r.Col("oid"))))
	p := goqu.T("p")
	primary := database.Dialect.From(database.Catalog(database.PGConstraint).As("p")).Select(goqu.L("1")).
		Where(p.Col("conrelid").Eq(r.Col("oid")), p.Col("contype").Eq("p"), p.Col("conkey").Eq(f.Col("confkey")))
	a, typ, ns := goqu.T("a"), goqu.T("t"), goqu.T("tn")
	supported := database.Dialect.From(database.Catalog(database.PGAttribute).As("a")).
		Join(database.Catalog(database.PGType).As("t"), goqu.On(typ.Col("oid").Eq(a.Col("atttypid")))).
		Join(database.Catalog(database.PGNamespace).As("tn"), goqu.On(ns.Col("oid").Eq(typ.Col("typnamespace")))).
		Select(goqu.L("1")).Where(a.Col("attrelid").Eq(r.Col("oid")), a.Col("attnum").Eq(goqu.L("?[1]", f.Col("confkey"))),
		ns.Col("nspname").Eq(database.CatalogSchema), typ.Col("typname").In([]string{"int2", "int4", "int8", "uuid"}))
	usable := goqu.And(f.Col("convalidated").IsTrue(), goqu.Func("cardinality", f.Col("conkey")).Eq(1),
		goqu.Func("cardinality", f.Col("confkey")).Eq(1), r.Col("relkind").Eq("r"),
		goqu.L("NOT EXISTS ?", inherited), goqu.L("EXISTS ?", primary), goqu.L("EXISTS ?", supported))
	return database.Dialect.From(database.Catalog(database.PGConstraint).As("f")).
		Join(database.Catalog(database.PGClass).As("r"), goqu.On(r.Col("oid").Eq(f.Col("confrelid")))).
		Join(database.Catalog(database.PGNamespace).As("n"), goqu.On(n.Col("oid").Eq(r.Col("relnamespace")))).
		Select(f.Col("oid"), columns, n.Col("nspname"), r.Col("relname"), r.Col("oid"), targetColumns, usable).
		Where(f.Col("conrelid").Eq(oid), f.Col("contype").Eq("f")).
		Order(f.Col("oid").Asc()).Limit(257).Prepared(true).ToSQL()
}

// Mention pg_temp explicitly so a session's temporary relations cannot shadow
// catalog objects even if this pool connection has been used for other work.
const catalogPath = `SET LOCAL search_path TO pg_catalog, pg_temp`

type catalog struct {
	tx     pgx.Tx
	tables map[source]*table
}

func (cat *catalog) inspect(ctx context.Context, s source) (*table, error) {
	if !s.allowed() {
		return nil, errors.New("invalid or reserved source")
	}
	if t := cat.tables[s]; t != nil {
		return t, nil
	}
	t := &table{source: s}
	query, args, buildErr := tableQuery(s.Schema, s.Table)
	if buildErr != nil {
		return nil, buildErr
	}
	if err := cat.tx.QueryRow(ctx, query, args...).Scan(&t.OID, &t.Kind, &t.Inherited, &t.PrimaryKey); err != nil {
		return nil, fmt.Errorf("inspect %q.%q: %w", s.Schema, s.Table, err)
	}
	query, args, buildErr = columnsQuery(t.OID)
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err := cat.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	t.Columns, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (column, error) {
		var c column
		err := row.Scan(&c.Number, &c.Name, &c.TypeSchema, &c.DBType, &c.Modifier, &c.NotNull, &c.HasDefault, &c.Identity, &c.Generated, &c.Collation)
		c.Type, c.Widget = scalar(c.TypeSchema, c.DBType)
		c.Supported = c.Type != ""
		if !c.Supported {
			c.Reason = "unsupported PostgreSQL type"
		}
		return c, err
	})
	if err != nil {
		return nil, err
	}
	query, args, buildErr = foreignKeysQuery(t.OID)
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err = cat.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	t.ForeignKeys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (foreignKey, error) {
		var f foreignKey
		err := row.Scan(&f.OID, &f.Columns, &f.Target.Schema, &f.Target.Table, &f.TargetOID, &f.TargetColumns, &f.Usable)
		f.Usable = f.Usable && f.Target.allowed()
		return f, err
	})
	if err != nil {
		return nil, err
	}
	if len(t.ForeignKeys) > 256 {
		return nil, errors.New("table exceeds the 256 foreign key inspection limit")
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		if !c.Supported {
			continue
		}
		fk, err := t.relation(c.Name)
		if err != nil {
			c.Supported, c.Reason = false, err.Error()
		} else if fk != nil {
			c.Widget = "relation"
		}
	}
	switch {
	case t.Kind != "r" || t.Inherited:
		t.Reason = "only ordinary, non-inherited tables are supported"
	case len(t.PrimaryKey) != 1:
		t.Reason = "collection requires a single-column primary key"
	default:
		pk := t.column(t.PrimaryKey[0])
		if pk == nil || pk.Type != "uuid" && pk.Type != "integer" && pk.Type != "bigint-string" {
			t.Reason = "collection primary key must be UUID or integer"
		}
	}
	t.Supported = t.Reason == ""
	// Each collection source is unique. Cache only reusable junctions, not
	// every column of every business table for the lifetime of a request.
	if len(t.PrimaryKey) == 2 && len(t.Columns) == 2 && len(t.ForeignKeys) == 2 {
		cat.tables[s] = t
	}
	return t, nil
}

func (t *table) column(name string) *column {
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

func (t *table) relation(col string) (*foreignKey, error) {
	var fk *foreignKey
	for i := range t.ForeignKeys {
		f := &t.ForeignKeys[i]
		if !slices.Contains(f.Columns, col) {
			continue
		}
		if fk != nil || !f.Usable {
			return nil, errors.New("ambiguous or unsupported foreign key")
		}
		fk = f
	}
	return fk, nil
}
