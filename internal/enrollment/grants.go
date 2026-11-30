package enrollment

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

// The runtime role accesses only explicitly enrolled business columns. Reads,
// draft publication writes and generated-key sequences are granted here in
// the operator transaction that changes enrollment; junctions remain read-only.
const defaultRuntimeRole = "tsuzuri_runtime"

func runtimeRole(ctx context.Context, tx pgx.Tx) (string, error) {
	role := os.Getenv("TSUZURI_RUNTIME_ROLE")
	if role == "" {
		role = defaultRuntimeRole
	}
	if !identifier(role) {
		return "", errors.New("invalid TSUZURI_RUNTIME_ROLE")
	}
	var exists bool
	roles := database.Dialect.From(database.Catalog(database.PGRoles)).Select(goqu.L("1")).
		Where(goqu.C("rolname").Eq(role))
	query, args, buildErr := database.Dialect.Select(goqu.L("EXISTS ?", roles)).Prepared(true).ToSQL()
	if buildErr != nil {
		return "", buildErr
	}
	if err := tx.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("runtime role %q does not exist; create it before changing enrollments", role)
	}
	return role, nil
}

// columns returns the physical columns the runtime needs on a collection
// table: its primary key and every mapped non-junction field.
func (m *mapping) columns() []string {
	cols := []string{m.primaryKey}
	for _, f := range m.fields {
		if !f.Junction && !slices.Contains(cols, f.Name) {
			cols = append(cols, f.Name)
		}
	}
	return cols
}

// tables lists the collection table and its junction tables.
func (c *config) tables() []source {
	t := []source{c.source}
	for _, j := range c.Junctions {
		t = append(t, j.source)
	}
	return t
}

type access struct {
	role  string
	plans []tableGrant
	usage map[string]bool // schema -> USAGE granted (false = revoked)
}

type tableGrant struct {
	source
	columns []string // empty: revoked
	mutable bool     // collection table; junction tables are read-only
}

// plan computes the exact privileges for the affected tables. mains holds
// the collection tables whose columns are known (just resolved); enrolled is
// every enrollment that exists after the change. A collection table of some
// other enrollment is never touched. Junction tables may be shared, so their
// columns are the union over every enrollment mapping them.
func plan(role string, affected []source, mains map[source][]string, enrolled []config) access {
	desired := make(map[source][]string, len(mains))
	mutable := make(map[source]bool, len(mains))
	for s, cols := range mains {
		desired[s] = slices.Clone(cols)
	}
	protected := make(map[source]bool)
	schemas := make(map[string]bool)
	for _, c := range enrolled {
		if c.Editorial {
			mutable[c.source] = true
		}
		if _, ok := mains[c.source]; !ok {
			protected[c.source] = true
		}
		schemas[c.Schema] = true
		for _, j := range c.Junctions {
			schemas[j.Schema] = true
			for _, col := range []string{j.SourceColumn, j.TargetColumn} {
				if !slices.Contains(desired[j.source], col) {
					desired[j.source] = append(desired[j.source], col)
				}
			}
		}
	}
	affected = slices.Clone(affected)
	slices.SortFunc(affected, func(a, b source) int {
		return cmp.Or(strings.Compare(a.Schema, b.Schema), strings.Compare(a.Table, b.Table))
	})
	affected = slices.Compact(affected)
	a := access{role: role, usage: make(map[string]bool)}
	for _, s := range affected {
		if protected[s] {
			continue
		}
		a.plans = append(a.plans, tableGrant{source: s, columns: desired[s], mutable: mutable[s]})
		a.usage[s.Schema] = schemas[s.Schema]
	}
	return a
}

// statements renders the plan. Every identifier is sanitized by pgx.
func (a *access) statements() []string {
	role := pgx.Identifier{a.role}.Sanitize()
	var out []string
	for _, p := range a.plans {
		table := pgx.Identifier{p.Schema, p.Table}.Sanitize()
		// Table-level revocation also clears every column-level privilege.
		out = append(out, "REVOKE SELECT, INSERT, UPDATE ON TABLE "+table+" FROM "+role)
		if len(p.columns) > 0 {
			cols := make([]string, len(p.columns))
			for i, c := range p.columns {
				cols[i] = pgx.Identifier{c}.Sanitize()
			}
			list := strings.Join(cols, ", ")
			out = append(out, "GRANT SELECT ("+list+") ON TABLE "+table+" TO "+role)
			if p.mutable {
				out = append(out, "GRANT INSERT ("+list+"), UPDATE ("+list+") ON TABLE "+table+" TO "+role)
			}
		}
	}
	schemas := make([]string, 0, len(a.usage))
	for s := range a.usage {
		schemas = append(schemas, s)
	}
	slices.Sort(schemas)
	for _, s := range schemas {
		if a.usage[s] {
			out = append(out, "GRANT USAGE ON SCHEMA "+pgx.Identifier{s}.Sanitize()+" TO "+role)
		} else {
			out = append(out, "REVOKE USAGE ON SCHEMA "+pgx.Identifier{s}.Sanitize()+" FROM "+role)
		}
	}
	return out
}

// execute applies the plan, skipping relations and schemas that no longer
// exist (a revoked source may have been dropped).
func (a *access) execute(ctx context.Context, tx pgx.Tx) error {
	var live []tableGrant
	for _, p := range a.plans {
		var exists bool
		c, n := goqu.T("c"), goqu.T("n")
		relation := database.Dialect.From(database.Catalog(database.PGClass).As("c")).
			Join(database.Catalog(database.PGNamespace).As("n"), goqu.On(n.Col("oid").Eq(c.Col("relnamespace")))).
			Select(goqu.L("1")).Where(n.Col("nspname").Eq(p.Schema), c.Col("relname").Eq(p.Table))
		query, args, buildErr := database.Dialect.Select(goqu.L("EXISTS ?", relation)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
			return err
		}
		if exists {
			live = append(live, p)
		} else if len(p.columns) > 0 {
			return fmt.Errorf("relation %q.%q does not exist", p.Schema, p.Table)
		}
	}
	a.plans = live
	for s := range a.usage {
		var exists bool
		schema := database.Dialect.From(database.Catalog(database.PGNamespace)).Select(goqu.L("1")).
			Where(goqu.C("nspname").Eq(s))
		query, args, buildErr := database.Dialect.Select(goqu.L("EXISTS ?", schema)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			delete(a.usage, s)
		}
	}
	for _, stmt := range a.statements() {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	for _, p := range a.plans {
		if !p.mutable {
			continue
		}
		t, tn, d, sequence, sn := goqu.T("t"), goqu.T("tn"), goqu.T("d"), goqu.T("s"), goqu.T("sn")
		query, args, buildErr := database.Dialect.From(database.Catalog(database.PGClass).As("t")).
			Join(database.Catalog(database.PGNamespace).As("tn"), goqu.On(tn.Col("oid").Eq(t.Col("relnamespace")))).
			Join(database.Catalog(database.PGDepend).As("d"), goqu.On(
				d.Col("refobjid").Eq(t.Col("oid")), d.Col("deptype").In([]string{"a", "i"}))).
			Join(database.Catalog(database.PGClass).As("s"), goqu.On(
				sequence.Col("oid").Eq(d.Col("objid")), sequence.Col("relkind").Eq("S"))).
			Join(database.Catalog(database.PGNamespace).As("sn"), goqu.On(sn.Col("oid").Eq(sequence.Col("relnamespace")))).
			Select(sn.Col("nspname"), sequence.Col("relname")).
			Where(tn.Col("nspname").Eq(p.Schema), t.Col("relname").Eq(p.Table)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		var sequences [][2]string
		for rows.Next() {
			var sequence [2]string
			if err := rows.Scan(&sequence[0], &sequence[1]); err != nil {
				rows.Close()
				return err
			}
			sequences = append(sequences, sequence)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		action := "REVOKE USAGE ON SEQUENCE "
		suffix := " FROM "
		if len(p.columns) > 0 {
			action = "GRANT USAGE ON SEQUENCE "
			suffix = " TO "
		}
		for _, sequence := range sequences {
			if _, err := tx.Exec(ctx, action+pgx.Identifier{sequence[0], sequence[1]}.Sanitize()+suffix+pgx.Identifier{a.role}.Sanitize()); err != nil {
				return err
			}
		}
	}
	return nil
}

func storedConfigs(ctx context.Context, tx pgx.Tx, except string) ([]config, error) {
	query, args, buildErr := database.Dialect.From(database.CMS(database.Enrollments)).
		Select("name", "configuration").Where(goqu.C("name").Neq(except)).
		Order(goqu.C("name").Asc()).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (config, error) {
		var name string
		var data []byte
		if err := row.Scan(&name, &data); err != nil {
			return config{}, err
		}
		c, err := decodeConfig(data)
		if err == nil && c.Name != name {
			err = errors.New("invalid stored enrollment")
		}
		if err != nil {
			return config{}, fmt.Errorf("enrollment %q: %w", name, err)
		}
		return c, nil
	})
}

// regrant aligns runtime privileges after an enrollment named name changed
// from old (nil if new) to current (nil if removed, with its mapping m).
func regrant(ctx context.Context, tx pgx.Tx, role string, old, current *config, m *mapping, name string) error {
	others, err := storedConfigs(ctx, tx, name)
	if err != nil {
		return err
	}
	var affected []source
	mains := make(map[source][]string)
	if old != nil {
		affected = append(affected, old.tables()...)
	}
	if current != nil {
		affected = append(affected, current.tables()...)
		mains[current.source] = m.columns()
		others = append(others, *current)
	}
	a := plan(role, affected, mains, others)
	if old != nil && old.Editorial {
		for i := range a.plans {
			if a.plans[i].source == old.source {
				a.plans[i].mutable = true
			}
		}
	}
	return a.execute(ctx, tx)
}

type syncSummary struct {
	Role        string   `json:"role"`
	Collections []string `json:"collections"`
	Tables      []string `json:"tables"`
}

// syncGrants re-issues the runtime grants of every enrollment. It is
// idempotent; a collection that no longer resolves fails the whole call.
func syncGrants(ctx context.Context, tx pgx.Tx) (syncSummary, error) {
	role, err := runtimeRole(ctx, tx)
	if err != nil {
		return syncSummary{}, err
	}
	all, err := storedConfigs(ctx, tx, "")
	if err != nil {
		return syncSummary{}, err
	}
	cat := catalog{tx, make(map[source]*table)}
	summary := syncSummary{Role: role, Collections: []string{}, Tables: []string{}}
	var affected []source
	mains := make(map[source][]string, len(all))
	for i := range all {
		c := &all[i]
		m, err := cat.resolve(ctx, c, c)
		if err != nil {
			return syncSummary{}, fmt.Errorf("enrollment %q: %w; inspect and reapply", c.Name, err)
		}
		mains[c.source] = m.columns()
		affected = append(affected, c.tables()...)
		summary.Collections = append(summary.Collections, c.Name)
	}
	a := plan(role, affected, mains, all)
	if err := a.execute(ctx, tx); err != nil {
		return syncSummary{}, err
	}
	for _, p := range a.plans {
		summary.Tables = append(summary.Tables, pgx.Identifier{p.Schema, p.Table}.Sanitize())
	}
	return summary, nil
}
