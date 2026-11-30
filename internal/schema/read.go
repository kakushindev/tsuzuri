package schema

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is the subset of pgx used here; a pgx.Tx or *pgxpool.Pool satisfies it.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Version is written into exported snapshots.
const Version = "2.0.0-dev"

type column struct {
	Table, Name, DataType         string
	MaxLength, Precision, Scale   *int
	Nullable, Generated, Identity bool
	Default, GenerationExpr       *string
	Ordinal                       int
	PrimaryKey, Unique, Indexed   bool
	FKIndexed                     bool    // has the index Tsuzuri adds for a foreign key
	UniqueName, IndexName         *string // constraint or index to drop
	FKName, FKTable, FKColumn     *string
	FKUpdate, FKDelete            string
}

type catalog struct {
	tables  map[string][]*column // public tables, columns in ordinal order
	columns map[[2]string]*column
}

// reserved tables are never collections.
func reserved(table string) bool {
	return strings.HasPrefix(table, "tsuzuri_") || strings.HasPrefix(table, "directus_") || table == "goose_db_version"
}

func loadCatalog(ctx context.Context, db DB) (*catalog, error) {
	cat := &catalog{tables: map[string][]*column{}, columns: map[[2]string]*column{}}
	rows, err := db.Query(ctx, `
		SELECT c.table_name, c.column_name, c.data_type, c.character_maximum_length::int,
		       c.numeric_precision::int, c.numeric_scale::int, c.is_nullable = 'YES', c.column_default,
		       c.is_generated = 'ALWAYS', c.generation_expression, c.is_identity = 'YES', c.ordinal_position::int,
		       c.udt_name
		FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE'
		ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		c := &column{}
		var udt string
		if err := rows.Scan(&c.Table, &c.Name, &c.DataType, &c.MaxLength, &c.Precision, &c.Scale, &c.Nullable,
			&c.Default, &c.Generated, &c.GenerationExpr, &c.Identity, &c.Ordinal, &udt); err != nil {
			rows.Close()
			return nil, err
		}
		if c.DataType == "USER-DEFINED" && udt == "geometry" {
			c.DataType = "geometry"
		}
		cat.tables[c.Table] = append(cat.tables[c.Table], c)
		cat.columns[[2]string{c.Table, c.Name}] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Single-column primary key, unique and foreign key constraints.
	rows, err = db.Query(ctx, `
		SELECT rel.relname, con.contype::text, con.conname, att.attname,
		       frel.relname, fatt.attname, con.confupdtype::text, con.confdeltype::text
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		JOIN pg_namespace n ON n.oid = rel.relnamespace
		JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = con.conkey[1]
		LEFT JOIN pg_class frel ON frel.oid = con.confrelid
		LEFT JOIN pg_attribute fatt ON fatt.attrelid = con.confrelid AND fatt.attnum = con.confkey[1]
		WHERE n.nspname = 'public' AND con.contype IN ('p', 'u', 'f') AND cardinality(con.conkey) = 1
		ORDER BY con.conname`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var table, kind, name, col, upd, del string
		var ftable, fcol *string
		if err := rows.Scan(&table, &kind, &name, &col, &ftable, &fcol, &upd, &del); err != nil {
			rows.Close()
			return nil, err
		}
		c := cat.columns[[2]string{table, col}]
		if c == nil {
			continue
		}
		switch kind {
		case "p":
			c.PrimaryKey, c.Unique = true, true
		case "u":
			n := name
			c.Unique, c.UniqueName = true, &n
		case "f":
			n := name
			c.FKName, c.FKTable, c.FKColumn = &n, ftable, fcol
			c.FKUpdate, c.FKDelete = fkAction(upd), fkAction(del)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Single-column indexes that aren't the primary key.
	rows, err = db.Query(ctx, `
		SELECT t.relname, a.attname, i.indisunique, ic.relname,
		       EXISTS (SELECT 1 FROM pg_constraint con WHERE con.conindid = i.indexrelid)
		FROM pg_index i
		JOIN pg_class t ON t.oid = i.indrelid
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = i.indkey[0]
		WHERE n.nspname = 'public' AND i.indnkeyatts = 1 AND NOT i.indisprimary AND i.indpred IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var table, col, index string
		var unique, constraint bool
		if err := rows.Scan(&table, &col, &unique, &index, &constraint); err != nil {
			rows.Close()
			return nil, err
		}
		if c := cat.columns[[2]string{table, col}]; c != nil && !constraint {
			if strings.HasSuffix(index, fkIndexSuffix) && !unique {
				c.FKIndexed = true // managed with the relation, not part of snapshots
				continue
			}
			if unique {
				c.Unique, c.UniqueName = true, &index
			} else {
				c.Indexed, c.IndexName = true, &index
			}
		}
	}
	rows.Close()
	return cat, rows.Err()
}

func fkAction(code string) string {
	return map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}[code]
}

func (c *column) schema() *FieldSchema {
	auto := c.Identity || (c.Default != nil && strings.HasPrefix(*c.Default, "nextval("))
	return &FieldSchema{
		Name: c.Name, Table: c.Table, DataType: c.DataType, DefaultValue: parseDefault(c.Default),
		MaxLength: c.MaxLength, NumericPrecision: c.Precision, NumericScale: c.Scale,
		IsNullable: c.Nullable, IsUnique: c.Unique, IsIndexed: c.Indexed, IsPrimaryKey: c.PrimaryKey,
		IsGenerated: c.Generated, GenerationExpression: c.GenerationExpr, HasAutoIncrement: auto,
		ForeignKeyTable: c.FKTable, ForeignKeyColumn: c.FKColumn,
	}
}

// Drift is a difference between stored metadata and the database catalog,
// caused by DDL made outside Tsuzuri (MOD-13).
type Drift struct {
	Collection string `json:"collection"`
	Field      string `json:"field,omitempty"`
	Problem    string `json:"problem"`
}

// Read exports the current schema: metadata from tsuzuri_* joined with the
// catalog. Drift is returned alongside; callers decide whether it's fatal.
func Read(ctx context.Context, db DB) (*Snapshot, []Drift, error) {
	cat, err := loadCatalog(ctx, db)
	if err != nil {
		return nil, nil, fmt.Errorf("read catalog: %w", err)
	}
	s := &Snapshot{Version: 1, Tsuzuri: Version, Vendor: "postgres", Collections: []Collection{}, Fields: []Field{}, Relations: []Relation{}}
	var drift []Drift

	rows, err := db.Query(ctx, `
		SELECT collection, icon, note, display_template, hidden, singleton, translations, archive_field,
		       archive_app_filter, archive_value, unarchive_value, sort_field, accountability, color,
		       item_duplication_fields, sort, "group", collapse, preview_url, versioning, has_table
		FROM public.tsuzuri_collections ORDER BY collection`)
	if err != nil {
		return nil, nil, err
	}
	configured := map[string]bool{}
	for rows.Next() {
		m := &CollectionMeta{}
		var hasTable bool
		var tr, dup []byte
		if err := rows.Scan(&m.Collection, &m.Icon, &m.Note, &m.DisplayTemplate, &m.Hidden, &m.Singleton, &tr,
			&m.ArchiveField, &m.ArchiveAppFilter, &m.ArchiveValue, &m.UnarchiveValue, &m.SortField, &m.Accountability,
			&m.Color, &dup, &m.Sort, &m.Group, &m.Collapse, &m.PreviewURL, &m.Versioning, &hasTable); err != nil {
			rows.Close()
			return nil, nil, err
		}
		m.Translations, m.ItemDuplicationFields = decodeJSON(tr), decodeJSON(dup)
		c := Collection{Collection: m.Collection, Meta: m}
		if hasTable {
			c.Schema = &CollectionSchema{Name: m.Collection}
			configured[m.Collection] = true
			if _, ok := cat.tables[m.Collection]; !ok {
				drift = append(drift, Drift{Collection: m.Collection, Problem: "table is missing"})
			}
		}
		s.Collections = append(s.Collections, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	rows, err = db.Query(ctx, `
		SELECT collection, field, type, special, interface, options, display, display_options, readonly, hidden,
		       sort, width, translations, note, conditions, required, "group", validation, validation_message, searchable
		FROM public.tsuzuri_fields ORDER BY collection, field`)
	if err != nil {
		return nil, nil, err
	}
	withMeta := map[[2]string]bool{}
	for rows.Next() {
		m := &FieldMeta{}
		var typ string
		var opts, dopts, tr, cond, valid []byte
		if err := rows.Scan(&m.Collection, &m.Field, &typ, &m.Special, &m.Interface, &opts, &m.Display, &dopts,
			&m.Readonly, &m.Hidden, &m.Sort, &m.Width, &tr, &m.Note, &cond, &m.Required, &m.Group, &valid,
			&m.ValidationMessage, &m.Searchable); err != nil {
			rows.Close()
			return nil, nil, err
		}
		m.Options, m.DisplayOptions, m.Translations, m.Conditions, m.Validation =
			decodeJSON(opts), decodeJSON(dopts), decodeJSON(tr), decodeJSON(cond), decodeJSON(valid)
		f := Field{Collection: m.Collection, Field: m.Field, Type: typ, Meta: m}
		if typ != "alias" {
			col := cat.columns[[2]string{m.Collection, m.Field}]
			if col == nil {
				drift = append(drift, Drift{Collection: m.Collection, Field: m.Field, Problem: "column is missing"})
			} else {
				f.Schema = col.schema()
				if want := typeFromCatalog(col.DataType, m.Special); want != typ && !compatible(typ, want) {
					drift = append(drift, Drift{Collection: m.Collection, Field: m.Field,
						Problem: fmt.Sprintf("column type %s doesn't match field type %s", col.DataType, typ)})
				}
			}
		}
		withMeta[[2]string{m.Collection, m.Field}] = true
		s.Fields = append(s.Fields, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Columns of configured tables without field metadata are exported with
	// meta null, as the reference CMS does.
	for table := range configured {
		for _, col := range cat.tables[table] {
			if !withMeta[[2]string{table, col.Name}] {
				s.Fields = append(s.Fields, Field{Collection: table, Field: col.Name, Type: typeFromCatalog(col.DataType, nil), Schema: col.schema()})
			}
		}
	}

	rows, err = db.Query(ctx, `
		SELECT many_collection, many_field, one_collection, one_field, one_collection_field,
		       one_allowed_collections, junction_field, sort_field, one_deselect_action
		FROM public.tsuzuri_relations ORDER BY many_collection, many_field`)
	if err != nil {
		return nil, nil, err
	}
	withRelMeta := map[[2]string]bool{}
	for rows.Next() {
		m := &RelationMeta{}
		var allowed []byte
		if err := rows.Scan(&m.ManyCollection, &m.ManyField, &m.OneCollection, &m.OneField, &m.OneCollectionField,
			&allowed, &m.JunctionField, &m.SortField, &m.OneDeselectAction); err != nil {
			rows.Close()
			return nil, nil, err
		}
		m.OneAllowedCollections = decodeJSON(allowed)
		r := Relation{Collection: m.ManyCollection, Field: m.ManyField, RelatedCollection: m.OneCollection, Meta: m}
		if col := cat.columns[[2]string{m.ManyCollection, m.ManyField}]; col != nil && col.FKName != nil {
			r.Schema = relationSchema(col)
		}
		withRelMeta[[2]string{m.ManyCollection, m.ManyField}] = true
		s.Relations = append(s.Relations, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for table := range configured {
		for _, col := range cat.tables[table] {
			if col.FKName != nil && !withRelMeta[[2]string{table, col.Name}] {
				rc := *col.FKTable
				s.Relations = append(s.Relations, Relation{Collection: table, Field: col.Name, RelatedCollection: &rc, Schema: relationSchema(col)})
			}
		}
	}
	s.Sort()
	sort.Slice(drift, func(i, j int) bool {
		return drift[i].Collection+"."+drift[i].Field < drift[j].Collection+"."+drift[j].Field
	})
	return s, drift, nil
}

func relationSchema(c *column) *RelationSchema {
	return &RelationSchema{Table: c.Table, Column: c.Name, ForeignKeyTable: *c.FKTable, ForeignKeyColumn: *c.FKColumn,
		ConstraintName: *c.FKName, OnUpdate: c.FKUpdate, OnDelete: c.FKDelete}
}

// compatible reports field types that legitimately share a column type.
func compatible(fieldType, catalogType string) bool {
	switch fieldType {
	case "hash":
		return catalogType == "string"
	case "csv":
		return catalogType == "text"
	}
	return strings.HasPrefix(fieldType, "geometry") && catalogType == "geometry"
}

// Unconfigured lists public tables that aren't collections (MOD-4).
func Unconfigured(ctx context.Context, db DB) ([]string, error) {
	cat, err := loadCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	rows, err := db.Query(ctx, `SELECT collection FROM public.tsuzuri_collections`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		known[n] = true
	}
	var out []string
	for t := range cat.tables {
		if !known[t] && !reserved(t) {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out, nil
}

func decodeJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}
