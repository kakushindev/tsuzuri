package paritykit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

// LoadAccess writes the Harbor Commons roles, policies, access links and permissions
// from fixture/access.json into a Tsuzuri database, and gives each corpus
// identity its role or direct policy (user IDs from fixture/users.json).
// IDs are derived from names, so repeated loads match.
func LoadAccess(ctx context.Context, tx pgx.Tx, fixtureDir string) error {
	var acc struct {
		Roles []struct {
			Name, Icon  string
			Description *string
		}
		Policies []struct {
			Name        string
			Public      bool
			Icon        string
			Description *string
			AdminAccess bool `json:"admin_access"`
			AppAccess   bool `json:"app_access"`
			EnforceTFA  bool `json:"enforce_tfa"`
			Roles       []string
		}
		Permissions []struct {
			Policy, Collection               string
			Actions, Fields                  []string
			Permissions, Validation, Presets any
		}
	}
	if err := readJSON(filepath.Join(fixtureDir, "access.json"), &acc); err != nil {
		return err
	}
	var users map[string]string
	if err := readJSON(filepath.Join(fixtureDir, "users.json"), &users); err != nil {
		return err
	}
	for _, r := range acc.Roles {
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_roles (id, name, icon, description) VALUES ($1, $2, $3, $4)`,
			ID("role", r.Name), r.Name, r.Icon, r.Description); err != nil {
			return fmt.Errorf("role %s: %w", r.Name, err)
		}
	}
	for _, p := range acc.Policies {
		if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_policies (id, name, icon, description, admin_access, app_access, enforce_tfa)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, ID("policy", p.Name), p.Name, p.Icon, p.Description, p.AdminAccess, p.AppAccess, p.EnforceTFA); err != nil {
			return fmt.Errorf("policy %s: %w", p.Name, err)
		}
		if p.Public {
			if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_access (policy) VALUES ($1)`, ID("policy", p.Name)); err != nil {
				return err
			}
		}
		for _, role := range p.Roles {
			if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_access (role, policy) VALUES ($1, $2)`, ID("role", role), ID("policy", p.Name)); err != nil {
				return err
			}
		}
	}
	for _, p := range acc.Permissions {
		for _, action := range p.Actions {
			if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_permissions (policy, collection, action, permissions, validation, presets, fields)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, ID("policy", p.Policy), systemName(p.Collection), action,
				jsonOrNil(p.Permissions), jsonOrNil(p.Validation), jsonOrNil(p.Presets), p.Fields); err != nil {
				return fmt.Errorf("permission %s %s.%s: %w", p.Policy, p.Collection, action, err)
			}
		}
	}
	for name, id := range Identities {
		uid := users[id.Email]
		if uid == "" {
			return fmt.Errorf("identity %s has no user in users.json", name)
		}
		if id.Role != "" {
			if _, err := tx.Exec(ctx, `UPDATE public.tsuzuri_users SET role = $2 WHERE id = $1`, uid, ID("role", id.Role)); err != nil {
				return err
			}
		}
		if id.Policy != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_access ("user", policy) VALUES ($1, $2)`, uid, ID("policy", id.Policy)); err != nil {
				return err
			}
		}
	}
	// The admin identity uses the Administrator role.
	_, err := tx.Exec(ctx, `UPDATE public.tsuzuri_users SET role = $2 WHERE id = $1`, users[Identities["admin"].Email], ID("role", "Administrator"))
	return err
}

func systemName(c string) string {
	if len(c) > 9 && c[:9] == "directus_" {
		return "tsuzuri_" + c[9:]
	}
	return c
}

func jsonOrNil(v any) any {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return b
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
