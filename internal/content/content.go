// Package content serves policy-filtered reads of enrolled collections:
// projection, typed filters, search, keyset pagination, opt-in counts and
// bounded relation loading. Every call runs in one read-only snapshot that
// also loads the caller's policies; nothing is cached.
package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
)

var (
	ErrNotFound    = errors.New("not found")
	ErrForbidden   = errors.New("forbidden")
	ErrUnavailable = errors.New("content unavailable") // drift, timeout or database failure
	// ErrSchemaUnavailable is the ErrUnavailable for a policy or enrollment
	// snapshot that cannot be loaded (e.g. catalog drift).
	ErrSchemaUnavailable = fmt.Errorf("%w: schema unavailable", ErrUnavailable)
)

// ValidationError carries safe messages keyed by request parameter: fields,
// sort, expand, search, cursor, limit, filter, filter[<field>][<op>] or id.
type ValidationError struct{ Fields map[string]string }

func (e ValidationError) Error() string {
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k+" "+e.Fields[k])
	}
	sort.Strings(keys)
	return "invalid " + strings.Join(keys, "; ")
}

func invalid(field, message string) error {
	return ValidationError{Fields: map[string]string{field: message}}
}

// Filter is one raw query condition; the engine types its values.
type Filter struct {
	Field, Op string
	Values    []string
}

type ListRequest struct {
	Collection           string
	Fields, Sort, Expand []string // nil = defaults
	Filters              []Filter
	Search               string
	Limit                int // 1..100; the caller applies the default
	Cursor               string
	Count                bool
}

type Page struct {
	Items      []json.RawMessage
	NextCursor *string
	HasMore    bool
	Total      *int64
}

type Service struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Service { return &Service{pool} }

// Session settings make text renderings exact and stable: UTC timestamps,
// ISO dates and shortest round-trip floats.
const settings = `SET LOCAL statement_timeout = '5s'; SET LOCAL TimeZone = 'UTC';
SET LOCAL DateStyle = 'ISO, YMD'; SET LOCAL extra_float_digits = 1`

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// read runs fn in one read-only REPEATABLE READ snapshot holding the
// caller's policies.
func (s *Service) read(ctx context.Context, p identity.Principal, fn func(pgx.Tx, *view) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return unavailable(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, settings); err != nil {
		return unavailable(err)
	}
	g, err := policy.LoadTx(ctx, tx, p)
	if err != nil {
		var pgErr *pgconn.PgError
		var netErr net.Error
		if ctx.Err() != nil || pgconn.Timeout(err) || errors.As(err, &pgErr) || errors.As(err, &netErr) {
			return unavailable(err)
		}
		return fmt.Errorf("%w: %w", ErrSchemaUnavailable, err)
	}
	return fn(tx, newView(g, p.Kind == identity.KindAnonymous))
}

func cursorKey(ctx context.Context, tx pgx.Tx) ([]byte, error) {
	var key []byte
	query, args, buildErr := database.Dialect.From(database.CMS(database.ContentKeys)).
		Select(goqu.C("cursor_key")).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, unavailable(buildErr)
	}
	err := tx.QueryRow(ctx, query, args...).Scan(&key)
	return key, unavailable(err)
}

// List returns one page of the collection under the caller's policy.
func (s *Service) List(ctx context.Context, p identity.Principal, r ListRequest) (Page, error) {
	if r.Limit < 1 || r.Limit > maxLimit {
		return Page{}, invalid("limit", "must be between 1 and 100")
	}
	var page Page
	err := s.read(ctx, p, func(tx pgx.Tx, v *view) error {
		pl, err := planList(v, r)
		if err != nil {
			return err
		}
		aad := cursorAAD(p, pl.binding)
		var key []byte
		var after []*string
		if r.Cursor != "" {
			if key, err = cursorKey(ctx, tx); err != nil {
				return err
			}
			if after, err = openCursor(key, aad, r.Cursor, len(pl.sort)); err != nil {
				return invalid("cursor", "is invalid or belongs to another query")
			}
		}
		sql, args, err := listSQL(pl, after, r.Limit)
		if err != nil {
			return unavailable(err)
		}
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return unavailable(err)
		}
		var last []*string
		page.Items = make([]json.RawMessage, 0, r.Limit)
		for rows.Next() {
			values := make([]*string, len(pl.outputs)+len(pl.sort))
			targets := make([]any, len(values))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				rows.Close()
				return unavailable(err)
			}
			if len(page.Items) == r.Limit {
				page.HasMore = true
				continue
			}
			item, err := pl.item(values[:len(pl.outputs)])
			if err != nil {
				rows.Close()
				return unavailable(err)
			}
			page.Items = append(page.Items, item)
			last = values[len(pl.outputs):]
		}
		if err := rows.Err(); err != nil {
			return unavailable(err)
		}
		if page.HasMore {
			if key == nil {
				if key, err = cursorKey(ctx, tx); err != nil {
					return err
				}
			}
			next, err := sealCursor(key, aad, last)
			if err != nil {
				return unavailable(err)
			}
			page.NextCursor = &next
		}
		if r.Count {
			sql, args, err := countSQL(pl)
			if err != nil {
				return unavailable(err)
			}
			var total int64
			if err := tx.QueryRow(ctx, sql, args...).Scan(&total); err != nil {
				return unavailable(err)
			}
			page.Total = &total
		}
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	return page, nil
}

// Get returns one row by primary key. A missing row and one excluded by
// the caller's row predicates are both ErrNotFound.
func (s *Service) Get(ctx context.Context, p identity.Principal, collection, id string, fields, expand []string) (json.RawMessage, error) {
	var item json.RawMessage
	err := s.read(ctx, p, func(tx pgx.Tx, v *view) error {
		pl, err := planGet(v, collection, fields, expand)
		if err != nil {
			return err
		}
		m := &pl.coll.model
		normalized, ok := typedValue(m.PrimaryKeyType, m.PrimaryKeySQL, id)
		if !ok {
			return invalid("id", "is not a valid "+m.PrimaryKeyType)
		}
		sql, args, err := getSQL(pl, normalized)
		if err != nil {
			return unavailable(err)
		}
		values := make([]*string, len(pl.outputs))
		targets := make([]any, len(values))
		for i := range values {
			targets[i] = &values[i]
		}
		if len(targets) == 0 { // the query then selects a constant
			targets = append(targets, new(int32))
		}
		if err := tx.QueryRow(ctx, sql, args...).Scan(targets...); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return unavailable(err)
		}
		item, err = pl.item(values)
		return unavailable(err)
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}
