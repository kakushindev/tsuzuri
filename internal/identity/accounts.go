package identity

import (
	"context"
	"errors"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
)

func adminLockQuery() (string, []any, error) {
	return database.Dialect.Select(goqu.Func("pg_advisory_xact_lock", 7461656, 1)).Prepared(true).ToSQL()
}

func (s *Service) ListAccounts(ctx context.Context, p Principal, limit int, cursor string) ([]Account, string, error) {
	if !p.adminSession() {
		return nil, "", ErrForbidden
	}
	after, afterID, err := pageStart(limit, cursor)
	if err != nil {
		return nil, "", err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Accounts)).
		Select(goqu.Cast(goqu.C("id"), "text"), "email", "role", "disabled", "created_at").
		Where(goqu.Or(
			goqu.L("?::timestamptz IS NULL", after),
			goqu.L("(?, ?) > (?::timestamptz, ?::uuid)", goqu.C("created_at"), goqu.C("id"), after, afterID),
		)).Order(goqu.C("created_at").Asc(), goqu.C("id").Asc()).Limit(uint(limit + 1)).Prepared(true).ToSQL()
	if buildErr != nil {
		return nil, "", buildErr
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	accounts, err := pgx.CollectRows(rows, scanAccount)
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(accounts) > limit {
		accounts = accounts[:limit]
		last := accounts[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return accounts, next, nil
}

func scanAccount(row pgx.CollectableRow) (Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Email, &a.Role, &a.Disabled, &a.CreatedAt)
	return a, err
}

func validateAccount(email string, role Role, password string) error {
	fields := make(map[string]string)
	if !validEmail(email) {
		fields["email"] = "must be a valid email address of at most 254 bytes"
	}
	if !validRole(role) {
		fields["role"] = "must be editor, publisher or admin"
	}
	if !validPassword(password) {
		fields["password"] = "must be 12-256 bytes"
	}
	return ValidationError{fields}.err()
}

// CreateAccount provisions an account (admin only). Duplicate email → ErrConflict.
func (s *Service) CreateAccount(ctx context.Context, p Principal, email string, role Role, password string) (Account, error) {
	if !p.adminSession() {
		return Account{}, ErrForbidden
	}
	email = normalizeEmail(email)
	if err := validateAccount(email, role, password); err != nil {
		return Account{}, err
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return Account{}, err
	}
	var a Account
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		var err error
		a, err = insertAccount(ctx, tx, email, role, hash)
		if err != nil {
			return err
		}
		return audit(ctx, tx, "account_create", &p.AccountID, a.ID, nil, map[string]any{"role": role})
	})
	return a, err
}

func insertAccount(ctx context.Context, tx pgx.Tx, email string, role Role, hash string) (Account, error) {
	query, args, buildErr := database.Dialect.Insert(database.CMS(database.Accounts)).
		Rows(goqu.Record{"email": email, "role": role, "password_hash": hash}).
		OnConflict(exp.NewDoNothingConflictExpression()).
		Returning(goqu.Cast(goqu.C("id"), "text"), "email", "role", "disabled", "created_at").
		Prepared(true).ToSQL()
	if buildErr != nil {
		return Account{}, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return Account{}, err
	}
	a, err := pgx.CollectExactlyOneRow(rows, scanAccount)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrConflict
	}
	return a, err
}

// UpdateAccount changes role and/or disabled (admin only). Demoting or disabling the last
// active admin → ErrConflict. Disabling deletes the account's sessions and tokens.
func (s *Service) UpdateAccount(ctx context.Context, p Principal, id string, role *Role, disabled *bool) (Account, error) {
	if !p.adminSession() {
		return Account{}, ErrForbidden
	}
	if role != nil && !validRole(*role) {
		return Account{}, invalid("role", "must be editor, publisher or admin")
	}
	if !validUUID(id) {
		return Account{}, ErrNotFound
	}
	var a Account
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		lock, args, buildErr := adminLockQuery()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, lock, args...); err != nil {
			return err
		}
		query, args, buildErr := database.Dialect.From(database.CMS(database.Accounts)).
			Select(goqu.Cast(goqu.C("id"), "text"), "email", "role", "disabled", "created_at").
			Where(goqu.C("id").Eq(id)).ForUpdate(exp.Wait).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		if a, err = pgx.CollectExactlyOneRow(rows, scanAccount); err != nil {
			return err
		}
		newRole, newDisabled := a.Role, a.Disabled
		if role != nil {
			newRole = *role
		}
		if disabled != nil {
			newDisabled = *disabled
		}
		if newRole == a.Role && newDisabled == a.Disabled {
			return nil
		}
		if a.Role == RoleAdmin && !a.Disabled && (newRole != RoleAdmin || newDisabled) {
			var others int
			count, args, buildErr := database.Dialect.From(database.CMS(database.Accounts)).
				Select(goqu.COUNT("*")).Where(goqu.C("role").Eq(RoleAdmin), goqu.C("disabled").IsFalse(),
				goqu.C("id").Neq(id)).Prepared(true).ToSQL()
			if buildErr != nil {
				return buildErr
			}
			if err := tx.QueryRow(ctx, count, args...).Scan(&others); err != nil {
				return err
			}
			if others == 0 {
				return ErrConflict
			}
		}
		update, args, buildErr := database.Dialect.Update(database.CMS(database.Accounts)).
			Set(goqu.Record{"role": newRole, "disabled": newDisabled}).
			Where(goqu.C("id").Eq(id)).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, update, args...); err != nil {
			return err
		}
		if newRole != a.Role {
			if err := audit(ctx, tx, "role_change", &p.AccountID, id, nil,
				map[string]any{"from": a.Role, "to": newRole}); err != nil {
				return err
			}
		}
		if newDisabled != a.Disabled {
			action := "account_enable"
			if newDisabled {
				action = "account_disable"
				deleteSessions, args, buildErr := database.Dialect.Delete(database.CMS(database.Sessions)).
					Where(goqu.C("account_id").Eq(id)).Prepared(true).ToSQL()
				if buildErr != nil {
					return buildErr
				}
				if _, err := tx.Exec(ctx, deleteSessions, args...); err != nil {
					return err
				}
				deleteTokens, args, buildErr := database.Dialect.Delete(database.CMS(database.ReadTokens)).
					Where(goqu.C("account_id").Eq(id)).Prepared(true).ToSQL()
				if buildErr != nil {
					return buildErr
				}
				if _, err := tx.Exec(ctx, deleteTokens, args...); err != nil {
					return err
				}
			}
			if err := audit(ctx, tx, action, &p.AccountID, id, nil, nil); err != nil {
				return err
			}
		}
		a.Role, a.Disabled = newRole, newDisabled
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	return a, nil
}
