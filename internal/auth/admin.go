package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Bootstrap creates the first administrator: an Administrator role and an
// admin policy if missing, and an active user with a password. It is
// refused once any active user has admin access.
func (s *Service) Bootstrap(ctx context.Context, email, password string) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE public.tsuzuri_users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var admins int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.tsuzuri_users u
			JOIN public.tsuzuri_access x ON x."user" = u.id OR x.role = u.role
			JOIN public.tsuzuri_policies p ON p.id = x.policy
			WHERE p.admin_access AND u.status = 'active'`).Scan(&admins); err != nil {
			return err
		}
		if admins > 0 {
			return &Error{409, "already_bootstrapped", "an administrator already exists"}
		}
		var role string
		err := tx.QueryRow(ctx, `SELECT r.id FROM public.tsuzuri_roles r JOIN public.tsuzuri_access x ON x.role = r.id
			JOIN public.tsuzuri_policies p ON p.id = x.policy WHERE p.admin_access LIMIT 1`).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := tx.QueryRow(ctx, `INSERT INTO public.tsuzuri_roles (name, icon, description)
				VALUES ('Administrator', 'verified', 'Initial administrative role with unrestricted access.') RETURNING id`).Scan(&role); err != nil {
				return err
			}
			var policy string
			if err := tx.QueryRow(ctx, `INSERT INTO public.tsuzuri_policies (name, icon, admin_access, app_access)
				VALUES ('Administrator', 'verified', true, true) RETURNING id`).Scan(&policy); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_access (role, policy) VALUES ($1, $2)`, role, policy); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		id, err = s.CreateUser(ctx, tx, NewUser{Email: email, Password: password, Role: role})
		return err
	})
	return id, err
}

// EnableLocal turns email and password sign-in back on (break-glass, CLI
// only): an operator can always recover access when SSO is broken.
func (s *Service) EnableLocal(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_auth_settings SET local_enabled = true`)
	return err
}

// Unlock reactivates a suspended user and clears failed attempts.
func (s *Service) Unlock(ctx context.Context, email string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET status = 'active', failed_logins = 0
		WHERE email = $1 AND status = 'suspended'`, NormalizeEmail(email))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("no suspended user with email %s", NormalizeEmail(email))
	}
	return nil
}

// SetPassword replaces a user's password (CLI and admin use).
func (s *Service) SetPassword(ctx context.Context, email, password string) error {
	if err := s.CheckPassword(ctx, password); err != nil {
		return err
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return err
	}
	tag, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET password = $2 WHERE email = $1`, NormalizeEmail(email), hash)
	if err == nil && tag.RowsAffected() == 0 {
		return fmt.Errorf("no user with email %s", NormalizeEmail(email))
	}
	return err
}
