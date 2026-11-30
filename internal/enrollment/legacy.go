package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

// Migration 004 only: before policies, enrollments carried publicRead flags.
// These types reproduce that stored document byte for byte so the old
// fingerprints can be verified before being recomputed.
type legacyConfig struct {
	source
	Name       string           `json:"name"`
	Label      string           `json:"label"`
	PublicRead bool             `json:"publicRead"`
	Fields     []legacyField    `json:"fields"`
	Junctions  []legacyJunction `json:"junctions,omitempty"`
}

type legacyField struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Widget     string `json:"widget,omitempty"`
	PublicRead bool   `json:"publicRead"`
}

type legacyJunction struct {
	source
	Name         string `json:"name"`
	Label        string `json:"label"`
	SourceColumn string `json:"sourceColumn"`
	TargetColumn string `json:"targetColumn"`
	PublicRead   bool   `json:"publicRead"`
}

// PublicRead is a legacy anonymous grant: the collection and the fields
// (including junctions) that were flagged publicRead, in configured order.
type PublicRead struct {
	Collection string
	Fields     []string
}

func (l *legacyConfig) current() (config, []string) {
	c := config{source: l.source, Name: l.Name, Label: l.Label}
	var public []string
	for _, f := range l.Fields {
		c.Fields = append(c.Fields, fieldConfig{Name: f.Name, Label: f.Label, Widget: f.Widget})
		if f.PublicRead {
			public = append(public, f.Name)
		}
	}
	for _, j := range l.Junctions {
		c.Junctions = append(c.Junctions, junction{source: j.source, Name: j.Name, Label: j.Label, SourceColumn: j.SourceColumn, TargetColumn: j.TargetColumn})
		if j.PublicRead {
			public = append(public, j.Name)
		}
	}
	return c, public
}

func legacyOf(c *config, grant *PublicRead) legacyConfig {
	l := legacyConfig{source: c.source, Name: c.Name, Label: c.Label, PublicRead: grant != nil}
	public := func(name string) bool { return grant != nil && slices.Contains(grant.Fields, name) }
	for _, f := range c.Fields {
		l.Fields = append(l.Fields, legacyField{Name: f.Name, Label: f.Label, Widget: f.Widget, PublicRead: public(f.Name)})
	}
	for _, j := range c.Junctions {
		l.Junctions = append(l.Junctions, legacyJunction{source: j.source, Name: j.Name, Label: j.Label,
			SourceColumn: j.SourceColumn, TargetColumn: j.TargetColumn, PublicRead: public(j.Name)})
	}
	return l
}

type storedEnrollment struct {
	name        string
	data        []byte
	fingerprint string
}

func storedEnrollments(ctx context.Context, tx pgx.Tx) ([]storedEnrollment, error) {
	if _, err := tx.Exec(ctx, catalogPath); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, database.LockCMS(database.Enrollments, "SHARE ROW EXCLUSIVE")); err != nil {
		return nil, err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Enrollments)).
		Select("name", "configuration", "fingerprint").Order(goqu.C("name").Asc()).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (storedEnrollment, error) {
		var e storedEnrollment
		return e, row.Scan(&e.name, &e.data, &e.fingerprint)
	})
}

// rewrite stores a converted document. The fingerprint is recomputed only if
// the stored one still matches the live catalogs under the old document;
// otherwise the drift is preserved and the operator must inspect and reapply.
func rewrite(ctx context.Context, tx pgx.Tx, e storedEnrollment, c *config, before, after any) error {
	cat := catalog{tx, make(map[source]*table)}
	fingerprint := e.fingerprint
	if old, err := cat.resolve(ctx, c, before); err == nil && old.fingerprint == e.fingerprint {
		m, err := cat.resolve(ctx, c, after)
		if err != nil {
			return fmt.Errorf("enrollment %q: %w", e.name, err)
		}
		fingerprint = m.fingerprint
	}
	data, err := json.Marshal(after)
	if err != nil {
		return err
	}
	var revision int64
	audit, args, buildErr := database.Dialect.Insert(database.CMS(database.EnrollmentAudit)).Rows(goqu.Record{
		"name": e.name, "action": "migrate", "configuration": goqu.Cast(goqu.V(string(data)), "jsonb"),
		"fingerprint": fingerprint,
	}).Returning("revision").Prepared(true).ToSQL()
	if buildErr != nil {
		return buildErr
	}
	if err := tx.QueryRow(ctx, audit, args...).Scan(&revision); err != nil {
		return err
	}
	update, args, buildErr := database.Dialect.Update(database.CMS(database.Enrollments)).Set(goqu.Record{
		"revision": revision, "configuration": goqu.Cast(goqu.V(string(data)), "jsonb"), "fingerprint": fingerprint,
	}).Where(goqu.C("name").Eq(e.name)).Prepared(true).ToSQL()
	if buildErr != nil {
		return buildErr
	}
	_, err = tx.Exec(ctx, update, args...)
	return err
}

// StripPublicRead removes every legacy publicRead flag in the caller's
// transaction, audits each rewrite as 'migrate', keeps unchanged enrollments
// valid without reapply, and returns the anonymous grants the flags encoded.
func StripPublicRead(ctx context.Context, tx pgx.Tx) ([]PublicRead, error) {
	stored, err := storedEnrollments(ctx, tx)
	if err != nil {
		return nil, err
	}
	var grants []PublicRead
	for _, e := range stored {
		var l legacyConfig
		if err := json.Unmarshal(e.data, &l); err != nil {
			return nil, fmt.Errorf("enrollment %q: %w", e.name, err)
		}
		c, public := l.current()
		if err := c.validate(); err != nil || c.Name != e.name {
			return nil, fmt.Errorf("enrollment %q: invalid stored configuration", e.name)
		}
		if err := rewrite(ctx, tx, e, &c, &l, &c); err != nil {
			return nil, err
		}
		if l.PublicRead {
			grants = append(grants, PublicRead{Collection: e.name, Fields: public})
		}
	}
	return grants, nil
}

// RestorePublicRead is the inverse of StripPublicRead: collections in grants
// become publicRead with exactly the listed fields; all others are private.
func RestorePublicRead(ctx context.Context, tx pgx.Tx, grants []PublicRead) error {
	stored, err := storedEnrollments(ctx, tx)
	if err != nil {
		return err
	}
	for _, e := range stored {
		c, err := decodeConfig(e.data)
		if err != nil || c.Name != e.name {
			return fmt.Errorf("enrollment %q: invalid stored configuration", e.name)
		}
		var grant *PublicRead
		for i := range grants {
			if grants[i].Collection == e.name {
				grant = &grants[i]
			}
		}
		l := legacyOf(&c, grant)
		if err := rewrite(ctx, tx, e, &c, &c, &l); err != nil {
			return err
		}
	}
	for _, g := range grants {
		if !slices.ContainsFunc(stored, func(e storedEnrollment) bool { return e.name == g.Collection }) {
			return errors.New("legacy grant for an unknown enrollment")
		}
	}
	return nil
}
