// Package editorial owns immutable drafts and transactional publication of enrolled rows.
package editorial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/postgres"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
)

var (
	ErrForbidden   = errors.New("forbidden")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("revision conflict")
	ErrUnavailable = errors.New("editorial unavailable")
)

type ValidationError struct{ Fields map[string]string }

func (e ValidationError) Error() string { return "invalid draft" }

type Draft struct {
	ID                string                     `json:"id"`
	Collection        string                     `json:"collection"`
	BusinessID        *string                    `json:"businessId"`
	Revision          int64                      `json:"revision"`
	PublishedRevision *int64                     `json:"publishedRevision"`
	Values            map[string]json.RawMessage `json:"values"`
	PublishedValues   map[string]json.RawMessage `json:"publishedValues"`
	UpdatedAt         time.Time                  `json:"updatedAt"`
}

type Service struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func (s *Service) begin(ctx context.Context, p identity.Principal, write bool) (pgx.Tx, policy.Grants, error) {
	if p.Kind != identity.KindSession {
		return nil, policy.Grants{}, ErrForbidden
	}
	mode := pgx.ReadOnly
	if write {
		mode = pgx.ReadWrite
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: mode})
	if err != nil {
		return nil, policy.Grants{}, unavailable(err)
	}
	if _, err = tx.Exec(ctx, `SET LOCAL statement_timeout='5s'; SET LOCAL TimeZone='UTC'; SET LOCAL search_path TO pg_catalog, pg_temp`); err != nil {
		tx.Rollback(context.WithoutCancel(ctx))
		return nil, policy.Grants{}, unavailable(err)
	}
	g, err := policy.LoadTx(ctx, tx, p)
	if err != nil {
		tx.Rollback(context.WithoutCancel(ctx))
		return nil, policy.Grants{}, unavailable(err)
	}
	return tx, g, nil
}

func writable(g policy.Grants, collection string) (enrollment.Model, policy.Grant, error) {
	m, ok := g.Model(collection)
	if !ok {
		return m, policy.Grant{}, ErrNotFound
	}
	gr, _ := g.Collection(collection)
	if !m.Editorial || len(gr.Write) == 0 {
		return m, gr, ErrForbidden
	}
	return m, gr, nil
}

var (
	dialect            = database.Dialect
	editorialItems     = database.CMS(database.EditorialItems)
	editorialRevisions = database.CMS(database.EditorialRevisions)
	editorialAudit     = database.CMS(database.EditorialAudit)
	outbox             = database.CMS(database.Outbox)
)

type sqlExpression interface {
	ToSQL() (string, []any, error)
}

type contextualRow struct {
	pgx.Row
	sql string
}

func (r contextualRow) Scan(dest ...any) error {
	if err := r.Row.Scan(dest...); err != nil {
		return fmt.Errorf("query editorial statement %s: %w", r.sql, err)
	}
	return nil
}

func queryRow(ctx context.Context, tx pgx.Tx, query sqlExpression) (pgx.Row, error) {
	sql, args, err := query.ToSQL()
	if err != nil {
		return nil, err
	}
	return contextualRow{Row: tx.QueryRow(ctx, sql, args...), sql: sql}, nil
}

func execute(ctx context.Context, tx pgx.Tx, query sqlExpression) error {
	sql, args, err := query.ToSQL()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("execute editorial statement %s: %w", sql, err)
	}
	return nil
}

func source(m enrollment.Model) exp.IdentifierExpression {
	return goqu.S(m.Schema).Table(m.Table)
}

func column(alias, name string) exp.IdentifierExpression {
	return goqu.T(alias).Col(name)
}

func physical(m enrollment.Model, allowed map[string]bool) []*enrollment.ModelField {
	out := make([]*enrollment.ModelField, 0, len(m.Fields))
	for i := range m.Fields {
		f := &m.Fields[i]
		if !f.Junction && (allowed == nil || allowed[f.Name]) {
			out = append(out, f)
		}
	}
	return out
}

func jsonExpr(fields []*enrollment.ModelField, alias string) exp.Expression {
	parts := make([]any, 0, len(fields)*2)
	for _, f := range fields {
		var value exp.Expression = column(alias, f.Name)
		switch f.Type {
		case "bigint-string", "decimal-string", "date", "time", "datetime":
			value = goqu.Cast(value, "text")
		}
		parts = append(parts, goqu.Cast(goqu.V(f.Name), "text"), goqu.Func("to_jsonb", value))
	}
	if len(parts) == 0 {
		return goqu.Cast(goqu.V("{}"), "jsonb")
	}
	return goqu.Func("jsonb_build_object", parts...)
}
func jsonValue(raw []byte) exp.Expression {
	if raw == nil {
		return goqu.V(nil)
	}
	return goqu.Cast(goqu.V(string(raw)), "jsonb")
}
func nullableTraceparent(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func typed(value string, sqlType string) exp.Expression {
	return goqu.Cast(goqu.Cast(goqu.V(value), "text"), sqlType)
}

func policyValue(value any) (string, bool) {
	switch v := value.(type) {
	case bool:
		return strconv.FormatBool(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case string:
		return v, true
	default:
		return "", false
	}
}

func rowExpressions(m enrollment.Model, gr policy.Grant, alias string) []exp.Expression {
	conds := make([]exp.Expression, 0, len(gr.Rows))
	for _, p := range gr.Rows {
		f, ok := m.Field(p.Field)
		if !ok || f.Junction {
			conds = append(conds, goqu.L("FALSE"))
			continue
		}
		c := column(alias, f.Name)
		switch p.Op {
		case "is_null":
			conds = append(conds, c.IsNull())
		case "not_null":
			conds = append(conds, c.IsNotNull())
		case "eq", "ne":
			value, ok := policyValue(p.Value)
			if !ok {
				conds = append(conds, goqu.L("FALSE"))
			} else if p.Op == "eq" {
				conds = append(conds, c.Eq(typed(value, f.SQLType)))
			} else {
				conds = append(conds, c.Neq(typed(value, f.SQLType)))
			}
		default:
			conds = append(conds, goqu.L("FALSE"))
		}
	}
	return conds
}

func snapshotSQL(m enrollment.Model, fields []*enrollment.ModelField, id string, grant *policy.Grant, lock bool) (string, []any, error) {
	conds := []exp.Expression{column("t", m.PrimaryKey).Eq(typed(id, m.PrimaryKeySQL))}
	if grant != nil {
		conds = append(conds, rowExpressions(m, *grant, "t")...)
	}
	ds := dialect.From(source(m).As("t")).Select(jsonExpr(fields, "t")).Where(conds...).Prepared(true)
	if lock {
		ds = ds.ForUpdate(exp.Wait)
	}
	return ds.ToSQL()
}

func decodeValues(raw []byte) (map[string]json.RawMessage, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, errors.New("invalid stored values")
	}
	return values, nil
}

func scanDraft(row pgx.Row) (Draft, error) {
	var d Draft
	var values, published []byte
	err := row.Scan(&d.ID, &d.Collection, &d.BusinessID, &d.Revision, &d.PublishedRevision, &values, &published, &d.UpdatedAt)
	if err != nil {
		return d, err
	}
	d.Values, err = decodeValues(values)
	if err != nil {
		return d, err
	}
	if len(published) > 0 {
		d.PublishedValues, err = decodeValues(published)
	} else {
		d.PublishedValues = map[string]json.RawMessage{}
	}
	return d, err
}

func draftQuery() *goqu.SelectDataset {
	i, r, published := goqu.T("i"), goqu.T("r"), goqu.T("pr")
	return dialect.From(editorialItems.As("i")).
		Join(editorialRevisions.As("r"), goqu.On(r.Col("item_id").Eq(i.Col("id")), r.Col("revision").Eq(i.Col("current_revision")))).
		LeftJoin(editorialRevisions.As("pr"), goqu.On(published.Col("item_id").Eq(i.Col("id")), published.Col("revision").Eq(i.Col("published_revision")))).
		Select(goqu.Cast(i.Col("id"), "text"), i.Col("collection"), i.Col("business_id"), i.Col("current_revision"),
			i.Col("published_revision"), r.Col("values"), published.Col("values"), i.Col("updated_at"))
}

func readDraft(ctx context.Context, tx pgx.Tx, query *goqu.SelectDataset) (Draft, error) {
	row, err := queryRow(ctx, tx, query.Prepared(true))
	if err != nil {
		return Draft{}, err
	}
	return scanDraft(row)
}

func (s *Service) Create(ctx context.Context, p identity.Principal, collection string, sourceID *string) (Draft, error) {
	tx, g, err := s.begin(ctx, p, true)
	if err != nil {
		return Draft{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	m, gr, err := writable(g, collection)
	if err != nil {
		return Draft{}, err
	}
	if sourceID != nil {
		existing, findErr := readDraft(ctx, tx, draftQuery().
			Where(goqu.T("i").Col("collection").Eq(collection), goqu.T("i").Col("business_id").Eq(*sourceID)).
			ForUpdate(exp.Wait, goqu.T("i")))
		if findErr == nil {
			if err = tx.Commit(ctx); err != nil {
				return Draft{}, storeError(err, "sourceId")
			}
			return existing, nil
		}
		if !errors.Is(findErr, pgx.ErrNoRows) {
			return Draft{}, unavailable(findErr)
		}
	}
	values := []byte(`{}`)
	var live []byte
	var businessID *string
	if sourceID != nil {
		conds := append([]exp.Expression{column("t", m.PrimaryKey).Eq(typed(*sourceID, m.PrimaryKeySQL))}, rowExpressions(m, gr, "t")...)
		sql, args, buildErr := dialect.From(source(m).As("t")).
			Select(jsonExpr(physical(m, gr.Write), "t"), jsonExpr(physical(m, nil), "t")).
			Where(conds...).Prepared(true).ToSQL()
		if buildErr != nil {
			return Draft{}, unavailable(buildErr)
		}
		if err = tx.QueryRow(ctx, sql, args...).Scan(&values, &live); errors.Is(err, pgx.ErrNoRows) {
			return Draft{}, ErrNotFound
		} else if err != nil {
			return Draft{}, storeError(err, "sourceId")
		}
		businessID = sourceID
	}
	var id string
	row, buildErr := queryRow(ctx, tx, dialect.Insert(editorialItems).Rows(goqu.Record{
		"collection": collection, "business_id": businessID, "current_revision": 1,
		"live_values": jsonValue(live), "created_by": p.AccountID,
	}).Returning(goqu.Cast(goqu.C("id"), "text")).Prepared(true))
	if buildErr != nil {
		return Draft{}, unavailable(buildErr)
	}
	if err = row.Scan(&id); err != nil {
		return Draft{}, storeError(err, "sourceId")
	}
	if err = execute(ctx, tx, dialect.Insert(editorialRevisions).Rows(goqu.Record{
		"item_id": id, "revision": 1, "values": jsonValue(values), "author_id": p.AccountID,
	}).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Insert(editorialAudit).Rows(goqu.Record{
		"item_id": id, "revision": 1, "actor_id": p.AccountID, "action": "draft_created",
	}).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	d, err := readDraft(ctx, tx, draftQuery().Where(
		goqu.T("i").Col("id").Eq(id), goqu.T("i").Col("collection").Eq(collection)))
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return Draft{}, storeError(err, "sourceId")
	}
	return d, nil
}

func (s *Service) Get(ctx context.Context, p identity.Principal, collection, id string) (Draft, error) {
	tx, g, err := s.begin(ctx, p, false)
	if err != nil {
		return Draft{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, _, err = writable(g, collection); err != nil {
		return Draft{}, err
	}
	d, err := readDraft(ctx, tx, draftQuery().Where(
		goqu.T("i").Col("id").Eq(id), goqu.T("i").Col("collection").Eq(collection)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, unavailable(err)
	}
	return d, nil
}

func validatePatch(m enrollment.Model, gr policy.Grant, patch map[string]json.RawMessage) map[string]string {
	problems := map[string]string{}
	for name, raw := range patch {
		f, ok := m.Field(name)
		if !ok || !gr.Write[name] || f.Junction {
			problems["values."+name] = "is not writable"
			continue
		}
		trim := bytes.TrimSpace(raw)
		if bytes.Equal(trim, []byte("null")) {
			if !f.Nullable {
				problems["values."+name] = "cannot be null"
			}
			continue
		}
		var value any
		d := json.NewDecoder(bytes.NewReader(trim))
		d.UseNumber()
		if d.Decode(&value) != nil {
			problems["values."+name] = "is invalid"
			continue
		}
		valid := false
		switch f.Type {
		case "integer", "number":
			_, valid = value.(json.Number)
		case "boolean":
			_, valid = value.(bool)
		case "json":
			valid = true
		default:
			_, valid = value.(string)
		}
		if !valid {
			problems["values."+name] = "has the wrong type"
		}
	}
	return problems
}

func (s *Service) Save(ctx context.Context, p identity.Principal, collection, id string, expected int64, patch map[string]json.RawMessage) (Draft, error) {
	tx, g, err := s.begin(ctx, p, true)
	if err != nil {
		return Draft{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	m, gr, err := writable(g, collection)
	if err != nil {
		return Draft{}, err
	}
	if fields := validatePatch(m, gr, patch); len(fields) > 0 {
		return Draft{}, ValidationError{fields}
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return Draft{}, ValidationError{map[string]string{"values": "is invalid"}}
	}
	var current int64
	row, buildErr := queryRow(ctx, tx, dialect.From(editorialItems).Select(goqu.C("current_revision")).
		Where(goqu.C("id").Eq(id), goqu.C("collection").Eq(collection)).ForUpdate(exp.Wait).Prepared(true))
	if buildErr != nil {
		return Draft{}, unavailable(buildErr)
	}
	err = row.Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if expected != current {
		return s.conflict(ctx, tx, collection, id)
	}
	next := current + 1
	r := goqu.T("r")
	revision := dialect.From(editorialRevisions.As("r")).
		Select(goqu.V(id), goqu.V(next), goqu.L("? || ?", r.Col("values"), jsonValue(raw)), goqu.V(p.AccountID)).
		Where(r.Col("item_id").Eq(id), r.Col("revision").Eq(current))
	if err = execute(ctx, tx, dialect.Insert(editorialRevisions).
		Cols("item_id", "revision", "values", "author_id").FromQuery(revision).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Update(editorialItems).
		Set(goqu.Record{"current_revision": next, "updated_at": goqu.Func("clock_timestamp")}).
		Where(goqu.C("id").Eq(id)).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Insert(editorialAudit).Rows(goqu.Record{
		"item_id": id, "revision": next, "actor_id": p.AccountID, "action": "draft_saved",
	}).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	d, err := readDraft(ctx, tx, draftQuery().Where(goqu.T("i").Col("id").Eq(id)))
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return Draft{}, storeError(err, "expectedRevision")
	}
	return d, nil
}

func (s *Service) conflict(ctx context.Context, tx pgx.Tx, collection, id string) (Draft, error) {
	d, err := readDraft(ctx, tx, draftQuery().Where(
		goqu.T("i").Col("id").Eq(id), goqu.T("i").Col("collection").Eq(collection)))
	if err != nil {
		return Draft{}, ErrConflict
	}
	return d, fmt.Errorf("%w: current revision %d", ErrConflict, d.Revision)
}

func valueExpression(f *enrollment.ModelField, raw string) exp.Expression {
	if f.Type == "json" {
		return goqu.Cast(goqu.V(raw), "jsonb")
	}
	return goqu.L("CASE WHEN ?::jsonb='null'::jsonb THEN NULL ELSE (?::jsonb #>> '{}')::"+f.SQLType+" END", raw, raw)
}

func publicationFields(m enrollment.Model, gr policy.Grant, values map[string]json.RawMessage) ([]*enrollment.ModelField, []string, map[string]string) {
	var fields []*enrollment.ModelField
	var args []string
	problems := validatePatch(m, gr, values)
	for i := range m.Fields {
		f := &m.Fields[i]
		raw, ok := values[f.Name]
		if ok && !f.Junction && gr.Write[f.Name] {
			fields = append(fields, f)
			args = append(args, string(raw))
		}
	}
	return fields, args, problems
}

func (s *Service) Publish(ctx context.Context, p identity.Principal, collection, id string, expected int64, traceparent string) (Draft, error) {
	tx, g, err := s.begin(ctx, p, true)
	if err != nil {
		return Draft{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	m, gr, err := writable(g, collection)
	if err != nil {
		return Draft{}, err
	}
	if !gr.Publish {
		return Draft{}, ErrForbidden
	}
	var current int64
	var businessID *string
	var live, raw []byte
	i, r := goqu.T("i"), goqu.T("r")
	row, buildErr := queryRow(ctx, tx, dialect.From(editorialItems.As("i")).
		Join(editorialRevisions.As("r"), goqu.On(r.Col("item_id").Eq(i.Col("id")), r.Col("revision").Eq(i.Col("current_revision")))).
		Select(i.Col("current_revision"), i.Col("business_id"), i.Col("live_values"), r.Col("values")).
		Where(i.Col("id").Eq(id), i.Col("collection").Eq(collection)).ForUpdate(exp.Wait, i).Prepared(true))
	if buildErr != nil {
		return Draft{}, unavailable(buildErr)
	}
	err = row.Scan(&current, &businessID, &live, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if current != expected {
		return s.conflict(ctx, tx, collection, id)
	}
	values, err := decodeValues(raw)
	if err != nil {
		return Draft{}, unavailable(err)
	}
	fields, args, problems := publicationFields(m, gr, values)
	if len(problems) > 0 {
		return Draft{}, ValidationError{problems}
	}
	for _, f := range fields {
		if !f.Relation {
			continue
		}
		raw := values[f.Name]
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		var relation any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&relation) != nil {
			return Draft{}, ValidationError{map[string]string{"values." + f.Name: "is invalid"}}
		}
		target, ok := g.Model(f.TargetCollection)
		if !ok || !target.Editorial {
			return Draft{}, ValidationError{map[string]string{"values." + f.Name: "must reference a published item"}}
		}
		relationID := fmt.Sprint(relation)
		if text, ok := relation.(string); ok {
			relationID = text
		}
		var eligible bool
		exists := dialect.From(editorialItems).Select(goqu.L("1")).Where(
			goqu.C("collection").Eq(target.Name), goqu.C("business_id").Eq(relationID),
			goqu.C("published_revision").IsNotNull())
		row, buildErr := queryRow(ctx, tx, dialect.Select(goqu.L("EXISTS ?", exists)).Prepared(true))
		if buildErr != nil {
			return Draft{}, unavailable(buildErr)
		}
		if err = row.Scan(&eligible); err != nil {
			return Draft{}, unavailable(err)
		}
		if !eligible {
			return Draft{}, ValidationError{map[string]string{"values." + f.Name: "must reference a published item"}}
		}
	}
	if businessID == nil {
		record := goqu.Record{}
		for i, f := range fields {
			record[f.Name] = valueExpression(f, args[i])
		}
		sql, bound, buildErr := dialect.Insert(source(m)).Rows(record).
			Returning(goqu.Cast(goqu.C(m.PrimaryKey), "text")).Prepared(true).ToSQL()
		if buildErr != nil {
			return Draft{}, unavailable(buildErr)
		}
		var created string
		err = tx.QueryRow(ctx, sql, bound...).Scan(&created)
		if err != nil {
			return Draft{}, storeError(fmt.Errorf("query editorial statement %s: %w", sql, err), "values")
		}
		businessID = &created
	} else {
		currentLiveSQL, bound, buildErr := snapshotSQL(m, physical(m, nil), *businessID, &gr, true)
		if buildErr != nil {
			return Draft{}, unavailable(buildErr)
		}
		var actual []byte
		err = tx.QueryRow(ctx, currentLiveSQL, bound...).Scan(&actual)
		if err != nil {
			err = fmt.Errorf("query editorial statement %s: %w", currentLiveSQL, err)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return Draft{}, ErrConflict
		} else if err != nil {
			return Draft{}, unavailable(err)
		}
		if live == nil || !bytes.Equal(live, actual) {
			return Draft{}, ErrConflict
		}
		if len(fields) > 0 {
			record := goqu.Record{}
			for i, f := range fields {
				record[f.Name] = valueExpression(f, args[i])
			}
			sql, updateArgs, buildErr := dialect.Update(source(m)).Set(record).
				Where(goqu.C(m.PrimaryKey).Eq(typed(*businessID, m.PrimaryKeySQL))).Prepared(true).ToSQL()
			if buildErr != nil {
				return Draft{}, unavailable(buildErr)
			}
			if _, err = tx.Exec(ctx, sql, updateArgs...); err != nil {
				return Draft{}, storeError(fmt.Errorf("execute editorial statement %s: %w", sql, err), "values")
			}
		}
	}
	nextLiveSQL, bound, buildErr := snapshotSQL(m, physical(m, nil), *businessID, &gr, false)
	if buildErr != nil {
		return Draft{}, unavailable(buildErr)
	}
	var nextLive []byte
	err = tx.QueryRow(ctx, nextLiveSQL, bound...).Scan(&nextLive)
	if err != nil {
		err = fmt.Errorf("query editorial statement %s: %w", nextLiveSQL, err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrForbidden
	} else if err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Update(editorialItems).Set(goqu.Record{
		"business_id": *businessID, "published_revision": current, "live_values": jsonValue(nextLive),
		"updated_at": goqu.Func("clock_timestamp"),
	}).Where(goqu.C("id").Eq(id)).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Insert(editorialAudit).Rows(goqu.Record{
		"item_id": id, "revision": current, "actor_id": p.AccountID, "action": "published",
	}).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	if err = execute(ctx, tx, dialect.Insert(outbox).Rows(goqu.Record{
		"kind": "content_published", "item_id": id, "revision": current,
		"traceparent": nullableTraceparent(traceparent),
	}).Prepared(true)); err != nil {
		return Draft{}, unavailable(err)
	}
	d, err := readDraft(ctx, tx, draftQuery().Where(goqu.T("i").Col("id").Eq(id)))
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return Draft{}, storeError(err, "expectedRevision")
	}
	return d, nil
}

func (s *Service) Unpublish(ctx context.Context, p identity.Principal, collection, id string, expected int64, traceparent string) (Draft, error) {
	tx, g, err := s.begin(ctx, p, true)
	if err != nil {
		return Draft{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	_, gr, err := writable(g, collection)
	if err != nil {
		return Draft{}, err
	}
	if !gr.Publish {
		return Draft{}, ErrForbidden
	}
	var current int64
	var published *int64
	row, buildErr := queryRow(ctx, tx, dialect.From(editorialItems).
		Select("current_revision", "published_revision").
		Where(goqu.C("id").Eq(id), goqu.C("collection").Eq(collection)).
		ForUpdate(exp.Wait).Prepared(true))
	if buildErr != nil {
		return Draft{}, unavailable(buildErr)
	}
	err = row.Scan(&current, &published)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if current != expected {
		return s.conflict(ctx, tx, collection, id)
	}
	if published != nil {
		if err = execute(ctx, tx, dialect.Update(editorialItems).Set(goqu.Record{
			"published_revision": nil, "updated_at": goqu.Func("clock_timestamp"),
		}).Where(goqu.C("id").Eq(id)).Prepared(true)); err != nil {
			return Draft{}, unavailable(err)
		}
		if err = execute(ctx, tx, dialect.Insert(editorialAudit).Rows(goqu.Record{
			"item_id": id, "revision": current, "actor_id": p.AccountID, "action": "unpublished",
		}).Prepared(true)); err != nil {
			return Draft{}, unavailable(err)
		}
		if err = execute(ctx, tx, dialect.Insert(outbox).Rows(goqu.Record{
			"kind": "content_unpublished", "item_id": id, "revision": current,
			"traceparent": nullableTraceparent(traceparent),
		}).Prepared(true)); err != nil {
			return Draft{}, unavailable(err)
		}
	}
	d, err := readDraft(ctx, tx, draftQuery().Where(goqu.T("i").Col("id").Eq(id)))
	if err != nil {
		return Draft{}, unavailable(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return Draft{}, storeError(err, "expectedRevision")
	}
	return d, nil
}

func storeError(err error, field string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "22P02", "22003", "23502", "23503", "23514":
			return ValidationError{map[string]string{field: "is invalid for the enrolled schema"}}
		case "40001":
			return ErrConflict
		}
	}
	return unavailable(err)
}
