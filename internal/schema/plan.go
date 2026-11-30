package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
)

// Step is one planned change. SQL is empty for metadata-only steps.
type Step struct {
	Kind        string   `json:"kind"`
	Collection  string   `json:"collection"`
	Field       string   `json:"field,omitempty"`
	SQL         []string `json:"sql,omitempty"`
	Destructive bool     `json:"destructive,omitempty"`
	Detail      string   `json:"detail,omitempty"`
}

// Plan is the ordered list of steps that turns the current schema into the
// desired one.
type Plan struct {
	Steps []Step `json:"steps"`
}

// Destructive returns the steps that can lose data.
func (p Plan) Destructive() []Step {
	var out []Step
	for _, s := range p.Steps {
		if s.Destructive {
			out = append(out, s)
		}
	}
	return out
}

func ident(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

// fkIndexSuffix names the indexes Tsuzuri adds for foreign keys.
const fkIndexSuffix = "_fk_index"

// fkIndexName is <table>_<column>_fk_index, shortened with a hash to fit
// PostgreSQL's 63-byte identifiers.
func fkIndexName(table, column string) string {
	name := table + "_" + column + fkIndexSuffix
	if len(name) <= 63 {
		return name
	}
	h := sha256.Sum256([]byte(table + "\x00" + column))
	return name[:63-len(fkIndexSuffix)-9] + "_" + hex.EncodeToString(h[:4]) + fkIndexSuffix
}
func table(name string) string { return ident("public", name) }

type fieldKey [2]string

func index(s *Snapshot) (map[string]*Collection, map[fieldKey]*Field, map[fieldKey]*Relation) {
	cs := map[string]*Collection{}
	fs := map[fieldKey]*Field{}
	rs := map[fieldKey]*Relation{}
	for i := range s.Collections {
		cs[s.Collections[i].Collection] = &s.Collections[i]
	}
	for i := range s.Fields {
		fs[fieldKey{s.Fields[i].Collection, s.Fields[i].Field}] = &s.Fields[i]
	}
	for i := range s.Relations {
		rs[fieldKey{s.Relations[i].Collection, s.Relations[i].Field}] = &s.Relations[i]
	}
	return cs, fs, rs
}

// diff plans DDL and metadata changes from cur (with its catalog) to want.
func diff(cur *Snapshot, cat *catalog, want *Snapshot) (Plan, error) {
	curC, curF, curR := index(cur)
	wantC, wantF, wantR := index(want)
	hasTable := func(c *Collection) bool { return c != nil && c.Schema != nil }
	var fkDrops, drops, creates, adds, alters, fks, meta []Step

	// Foreign keys that change or disappear are dropped first.
	for k, col := range cat.columns {
		if col.FKName == nil || !hasTable(curC[k[0]]) {
			continue
		}
		w := wantR[fieldKey(k)]
		if !hasTable(wantC[k[0]]) {
			continue // DROP TABLE takes its constraints with it
		}
		if w == nil || w.Schema == nil || !sameFK(col, w.Schema) || wantF[fieldKey(k)] == nil {
			fkDrops = append(fkDrops, Step{Kind: "drop_relation", Collection: k[0], Field: k[1],
				SQL: []string{fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", table(k[0]), ident(*col.FKName))}})
		}
	}
	// Columns, then tables, that are no longer wanted.
	for k, f := range curF {
		if f.Schema == nil || !hasTable(curC[k[0]]) || !hasTable(wantC[k[0]]) {
			continue
		}
		if w := wantF[k]; w == nil || w.Schema == nil {
			drops = append(drops, Step{Kind: "drop_field", Collection: k[0], Field: k[1], Destructive: true,
				SQL: []string{fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", table(k[0]), ident(k[1]))}})
		}
	}
	for name, c := range curC {
		if hasTable(c) && !hasTable(wantC[name]) {
			drops = append(drops, Step{Kind: "drop_collection", Collection: name, Destructive: true,
				SQL: []string{fmt.Sprintf("DROP TABLE %s CASCADE", table(name))}})
		}
	}

	for name, c := range wantC {
		if !hasTable(c) || hasTable(curC[name]) {
			continue
		}
		pk := primaryKey(want, name)
		if _, exists := cat.tables[name]; exists {
			// Adopt the existing table (MOD-4): no DDL for the table itself;
			// its columns are reconciled by the field steps below.
			if c := cat.columns[[2]string{name, pk.Field}]; c == nil || !c.PrimaryKey {
				return Plan{}, fmt.Errorf("collection %q: existing table's primary key isn't %q", name, pk.Field)
			}
			creates = append(creates, Step{Kind: "adopt_collection", Collection: name, Detail: "existing table, no DDL"})
			continue
		}
		typ, _ := columnType(*pk)
		creates = append(creates, Step{Kind: "create_collection", Collection: name, Field: pk.Field,
			SQL: []string{fmt.Sprintf("CREATE TABLE %s (%s %s PRIMARY KEY)", table(name), ident(pk.Field), typ)}})
	}

	for k, w := range wantF {
		if w.Schema == nil {
			continue
		}
		c := cur.fieldColumn(cat, k)
		if w.Type == "unknown" {
			if c == nil {
				return Plan{}, fmt.Errorf("field %s.%s: can't create a column of unknown type", k[0], k[1])
			}
			continue // existing unsupported column: never altered
		}
		if c == nil {
			if w.Schema.IsPrimaryKey && !hasTable(curC[k[0]]) {
				continue // created with the table
			}
			adds = append(adds, Step{Kind: "create_field", Collection: k[0], Field: k[1], SQL: addColumn(*w)})
			continue
		}
		if s := alterColumn(c, *w); len(s) > 0 {
			destructive := typeChanged(c, *w)
			alters = append(alters, Step{Kind: "alter_field", Collection: k[0], Field: k[1], SQL: s, Destructive: destructive})
		}
	}

	for k, w := range wantR {
		if w.Schema == nil || wantF[k] == nil || wantF[k].Schema == nil {
			continue
		}
		col := cat.columns[[2]string(k)]
		if col != nil && col.FKName != nil && sameFK(col, w.Schema) {
			continue
		}
		// PostgreSQL doesn't index foreign keys; relational reads and the
		// cascades need it. Tsuzuri indexes the foreign keys it creates (never
		// adopted ones); the index is its own and snapshots don't list it.
		if f := wantF[k].Schema; !f.IsPrimaryKey && !f.IsUnique && !f.IsIndexed && (col == nil || !(col.FKIndexed || col.Indexed || col.Unique || col.PrimaryKey)) {
			fks = append(fks, Step{Kind: "index_relation", Collection: k[0], Field: k[1],
				SQL: []string{fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", ident(fkIndexName(k[0], k[1])), table(k[0]), ident(k[1]))}})
		}
		name := w.Schema.ConstraintName
		if name == "" {
			name = k[0] + "_" + k[1] + "_foreign"
		}
		fks = append(fks, Step{Kind: "create_relation", Collection: k[0], Field: k[1], Detail: "→ " + w.Schema.ForeignKeyTable,
			SQL: []string{fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s ON UPDATE %s",
				table(k[0]), ident(name), ident(k[1]), table(w.Schema.ForeignKeyTable), ident(w.Schema.ForeignKeyColumn),
				fkSQL(w.Schema.OnDelete), fkSQL(w.Schema.OnUpdate))}})
	}

	// Metadata-only differences, reported for review; apply rewrites all
	// metadata to match the desired snapshot.
	for name, w := range wantC {
		if c := curC[name]; c == nil || !sameJSON(c.Meta, w.Meta) || hasTable(c) != hasTable(w) {
			meta = append(meta, Step{Kind: "collection_meta", Collection: name})
		}
	}
	for name := range curC {
		if wantC[name] == nil && !hasTable(curC[name]) {
			meta = append(meta, Step{Kind: "remove_collection_meta", Collection: name})
		}
	}
	for k, w := range wantF {
		if c := curF[k]; c == nil || !sameJSON(c.Meta, w.Meta) || c.Type != w.Type {
			meta = append(meta, Step{Kind: "field_meta", Collection: k[0], Field: k[1]})
		}
	}
	for k := range curF {
		if wantF[k] == nil && curF[k].Schema == nil {
			meta = append(meta, Step{Kind: "remove_field_meta", Collection: k[0], Field: k[1]})
		}
	}
	for k, w := range wantR {
		if c := curR[k]; c == nil || !sameJSON(c.Meta, w.Meta) {
			meta = append(meta, Step{Kind: "relation_meta", Collection: k[0], Field: k[1]})
		}
	}

	var p Plan
	for _, group := range [][]Step{fkDrops, drops, creates, adds, alters, fks, meta} {
		sortSteps(group)
		p.Steps = append(p.Steps, group...)
	}
	return p, nil
}

func (s *Snapshot) fieldColumn(cat *catalog, k fieldKey) *column { return cat.columns[[2]string(k)] }

func primaryKey(s *Snapshot, collection string) *Field {
	for i := range s.Fields {
		f := &s.Fields[i]
		if f.Collection == collection && f.Schema != nil && f.Schema.IsPrimaryKey {
			return f
		}
	}
	return nil
}

func addColumn(f Field) []string {
	typ, _ := columnType(f)
	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table(f.Collection), ident(f.Field), typ)
	if d, ok := defaultSQL(f.Schema.DefaultValue); ok {
		stmt += " DEFAULT " + d
	}
	if !f.Schema.IsNullable {
		stmt += " NOT NULL"
	}
	out := []string{stmt}
	if f.Schema.IsUnique && !f.Schema.IsPrimaryKey {
		out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s UNIQUE (%s)", table(f.Collection), ident(f.Collection+"_"+f.Field+"_unique"), ident(f.Field)))
	}
	if f.Schema.IsIndexed && !f.Schema.IsUnique {
		out = append(out, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", ident(f.Collection+"_"+f.Field+"_index"), table(f.Collection), ident(f.Field)))
	}
	return out
}

func typeChanged(c *column, f Field) bool {
	want, _ := columnType(f)
	return !sameColumnType(c, want)
}

// sameColumnType compares a catalog column with a DDL type string.
func sameColumnType(c *column, ddl string) bool {
	got := c.DataType
	switch c.DataType {
	case "character varying":
		if c.MaxLength != nil {
			got = fmt.Sprintf("character varying(%d)", *c.MaxLength)
		}
	case "character":
		if c.MaxLength != nil {
			got = fmt.Sprintf("character(%d)", *c.MaxLength)
		}
	case "numeric":
		if c.Precision != nil && c.Scale != nil {
			got = fmt.Sprintf("numeric(%d,%d)", *c.Precision, *c.Scale)
		}
	}
	switch ddl {
	case "serial":
		ddl = "integer"
	case "bigserial":
		ddl = "bigint"
	}
	if c.DataType == "geometry" {
		return len(ddl) >= 8 && ddl[:8] == "geometry"
	}
	return got == ddl
}

func alterColumn(c *column, f Field) []string {
	t, col := table(f.Collection), ident(f.Field)
	var out []string
	want, _ := columnType(f)
	if !sameColumnType(c, want) {
		if want == "serial" || want == "bigserial" {
			want = map[string]string{"serial": "integer", "bigserial": "bigint"}[want]
		}
		out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s::%s", t, col, want, col, want))
	}
	if !f.Schema.IsPrimaryKey {
		if c.Nullable && !f.Schema.IsNullable {
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", t, col))
		} else if !c.Nullable && f.Schema.IsNullable {
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL", t, col))
		}
	}
	if !f.Schema.HasAutoIncrement && !sameJSON(parseDefault(c.Default), f.Schema.DefaultValue) {
		if d, ok := defaultSQL(f.Schema.DefaultValue); ok {
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s", t, col, d))
		} else {
			out = append(out, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", t, col))
		}
	}
	if !f.Schema.IsPrimaryKey {
		switch {
		case f.Schema.IsUnique && !c.Unique:
			out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s UNIQUE (%s)", t, ident(f.Collection+"_"+f.Field+"_unique"), col))
		case !f.Schema.IsUnique && c.Unique && c.UniqueName != nil:
			out = append(out, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT IF EXISTS %s", t, ident(*c.UniqueName)),
				fmt.Sprintf("DROP INDEX IF EXISTS %s", ident("public", *c.UniqueName)))
		}
		switch {
		case f.Schema.IsIndexed && !f.Schema.IsUnique && !c.Indexed:
			out = append(out, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", ident(f.Collection+"_"+f.Field+"_index"), t, col))
		case !f.Schema.IsIndexed && c.Indexed && c.IndexName != nil:
			out = append(out, fmt.Sprintf("DROP INDEX %s", ident("public", *c.IndexName)))
		}
	}
	return out
}

func sameFK(c *column, s *RelationSchema) bool {
	return c.FKTable != nil && *c.FKTable == s.ForeignKeyTable && c.FKColumn != nil && *c.FKColumn == s.ForeignKeyColumn &&
		c.FKDelete == normFK(s.OnDelete) && c.FKUpdate == normFK(s.OnUpdate)
}

func normFK(a string) string {
	if a == "" {
		return "NO ACTION"
	}
	return a
}

func fkSQL(a string) string {
	switch a := normFK(a); a {
	case "NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT":
		return a
	}
	return "NO ACTION"
}

func sameJSON(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	var va, vb any
	_ = json.Unmarshal(ja, &va)
	_ = json.Unmarshal(jb, &vb)
	return reflect.DeepEqual(va, vb)
}

func sortSteps(s []Step) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1].Collection+"\x00"+s[j-1].Field > s[j].Collection+"\x00"+s[j].Field; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}
