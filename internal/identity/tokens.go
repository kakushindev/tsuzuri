package identity

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

// CreateToken mints a read token for the session's account. The secret is returned once;
// only its hash is stored. Tokens cannot mint tokens.
func (s *Service) CreateToken(ctx context.Context, p Principal, name string, collections []string, expiresAt *time.Time) (Token, string, error) {
	if p.Kind != KindSession {
		return Token{}, "", ErrForbidden
	}
	if err := validateTokenRequest(name, collections, expiresAt, time.Now()).err(); err != nil {
		return Token{}, "", err
	}
	if collections != nil {
		collections = slices.Clone(collections)
		slices.Sort(collections)
	}
	secret, err := newSecret()
	if err != nil {
		return Token{}, "", err
	}
	t := Token{Name: name, Collections: collections}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// The row lock serializes token creation per account for the active-token limit.
		var exists bool
		account, args, buildErr := database.Dialect.From(database.CMS(database.Accounts)).Select(goqu.L("TRUE")).
			Where(goqu.C("id").Eq(p.AccountID), goqu.C("disabled").IsFalse()).
			ForUpdate(exp.Wait).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, account, args...).Scan(&exists); err != nil {
			return err
		}
		clear, args, buildErr := database.Dialect.Delete(database.CMS(database.ReadTokens)).
			Where(goqu.C("account_id").Eq(p.AccountID),
				goqu.C("expires_at").Lte(goqu.Func("clock_timestamp"))).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, clear, args...); err != nil {
			return err
		}
		var active int
		count, args, buildErr := database.Dialect.From(database.CMS(database.ReadTokens)).
			Select(goqu.COUNT("*")).Where(goqu.C("account_id").Eq(p.AccountID)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, count, args...).Scan(&active); err != nil {
			return err
		}
		if active >= maxActiveTokens {
			return ErrConflict
		}
		insert, args, buildErr := database.Dialect.Insert(database.CMS(database.ReadTokens)).Rows(goqu.Record{
			"account_id": p.AccountID, "name": name, "secret_hash": domainHash(kindToken, secret),
			"collections": collections, "expires_at": expiresAt,
		}).Returning(goqu.Cast(goqu.C("id"), "text"), "created_at", "expires_at").Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, insert, args...).Scan(&t.ID, &t.CreatedAt, &t.ExpiresAt); err != nil {
			return err
		}
		return audit(ctx, tx, "token_create", &p.AccountID, p.AccountID, &t.ID,
			map[string]any{"name": name, "collections": collections, "expiresAt": expiresAt})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, "", ErrUnauthorized
	}
	if err != nil {
		return Token{}, "", err
	}
	return t, encodeTokenSecret(secret), nil
}

// ListTokens pages through the session account's active tokens, oldest first.
func (s *Service) ListTokens(ctx context.Context, p Principal, limit int, cursor string) ([]Token, string, error) {
	if p.Kind != KindSession {
		return nil, "", ErrForbidden
	}
	after, afterID, err := pageStart(limit, cursor)
	if err != nil {
		return nil, "", err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.ReadTokens)).
		Select(goqu.Cast(goqu.C("id"), "text"), "name", "collections", "created_at", "expires_at").
		Where(goqu.C("account_id").Eq(p.AccountID),
			goqu.Or(goqu.C("expires_at").IsNull(), goqu.C("expires_at").Gt(goqu.Func("clock_timestamp"))),
			goqu.Or(goqu.L("?::timestamptz IS NULL", after),
				goqu.L("(?, ?) > (?::timestamptz, ?::uuid)", goqu.C("created_at"), goqu.C("id"), after, afterID))).
		Order(goqu.C("created_at").Asc(), goqu.C("id").Asc()).Limit(uint(limit + 1)).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, "", buildErr
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	tokens, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Token, error) {
		var t Token
		err := row.Scan(&t.ID, &t.Name, &t.Collections, &t.CreatedAt, &t.ExpiresAt)
		return t, err
	})
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(tokens) > limit {
		tokens = tokens[:limit]
		last := tokens[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return tokens, next, nil
}

// RevokeToken deletes a token owned by the session account, or any token for an admin session.
func (s *Service) RevokeToken(ctx context.Context, p Principal, id string) error {
	if p.Kind != KindSession {
		return ErrForbidden
	}
	if !validUUID(id) {
		return ErrNotFound
	}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		var owner, name string
		remove, args, buildErr := database.Dialect.Delete(database.CMS(database.ReadTokens)).
			Where(goqu.C("id").Eq(id), goqu.Or(goqu.C("account_id").Eq(p.AccountID), goqu.V(p.Role == RoleAdmin))).
			Returning(goqu.Cast(goqu.C("account_id"), "text"), "name").Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if err := tx.QueryRow(ctx, remove, args...).Scan(&owner, &name); err != nil {
			return err
		}
		return audit(ctx, tx, "token_revoke", &p.AccountID, owner, &id, map[string]any{"name": name})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// pageStart validates the page size and decodes the keyset cursor (nil time = first page).
func pageStart(limit int, cursor string) (*time.Time, *string, error) {
	if err := pageLimit(limit); err != nil {
		return nil, nil, err
	}
	if cursor == "" {
		return nil, nil, nil
	}
	at, id, ok := decodeCursor(cursor)
	if !ok {
		return nil, nil, invalid("cursor", "is invalid")
	}
	return &at, &id, nil
}
