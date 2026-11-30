package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Options control Apply.
type Options struct {
	// Force allows destructive steps (dropping tables or columns, changing
	// column types). Without it Apply refuses them (MOD-12).
	Force bool
	// DryRun plans and validates but rolls back.
	DryRun bool
	// Origin is recorded in tsuzuri_migrations: cli, api or import.
	Origin string
	// Lenient checks the applied result on metadata and the sets of
	// collections, fields and relations, but takes column details (data
	// type, lengths, defaults, constraint names) from the database. Used by
	// the schema edit endpoints, whose requests don't spell them out.
	Lenient bool
	// Adopt leaves the tables exactly as they are: configuring existing
	// tables never runs DDL, so foreign keys don't get Tsuzuri's indexes.
	Adopt bool
}

// ErrDestructive is returned when a plan drops data and Force isn't set.
var ErrDestructive = errors.New("plan contains destructive steps; review them and re-run with force")

// DestructiveError lists the refused steps.
type DestructiveError struct{ Steps []Step }

func (e *DestructiveError) Error() string {
	parts := make([]string, len(e.Steps))
	for i, s := range e.Steps {
		parts[i] = s.Kind + " " + strings.TrimSuffix(s.Collection+"."+s.Field, ".")
	}
	return ErrDestructive.Error() + ": " + strings.Join(parts, ", ")
}

func (e *DestructiveError) Unwrap() error { return ErrDestructive }

// Diff plans the changes from the database's current schema to want.
func Diff(ctx context.Context, db DB, want *Snapshot) (Plan, []Drift, error) {
	if err := want.Validate(); err != nil {
		return Plan{}, nil, err
	}
	cur, drift, err := Read(ctx, db)
	if err != nil {
		return Plan{}, nil, err
	}
	cat, err := loadCatalog(ctx, db)
	if err != nil {
		return Plan{}, nil, err
	}
	p, err := diff(cur, cat, want)
	return p, drift, err
}

// Apply makes the database match want inside tx: DDL first, then a full
// rewrite of tsuzuri_* metadata, then a re-read that must equal want.
// The caller commits.
func Apply(ctx context.Context, tx pgx.Tx, want *Snapshot, opts Options) (Plan, error) {
	if opts.Origin == "" {
		opts.Origin = "cli"
	}
	// One schema change at a time; readers are not blocked.
	if _, err := tx.Exec(ctx, "LOCK TABLE public.tsuzuri_collections IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return Plan{}, err
	}
	want.Sort()
	before, _, err := Read(ctx, tx)
	if err != nil {
		return Plan{}, err
	}
	plan, _, err := Diff(ctx, tx, want)
	if err != nil {
		return Plan{}, err
	}
	if opts.Adopt {
		kept := plan.Steps[:0]
		for _, s := range plan.Steps {
			if s.Kind != "index_relation" {
				kept = append(kept, s)
			}
		}
		plan.Steps = kept
	}
	if d := plan.Destructive(); len(d) > 0 && !opts.Force {
		return plan, &DestructiveError{Steps: d}
	}
	for _, step := range plan.Steps {
		for _, stmt := range step.SQL {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return plan, fmt.Errorf("%s %s.%s: %w", step.Kind, step.Collection, step.Field, err)
			}
		}
	}
	if err := writeMeta(ctx, tx, want); err != nil {
		return plan, fmt.Errorf("write metadata: %w", err)
	}
	after, drift, err := Read(ctx, tx)
	if err != nil {
		return plan, err
	}
	if len(drift) > 0 {
		return plan, fmt.Errorf("schema drift after apply: %+v", drift)
	}
	check := Compare
	if opts.Lenient {
		check = compareLenient
	}
	if mismatch := check(want, after); mismatch != "" {
		return plan, fmt.Errorf("applied schema doesn't match the snapshot: %s", mismatch)
	}
	if len(plan.Steps) == 0 {
		return plan, nil // nothing changed; no audit row
	}
	steps, _ := json.Marshal(plan.Steps)
	if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_migrations (origin, steps, before_hash, after_hash) VALUES ($1, $2, $3, $4)`,
		opts.Origin, steps, before.Hash(), after.Hash()); err != nil {
		return plan, err
	}
	return plan, nil
}

func writeMeta(ctx context.Context, tx pgx.Tx, s *Snapshot) error {
	for _, stmt := range []string{
		"DELETE FROM public.tsuzuri_relations",
		"DELETE FROM public.tsuzuri_fields",
		`UPDATE public.tsuzuri_collections SET "group" = NULL`,
		"DELETE FROM public.tsuzuri_collections",
	} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	for _, c := range s.Collections {
		m := c.Meta
		if m == nil {
			m = &CollectionMeta{Collection: c.Collection, ArchiveAppFilter: true, Collapse: "open"}
		}
		collapse := m.Collapse
		if collapse == "" {
			collapse = "open"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_collections
			(collection, icon, note, display_template, hidden, singleton, translations, archive_field, archive_app_filter,
			 archive_value, unarchive_value, sort_field, accountability, color, item_duplication_fields, sort, collapse,
			 preview_url, versioning, has_table)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
			c.Collection, m.Icon, m.Note, m.DisplayTemplate, m.Hidden, m.Singleton, jsonArg(m.Translations), m.ArchiveField,
			m.ArchiveAppFilter, m.ArchiveValue, m.UnarchiveValue, m.SortField, m.Accountability, m.Color,
			jsonArg(m.ItemDuplicationFields), m.Sort, collapse, m.PreviewURL, m.Versioning, c.Schema != nil); err != nil {
			return fmt.Errorf("collection %s: %w", c.Collection, err)
		}
	}
	for _, c := range s.Collections {
		if c.Meta != nil && c.Meta.Group != nil {
			if _, err := tx.Exec(ctx, `UPDATE public.tsuzuri_collections SET "group" = $2 WHERE collection = $1`, c.Collection, *c.Meta.Group); err != nil {
				return fmt.Errorf("collection %s group: %w", c.Collection, err)
			}
		}
	}
	for _, f := range s.Fields {
		m := f.Meta
		if m == nil {
			continue // a raw column without field metadata
		}
		width := "full"
		if m.Width != nil {
			width = *m.Width
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_fields
			(collection, field, type, special, interface, options, display, display_options, readonly, hidden, sort, width,
			 translations, note, conditions, required, "group", validation, validation_message, searchable)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
			f.Collection, f.Field, f.Type, m.Special, m.Interface, jsonArg(m.Options), m.Display, jsonArg(m.DisplayOptions),
			m.Readonly, m.Hidden, m.Sort, width, jsonArg(m.Translations), m.Note, jsonArg(m.Conditions), m.Required, m.Group,
			jsonArg(m.Validation), m.ValidationMessage, m.Searchable); err != nil {
			return fmt.Errorf("field %s.%s: %w", f.Collection, f.Field, err)
		}
	}
	for _, r := range s.Relations {
		m := r.Meta
		if m == nil {
			continue // a bare foreign key; the catalog is enough
		}
		action := m.OneDeselectAction
		if action == "" {
			action = "nullify"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_relations
			(many_collection, many_field, one_collection, one_field, one_collection_field, one_allowed_collections,
			 junction_field, sort_field, one_deselect_action)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			m.ManyCollection, m.ManyField, m.OneCollection, m.OneField, m.OneCollectionField, jsonArg(m.OneAllowedCollections),
			m.JunctionField, m.SortField, action); err != nil {
			return fmt.Errorf("relation %s.%s: %w", r.Collection, r.Field, err)
		}
	}
	return nil
}

func jsonArg(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}

// Compare reports the first difference between two snapshots, ignoring
// producer versions and constraint names chosen by the database. It returns
// "" when they're equivalent.
func Compare(want, got *Snapshot) string {
	a, b := canonical(want), canonical(got)
	if sameJSON(a, b) {
		return ""
	}
	wc, wf, wr := index(a)
	gc, gf, gr := index(b)
	for k, v := range wc {
		if !sameJSON(v, gc[k]) {
			return fmt.Sprintf("collection %s: want %s, got %s", k, short(v), short(gc[k]))
		}
	}
	for k := range gc {
		if wc[k] == nil {
			return "unexpected collection " + k
		}
	}
	for k, v := range wf {
		if !sameJSON(v, gf[k]) {
			return fmt.Sprintf("field %s.%s: want %s, got %s", k[0], k[1], short(v), short(gf[k]))
		}
	}
	for k := range gf {
		if wf[k] == nil {
			return fmt.Sprintf("unexpected field %s.%s", k[0], k[1])
		}
	}
	for k, v := range wr {
		if !sameJSON(v, gr[k]) {
			return fmt.Sprintf("relation %s.%s: want %s, got %s", k[0], k[1], short(v), short(gr[k]))
		}
	}
	for k := range gr {
		if wr[k] == nil {
			return fmt.Sprintf("unexpected relation %s.%s", k[0], k[1])
		}
	}
	return "documents differ"
}

// compareLenient compares metadata and key sets, ignoring column details.
func compareLenient(want, got *Snapshot) string {
	strip := func(s *Snapshot) *Snapshot {
		c := canonical(s)
		for i := range c.Fields {
			if c.Fields[i].Schema != nil {
				c.Fields[i].Schema = &FieldSchema{Name: c.Fields[i].Field, IsPrimaryKey: c.Fields[i].Schema.IsPrimaryKey}
			}
		}
		for i := range c.Relations {
			if sc := c.Relations[i].Schema; sc != nil {
				c.Relations[i].Schema = &RelationSchema{Table: sc.Table, Column: sc.Column, ForeignKeyTable: sc.ForeignKeyTable, OnDelete: sc.OnDelete}
			}
		}
		return c
	}
	return Compare(strip(want), strip(got))
}

func canonical(s *Snapshot) *Snapshot {
	raw, _ := json.Marshal(s)
	var c Snapshot
	_ = json.Unmarshal(raw, &c)
	c.Reference, c.Tsuzuri = "", ""
	for i := range c.Fields {
		if c.Fields[i].Meta != nil && len(c.Fields[i].Meta.Special) == 0 {
			c.Fields[i].Meta.Special = nil
		}
	}
	for i := range c.Relations {
		if sc := c.Relations[i].Schema; sc != nil {
			sc.ConstraintName = ""
		}
	}
	c.Sort()
	return &c
}

func short(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 400 {
		return string(b[:400]) + "…"
	}
	return string(b)
}
