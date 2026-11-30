package enrollment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

// Schema is a principal-specific metadata projection (built by policy); it is
// never an operator catalog snapshot.
type Schema struct {
	Collections []Collection `json:"collections"`
}

type Collection struct {
	Name       string  `json:"name"`
	Label      string  `json:"label"`
	PrimaryKey string  `json:"primaryKey,omitempty"` // only when mapped and readable
	Editorial  bool    `json:"editorial"`
	Publish    bool    `json:"publish"`
	Fields     []Field `json:"fields"`
}

type Field struct {
	Name             string `json:"name"`
	Label            string `json:"label"`
	Widget           string `json:"widget"`
	Type             string `json:"type"`
	Nullable         bool   `json:"nullable"` // the column admits SQL NULL; junctions never are
	Writable         bool   `json:"writable"`
	TargetCollection string `json:"targetCollection,omitempty"`
}

// Model is one enrollment resolved against, and drift-checked with, the live
// catalogs. Enrollment only says what *can* be exposed; policy decides who sees it.
type Model struct {
	Name           string
	Label          string
	Schema, Table  string       // physical source relation
	PrimaryKey     string       // physical primary-key column; it may be unmapped
	PrimaryKeyType string       // API type of the primary key: integer, bigint-string or uuid
	PrimaryKeySQL  string       // pg_catalog type name of the primary key (int2, int4, int8 or uuid)
	Editorial      bool         // mutations and public workflow eligibility are enabled
	Fields         []ModelField // configured fields, then junctions, in configured order
}

// ModelField.Writable is always false. TargetCollection names a relation
// target only when that target was resolved in the same Resolve call; a
// relation with an empty TargetCollection can never be exposed. A non-junction
// field is the physical column of the same name; a foreign key references its
// target's primary key.
type ModelField struct {
	Field
	Relation bool   // foreign-key column or junction; never a scalar fallback
	Junction bool   // no physical column on the collection table
	SQLType  string // pg_catalog type name of the column; empty for junctions
	// Junction only: the association table, its column referencing this
	// collection's primary key (SourceColumn) and the target's (TargetColumn).
	JunctionSchema, JunctionTable, SourceColumn, TargetColumn string
}

// Field returns the mapped field with this API name.
func (m *Model) Field(name string) (*ModelField, bool) {
	for i := range m.Fields {
		if m.Fields[i].Name == name {
			return &m.Fields[i], true
		}
	}
	return nil, false
}

type mappedField struct {
	ModelField
	target source // zero for scalars
}

type mapping struct {
	source
	name        string
	label       string
	editorial   bool
	primaryKey  string
	pkType      string
	pkSQL       string
	fields      []mappedField // every mapped field, in configured order
	fingerprint string
}

// Fingerprint the exact allowlist (head) and the relevant catalogs, including
// physical relation identity. Recreating a table under its old name is not
// consent to expose that new table. Reapplying the config acknowledges the
// new snapshot. head is the configuration document as it was stored.
func (cat *catalog) resolve(ctx context.Context, c *config, head any) (mapping, error) {
	m := mapping{source: c.source}
	t, err := cat.inspect(ctx, c.source)
	if err != nil {
		return m, err
	}
	if !t.Supported {
		return m, errors.New(t.Reason)
	}
	m.name, m.label, m.editorial, m.primaryKey = c.Name, c.Label, c.Editorial, t.PrimaryKey[0]
	pk := t.column(m.primaryKey)
	m.pkType, m.pkSQL = pk.Type, pk.DBType
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(head); err != nil {
		return m, err
	}
	if err := enc.Encode(t); err != nil {
		return m, err
	}
	for _, f := range c.Fields {
		col := t.column(f.Name)
		if col == nil {
			return m, fmt.Errorf("unknown field %q", f.Name)
		}
		if !col.Supported {
			return m, fmt.Errorf("field %q: %s", f.Name, col.Reason)
		}
		widget := col.Widget
		if f.Widget != "" && f.Widget != widget {
			if widget != "text" || col.Type != "string" || f.Widget != "textarea" {
				return m, fmt.Errorf("invalid widget %q for field %q", f.Widget, f.Name)
			}
			widget = f.Widget
		}
		mf := mappedField{ModelField: ModelField{Field: Field{Name: f.Name, Label: f.Label, Type: col.Type, Widget: widget, Nullable: !col.NotNull}, SQLType: col.DBType}}
		if widget == "relation" {
			fk, err := t.relation(col.Name)
			if err != nil {
				return m, err
			}
			mf.Relation, mf.target = true, fk.Target
		}
		m.fields = append(m.fields, mf)
	}
	for _, j := range c.Junctions {
		if t.column(j.Name) != nil {
			return m, fmt.Errorf("junction %q collides with a physical column", j.Name)
		}
		jt, err := cat.inspect(ctx, j.source)
		if err != nil {
			return m, err
		}
		// Deliberately support only a pure association. Extra payload, a
		// non-unique pair, inheritance or additional FKs need another model.
		if jt.Kind != "r" || jt.Inherited || len(jt.Columns) != 2 || len(jt.ForeignKeys) != 2 ||
			len(jt.PrimaryKey) != 2 || !slices.Contains(jt.PrimaryKey, j.SourceColumn) || !slices.Contains(jt.PrimaryKey, j.TargetColumn) {
			return m, fmt.Errorf("junction %q needs exactly two FK columns forming its primary key", j.Name)
		}
		from, err := jt.relation(j.SourceColumn)
		if err != nil || from == nil || from.TargetOID != t.OID {
			return m, fmt.Errorf("junction %q source must reference this collection's primary key", j.Name)
		}
		to, err := jt.relation(j.TargetColumn)
		if err != nil || to == nil || !jt.column(j.SourceColumn).Supported || !jt.column(j.TargetColumn).Supported {
			return m, fmt.Errorf("junction %q requires supported foreign keys to collection identities", j.Name)
		}
		if err := enc.Encode(jt); err != nil {
			return m, err
		}
		m.fields = append(m.fields, mappedField{
			ModelField: ModelField{Field: Field{Name: j.Name, Label: j.Label, Type: "relation-list", Widget: "multi-relation"}, Relation: true, Junction: true,
				JunctionSchema: j.Schema, JunctionTable: j.Table, SourceColumn: j.SourceColumn, TargetColumn: j.TargetColumn},
			target: to.Target,
		})
	}
	m.fingerprint = hex.EncodeToString(h.Sum(nil))
	return m, nil
}

// Resolve the named enrollments inside the caller's transaction, which must
// be one REPEATABLE READ snapshot. Drift or a missing name in any of them
// fails the whole call; there is no stale fallback or partial result. The
// result is sorted by name (byte order).
func Resolve(ctx context.Context, tx pgx.Tx, names []string) ([]Model, error) {
	want := slices.Clone(names)
	slices.Sort(want)
	want = slices.Compact(want)
	if len(want) > maxCollections {
		return nil, errors.New("collection limit exceeded")
	}
	for _, name := range want {
		if !apiName.MatchString(name) {
			return nil, fmt.Errorf("invalid collection name %q", name)
		}
	}
	models := make([]Model, 0, len(want))
	if len(want) == 0 {
		return models, nil
	}
	if _, err := tx.Exec(ctx, catalogPath); err != nil {
		return nil, err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Enrollments)).
		Select("name", "configuration", "fingerprint").
		Where(goqu.C("name").In(want)).Order(goqu.C("name").Asc()).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	type entry struct {
		c           config
		fingerprint string
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var e entry
		var name string
		var data []byte
		if err := row.Scan(&name, &data, &e.fingerprint); err != nil {
			return e, err
		}
		c, err := decodeConfig(data)
		if err != nil {
			return e, err
		}
		if c.Name != name {
			return e, errors.New("invalid stored enrollment")
		}
		e.c = c
		return e, nil
	})
	if err != nil {
		return nil, err
	}
	if len(entries) != len(want) {
		return nil, errors.New("collection is not enrolled")
	}
	cat := catalog{tx, make(map[source]*table)}
	mappings := make([]mapping, len(entries))
	targets := make(map[source]string, len(entries))
	for i := range entries {
		e := &entries[i]
		m, err := cat.resolve(ctx, &e.c, &e.c)
		if err != nil {
			return nil, fmt.Errorf("enrollment %q: %w", e.c.Name, err)
		}
		if m.fingerprint != e.fingerprint {
			return nil, fmt.Errorf("enrollment %q: catalog drift; inspect and reapply", e.c.Name)
		}
		mappings[i] = m
		targets[m.source] = m.name
	}
	for i := range mappings {
		models = append(models, mappings[i].model(targets))
	}
	return models, nil
}

func (m *mapping) model(targets map[source]string) Model {
	model := Model{Name: m.name, Label: m.label, Schema: m.Schema, Table: m.Table, PrimaryKey: m.primaryKey,
		PrimaryKeyType: m.pkType, PrimaryKeySQL: m.pkSQL, Editorial: m.editorial, Fields: make([]ModelField, len(m.fields))}
	for i, f := range m.fields {
		model.Fields[i] = f.ModelField
		if f.Relation {
			model.Fields[i].TargetCollection = targets[f.target]
		}
	}
	return model
}
