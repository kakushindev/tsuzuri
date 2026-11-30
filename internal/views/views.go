// Package views stores per-account saved list queries. A view never grants
// anything: it is checked against the owner's current grants when saved and
// again on every read, where a no-longer-permitted view is reported invalid
// rather than silently rewritten.
package views

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/content"
	"tsuzuri/internal/database"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
)

var (
	ErrNotFound    = errors.New("view not found")
	ErrForbidden   = errors.New("views require a session")
	ErrConflict    = errors.New("view conflicts with the current state")
	ErrUnavailable = errors.New("views unavailable")
)

// ValidationError maps request members (e.g. "name", "query.sort") to safe messages.
type ValidationError struct{ Fields map[string]string }

func (e ValidationError) Error() string { return "invalid view" }

const (
	maxViews   = 50 // per account and collection
	maxName    = 80
	maxFields  = 256
	maxSort    = 4
	maxFilters = 16
	maxValues  = 100
	maxSearch  = 200
)

// Filter is one saved filter condition; Values are raw query strings typed by
// the content engine. is_null and not_null take no values.
type Filter struct {
	Field  string   `json:"field"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

// Query is the saved part of a list request. Empty members mean defaults.
type Query struct {
	Fields  []string `json:"fields,omitempty"`
	Sort    []string `json:"sort,omitempty"`
	Filters []Filter `json:"filters,omitempty"`
	Search  string   `json:"search,omitempty"`
}

// Request is the content list request a view stands for.
func (q Query) Request(collection string) content.ListRequest {
	r := content.ListRequest{Collection: collection, Fields: q.Fields, Sort: q.Sort, Search: q.Search}
	for _, f := range q.Filters {
		r.Filters = append(r.Filters, content.Filter{Field: f.Field, Op: f.Op, Values: f.Values})
	}
	return r
}

// normalized gives every filter a non-null values array without aliasing q.
func (q Query) normalized() Query {
	filters := make([]Filter, len(q.Filters))
	for i, f := range q.Filters {
		if f.Values == nil {
			f.Values = []string{}
		}
		filters[i] = f
	}
	if len(filters) == 0 {
		filters = nil
	}
	q.Filters = filters
	return q
}

type View struct {
	ID         string    `json:"id"`
	Collection string    `json:"collection"`
	Name       string    `json:"name"`
	Query      Query     `json:"query"`
	Valid      bool      `json:"valid"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Checker loads one policy snapshot for p and returns a check of list
// queries against it, reporting content's ErrNotFound/ErrForbidden/ValidationError.
type Checker func(ctx context.Context, p identity.Principal) (func(content.ListRequest) error, error)

type Service struct {
	pool  *pgxpool.Pool
	check Checker
}

func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool, check: func(ctx context.Context, p identity.Principal) (func(content.ListRequest) error, error) {
		g, err := policy.Load(ctx, pool, p)
		if err != nil {
			return nil, errors.Join(content.ErrSchemaUnavailable, err)
		}
		return func(r content.ListRequest) error { return content.CheckQuery(g, r) }, nil
	}}
}

var (
	collectionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	uuidPattern    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	operators      = map[string]bool{"eq": true, "ne": true, "lt": true, "lte": true, "gt": true, "gte": true, "in": true, "contains": true, "is_null": true, "not_null": true}
)

// ValidCollection reports whether name can be a collection API name.
func ValidCollection(name string) bool { return collectionName.MatchString(name) }

var viewColumns = []any{goqu.Cast(goqu.C("id"), "text"), goqu.C("collection"), goqu.C("name"),
	goqu.C("query"), goqu.C("created_at"), goqu.C("updated_at")}

func scanView(row pgx.Row) (View, error) {
	var v View
	var raw []byte
	if err := row.Scan(&v.ID, &v.Collection, &v.Name, &raw, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return View{}, err
	}
	if err := json.Unmarshal(raw, &v.Query); err != nil {
		return View{}, fmt.Errorf("stored view query: %w", err)
	}
	v.Query = v.Query.normalized()
	return v, nil
}

// List pages through the caller's own views of one collection, oldest first,
// each revalidated against one snapshot of the caller's current grants.
func (s *Service) List(ctx context.Context, p identity.Principal, collection string, limit int, cursor string) ([]View, string, error) {
	if p.Kind != identity.KindSession {
		return nil, "", ErrForbidden
	}
	fields := map[string]string{}
	if !ValidCollection(collection) {
		fields["collection"] = "Give a collection name."
	}
	if limit < 1 || limit > 100 {
		fields["limit"] = "Use an integer from 1 to 100."
	}
	after, afterID, ok := decodeCursor(cursor)
	if !ok {
		fields["cursor"] = "Invalid cursor."
	}
	if len(fields) != 0 {
		return nil, "", ValidationError{fields}
	}
	check, err := s.check(ctx, p)
	if err != nil {
		return nil, "", errors.Join(ErrUnavailable, err)
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.SavedViews)).
		Select(viewColumns...).Where(goqu.C("account_id").Eq(p.AccountID), goqu.C("collection").Eq(collection),
		goqu.Or(goqu.L("?::timestamptz IS NULL", after),
			goqu.L("(?, ?) > (?::timestamptz, ?::uuid)", goqu.C("created_at"), goqu.C("id"), after, afterID))).
		Order(goqu.C("created_at").Asc(), goqu.C("id").Asc()).Limit(uint(limit + 1)).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, "", errors.Join(ErrUnavailable, buildErr)
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", errors.Join(ErrUnavailable, err)
	}
	views, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (View, error) { return scanView(row) })
	if err != nil {
		return nil, "", errors.Join(ErrUnavailable, err)
	}
	var next string
	if len(views) > limit {
		views = views[:limit]
		next = encodeCursor(views[limit-1].CreatedAt, views[limit-1].ID)
	}
	for i := range views {
		views[i].Valid = check(views[i].Query.Request(views[i].Collection)) == nil
	}
	return views, next, nil
}

// Create saves a view that the caller's current grants permit.
func (s *Service) Create(ctx context.Context, p identity.Principal, collection, name string, q Query) (View, error) {
	if p.Kind != identity.KindSession {
		return View{}, ErrForbidden
	}
	fields := checkShape(name, q)
	if !ValidCollection(collection) {
		fields["collection"] = "Give a collection name."
	}
	if len(fields) != 0 {
		return View{}, ValidationError{fields}
	}
	if err := s.permitted(ctx, p, q.Request(collection)); err != nil {
		return View{}, err
	}
	data, err := json.Marshal(q.normalized())
	if err != nil {
		return View{}, err
	}
	var v View
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// The account row lock serializes creation per account for the view limit.
		var active bool
		account, args, buildErr := database.Dialect.From(database.CMS(database.Accounts)).Select(goqu.L("TRUE")).
			Where(goqu.C("id").Eq(p.AccountID), goqu.C("disabled").IsFalse()).
			ForUpdate(exp.Wait).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, account, args...).Scan(&active); err != nil {
			return err
		}
		var n int
		count, args, buildErr := database.Dialect.From(database.CMS(database.SavedViews)).Select(goqu.COUNT("*")).
			Where(goqu.C("account_id").Eq(p.AccountID), goqu.C("collection").Eq(collection)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, count, args...).Scan(&n); err != nil {
			return err
		}
		if n >= maxViews {
			return ErrConflict
		}
		insert, args, buildErr := database.Dialect.Insert(database.CMS(database.SavedViews)).Rows(goqu.Record{
			"account_id": p.AccountID, "collection": collection, "name": name,
			"query": goqu.Cast(goqu.V(string(data)), "jsonb"),
		}).Returning(viewColumns...).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		v, err = scanView(tx.QueryRow(ctx, insert, args...))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrForbidden // the account was disabled meanwhile
	}
	if err != nil {
		return View{}, storeError(err)
	}
	v.Valid = true
	return v, nil
}

// Update renames and/or replaces the query of the caller's own view; the
// collection is immutable. Other accounts' views are not found.
func (s *Service) Update(ctx context.Context, p identity.Principal, id, name string, q Query) (View, error) {
	if p.Kind != identity.KindSession {
		return View{}, ErrForbidden
	}
	if !uuidPattern.MatchString(id) {
		return View{}, ErrNotFound
	}
	if fields := checkShape(name, q); len(fields) != 0 {
		return View{}, ValidationError{fields}
	}
	var collection string
	query, args, buildErr := database.Dialect.From(database.CMS(database.SavedViews)).
		Select("collection").Where(goqu.C("id").Eq(id), goqu.C("account_id").Eq(p.AccountID)).
		Prepared(true).ToSQL()
	if buildErr != nil {
		return View{}, errors.Join(ErrUnavailable, buildErr)
	}
	err := s.pool.QueryRow(ctx, query, args...).Scan(&collection)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, errors.Join(ErrUnavailable, err)
	}
	if err := s.permitted(ctx, p, q.Request(collection)); err != nil {
		return View{}, err
	}
	data, err := json.Marshal(q.normalized())
	if err != nil {
		return View{}, err
	}
	update, args, buildErr := database.Dialect.Update(database.CMS(database.SavedViews)).
		Set(goqu.Record{"name": name, "query": goqu.Cast(goqu.V(string(data)), "jsonb"),
			"updated_at": goqu.Func("clock_timestamp")}).
		Where(goqu.C("id").Eq(id), goqu.C("account_id").Eq(p.AccountID), goqu.C("collection").Eq(collection)).
		Returning(viewColumns...).Prepared(true).ToSQL()
	if buildErr != nil {
		return View{}, storeError(buildErr)
	}
	v, err := scanView(s.pool.QueryRow(ctx, update, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, storeError(err)
	}
	v.Valid = true
	return v, nil
}

// Delete removes the caller's own view; other accounts' views are not found.
func (s *Service) Delete(ctx context.Context, p identity.Principal, id string) error {
	if p.Kind != identity.KindSession {
		return ErrForbidden
	}
	if !uuidPattern.MatchString(id) {
		return ErrNotFound
	}
	query, args, buildErr := database.Dialect.Delete(database.CMS(database.SavedViews)).
		Where(goqu.C("id").Eq(id), goqu.C("account_id").Eq(p.AccountID)).Prepared(true).ToSQL()
	if buildErr != nil {
		return errors.Join(ErrUnavailable, buildErr)
	}
	tag, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func storeError(err error) error {
	if errors.Is(err, ErrConflict) {
		return ErrConflict
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return ErrConflict
	}
	return errors.Join(ErrUnavailable, err)
}

// permitted checks r against the caller's current grants; anything not
// permitted is a validation failure of the submitted view.
func (s *Service) permitted(ctx context.Context, p identity.Principal, r content.ListRequest) error {
	check, err := s.check(ctx, p)
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	return queryProblem(check(r))
}

func queryProblem(err error) error {
	var invalid content.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, content.ErrNotFound):
		return ValidationError{map[string]string{"collection": "Unknown collection."}}
	case errors.Is(err, content.ErrForbidden):
		return ValidationError{map[string]string{"query": "The query uses fields you cannot read."}}
	case errors.As(err, &invalid):
		fields := make(map[string]string, len(invalid.Fields))
		for k, v := range invalid.Fields {
			fields["query."+k] = v
		}
		return ValidationError{fields}
	}
	return errors.Join(ErrUnavailable, err)
}

// checkShape bounds the stored document; field permissions and value typing
// are content's to judge against the current grants.
func checkShape(name string, q Query) map[string]string {
	fields := map[string]string{}
	if n := utf8.RuneCountInString(name); n == 0 || n > maxName || strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		fields["name"] = "Use 1 to 80 characters without surrounding spaces."
	}
	list := func(key string, items []string, limit int) {
		if len(items) > limit {
			fields[key] = "Too many entries (at most " + strconv.Itoa(limit) + ")."
			return
		}
		for _, item := range items {
			if item == "" || len(item) > 128 {
				fields[key] = "Entries must be field names."
				return
			}
		}
	}
	list("query.fields", q.Fields, maxFields)
	list("query.sort", q.Sort, maxSort)
	if len(q.Filters) > maxFilters {
		fields["query.filters"] = "At most 16 filters."
	}
	for _, f := range q.Filters {
		switch {
		case f.Field == "" || len(f.Field) > 128:
			fields["query.filters"] = "Each filter needs a field."
		case !operators[f.Op]:
			fields["query.filters"] = "Unknown filter operator."
		case f.Op == "is_null" || f.Op == "not_null":
			if len(f.Values) != 0 {
				fields["query.filters"] = "is_null and not_null take no values."
			}
		case f.Op == "in":
			if len(f.Values) < 1 || len(f.Values) > maxValues {
				fields["query.filters"] = "in takes 1 to 100 values."
			}
		case len(f.Values) != 1:
			fields["query.filters"] = "This operator takes exactly one value."
		}
	}
	if utf8.RuneCountInString(q.Search) > maxSearch {
		fields["query.search"] = "At most 200 characters."
	}
	return fields
}

var b64 = base64.RawURLEncoding

func encodeCursor(createdAt time.Time, id string) string {
	return b64.EncodeToString([]byte(strconv.FormatInt(createdAt.UnixMicro(), 10) + "." + id))
}

// decodeCursor returns nil bounds for the first page.
func decodeCursor(cursor string) (*time.Time, *string, bool) {
	if cursor == "" {
		return nil, nil, true
	}
	if len(cursor) > 128 {
		return nil, nil, false
	}
	raw, err := b64.DecodeString(cursor)
	if err != nil {
		return nil, nil, false
	}
	micros, id, ok := strings.Cut(string(raw), ".")
	if !ok || !uuidPattern.MatchString(id) {
		return nil, nil, false
	}
	n, err := strconv.ParseInt(micros, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != micros {
		return nil, nil, false
	}
	t := time.UnixMicro(n)
	return &t, &id, true
}
