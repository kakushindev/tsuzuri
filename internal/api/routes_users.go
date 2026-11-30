package api

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/items"
)

// Users are items of tsuzuri_users, except for the password: it isn't part
// of the query model (never readable), so creates and updates take it out
// of the payload, check the password policy, and store the Argon2id hash.
// Setting it needs the "password" field (or "*") in the caller's rule.

func passwordAllowed(w items.Writer, action string) bool {
	if w.Admin() {
		return true
	}
	rules, _ := w.Rules("tsuzuri_users", action)
	for _, r := range rules {
		if slices.Contains(r.Fields, "*") || slices.Contains(r.Fields, "password") {
			return true
		}
	}
	return false
}

// takePassword removes and hashes the password, and normalizes the email.
func (a *App) takePassword(ctx context.Context, c *Caller, action string, payload map[string]any) (string, error) {
	if e, ok := payload["email"].(string); ok {
		payload["email"] = auth.NormalizeEmail(e)
	}
	raw, has := payload["password"]
	if !has {
		return "", nil
	}
	delete(payload, "password")
	pw, ok := raw.(string)
	if !ok {
		return "", &Error{Status: 400, Code: "invalid_payload", Message: "password must be a string", Details: map[string]any{"field": "password"}}
	}
	if !passwordAllowed(c.Writer, action) {
		return "", &Error{Status: 403, Code: "forbidden", Message: "You can't set passwords.", Details: map[string]any{"field": "password"}}
	}
	if err := a.Auth.CheckPassword(ctx, pw); err != nil {
		return "", err
	}
	return auth.HashPassword(ctx, pw)
}

func (h itemsHandler) createUser(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	var payload map[string]any
	if err := readJSON(r, &payload); err != nil {
		fail(w, r, err)
		return
	}
	hash, err := h.a.takePassword(r.Context(), c, "create", payload)
	if err != nil {
		fail(w, r, err)
		return
	}
	var key string
	err = pgx.BeginFunc(r.Context(), h.a.DB, func(tx pgx.Tx) error {
		var err error
		if key, err = h.a.Items.Create(r.Context(), tx, c.Writer, c.User(), "tsuzuri_users", payload, nil); err != nil {
			return err
		}
		if hash != "" {
			_, err = tx.Exec(r.Context(), `UPDATE public.tsuzuri_users SET password = $2 WHERE id = $1`, key, hash)
		}
		return err
	})
	if err != nil {
		fail(w, r, userError(err))
		return
	}
	h.respondKeys(w, r, e, c, "tsuzuri_users", []string{key}, false)
}

func (h itemsHandler) updateUser(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	key := r.PathValue("id")
	var payload map[string]any
	if err := readJSON(r, &payload); err != nil {
		fail(w, r, err)
		return
	}
	hash, err := h.a.takePassword(r.Context(), c, "update", payload)
	if err != nil {
		fail(w, r, err)
		return
	}
	err = pgx.BeginFunc(r.Context(), h.a.DB, func(tx pgx.Tx) error {
		// Also with only a password: checks the caller may update this user.
		if err := h.a.Items.Update(r.Context(), tx, c.Writer, c.User(), "tsuzuri_users", key, payload, "", nil); err != nil {
			return err
		}
		if hash != "" {
			// A new password ends the user's sessions and resets lockout.
			if _, err := tx.Exec(r.Context(), `UPDATE public.tsuzuri_users SET password = $2, failed_logins = 0 WHERE id = $1`, key, hash); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `DELETE FROM public.tsuzuri_sessions WHERE "user" = $1`, key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		fail(w, r, userError(err))
		return
	}
	h.respondKeys(w, r, e, c, "tsuzuri_users", []string{key}, false)
}

// userError explains the unique email index.
func userError(err error) error {
	if e := toError(err); e.Code == "record_not_unique" {
		return &Error{Status: 400, Code: "record_not_unique", Message: "A user with this email already exists.", Details: map[string]any{"field": "email"}}
	}
	if strings.Contains(err.Error(), "tsuzuri_users_email_check") {
		return &Error{Status: 400, Code: "validation_failed", Message: "Enter a valid email.", Details: map[string]any{"field": "email"}}
	}
	return err
}
