// Package access resolves who a caller is (user, role chain, policies) and
// compiles their permissions (PRD ACL-2..5). One compiled Set serves every
// read and write path, so REST, GraphQL, realtime and MCP enforce the same
// rules.
package access

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tsuzuri/internal/query"
)

// DB is what this package needs from pgx.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Accountability identifies the caller. User is empty for the public.
type Accountability struct {
	User     string
	Role     string   // the user's own role
	Roles    []string // own role first, then ancestors
	Policies []string // policies in effect after IP checks
	Admin    bool     // any policy with admin access
	App      bool     // any policy with app access
	TFA      bool     // any policy enforces two-factor
	IP       netip.Addr
}

// Public is the accountability of unauthenticated callers.
func Public(ctx context.Context, db DB, ip netip.Addr) (*Accountability, error) {
	a := &Accountability{IP: ip}
	return a, a.loadPolicies(ctx, db, `SELECT p.id, p.ip_access, p.admin_access, p.app_access, p.enforce_tfa
		FROM public.tsuzuri_access x JOIN public.tsuzuri_policies p ON p.id = x.policy
		WHERE x.role IS NULL AND x."user" IS NULL`)
}

// ForUser resolves an active user's role chain and policies. Suspended or
// otherwise inactive users get ErrInactive.
func ForUser(ctx context.Context, db DB, userID string, ip netip.Addr) (*Accountability, error) {
	a := &Accountability{User: userID, IP: ip}
	var role *string
	var status string
	if err := db.QueryRow(ctx, `SELECT role, status FROM public.tsuzuri_users WHERE id = $1`, userID).Scan(&role, &status); err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrInactive
		}
		return nil, err
	}
	if status != "active" {
		return nil, ErrInactive
	}
	if role != nil {
		a.Role = *role
		rows, err := db.Query(ctx, `WITH RECURSIVE chain(id, parent, depth) AS (
				SELECT id, parent, 0 FROM public.tsuzuri_roles WHERE id = $1
				UNION ALL
				SELECT r.id, r.parent, c.depth + 1 FROM public.tsuzuri_roles r JOIN chain c ON r.id = c.parent WHERE c.depth < 32)
			SELECT id::text FROM chain ORDER BY depth`, *role)
		if err != nil {
			return nil, err
		}
		if a.Roles, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return nil, err
		}
	}
	return a, a.loadPolicies(ctx, db, `SELECT p.id, p.ip_access, p.admin_access, p.app_access, p.enforce_tfa
		FROM public.tsuzuri_access x JOIN public.tsuzuri_policies p ON p.id = x.policy
		WHERE x."user" = $1 OR x.role = ANY($2::uuid[])
		ORDER BY x.sort NULLS LAST, p.id`, userID, a.Roles)
}

// ForRole resolves a role's chain and policies without a user (share
// links that act as a role).
func ForRole(ctx context.Context, db DB, roleID string, ip netip.Addr) (*Accountability, error) {
	a := &Accountability{Role: roleID, IP: ip}
	rows, err := db.Query(ctx, `WITH RECURSIVE chain(id, parent, depth) AS (
			SELECT id, parent, 0 FROM public.tsuzuri_roles WHERE id = $1
			UNION ALL
			SELECT r.id, r.parent, c.depth + 1 FROM public.tsuzuri_roles r JOIN chain c ON r.id = c.parent WHERE c.depth < 32)
		SELECT id::text FROM chain ORDER BY depth`, roleID)
	if err != nil {
		return nil, err
	}
	if a.Roles, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, err
	}
	if len(a.Roles) == 0 {
		return nil, ErrInactive
	}
	return a, a.loadPolicies(ctx, db, `SELECT p.id, p.ip_access, p.admin_access, p.app_access, p.enforce_tfa
		FROM public.tsuzuri_access x JOIN public.tsuzuri_policies p ON p.id = x.policy
		WHERE x.role = ANY($1::uuid[]) ORDER BY x.sort NULLS LAST, p.id`, a.Roles)
}

// ErrInactive: the user doesn't exist or isn't active.
var ErrInactive = fmt.Errorf("user is not active")

func (a *Accountability) loadPolicies(ctx context.Context, db DB, sql string, args ...any) error {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ips []string
		var admin, app, tfa bool
		if err := rows.Scan(&id, &ips, &admin, &app, &tfa); err != nil {
			return err
		}
		if !ipAllowed(ips, a.IP) || slices.Contains(a.Policies, id) {
			continue
		}
		a.Policies = append(a.Policies, id)
		a.Admin = a.Admin || admin
		a.App = a.App || app
		a.TFA = a.TFA || tfa
	}
	return rows.Err()
}

// ipAllowed: no list allows everyone; otherwise the address must fall in one
// of the prefixes (bare addresses count as /32 or /128). An unknown caller
// address never passes a list.
func ipAllowed(list []string, ip netip.Addr) bool {
	if len(list) == 0 {
		return true
	}
	if !ip.IsValid() {
		return false
	}
	for _, s := range list {
		s = strings.TrimSpace(s)
		if p, err := netip.ParsePrefix(s); err == nil && p.Contains(ip) {
			return true
		}
		if addr, err := netip.ParseAddr(s); err == nil && addr == ip.Unmap() {
			return true
		}
	}
	return false
}

// Rule is one permission row after dynamic variables are substituted.
type Rule struct {
	Filter     map[string]any // nil: every row
	Fields     []string       // "*" for all
	Validation map[string]any
	Presets    map[string]any
}

// AllowsField reports whether the rule covers field.
func (r Rule) AllowsField(field string) bool {
	return slices.Contains(r.Fields, "*") || slices.Contains(r.Fields, field)
}

// Set is a caller's compiled permissions.
type Set struct {
	Acc   *Accountability
	rules map[[2]string][]Rule // (collection, action) → rules, any of which grants
}

// Admin reports whether permissions are bypassed.
func (s *Set) Admin() bool { return s.Acc != nil && s.Acc.Admin }

// Rules returns the rules for an action on a collection; ok is false when
// the caller has none (no access at all).
func (s *Set) Rules(collection, action string) ([]Rule, bool) {
	r := s.rules[[2]string{collection, action}]
	return r, len(r) > 0
}

// Load compiles the permissions of acc's policies.
func Load(ctx context.Context, db DB, acc *Accountability) (*Set, error) {
	s := &Set{Acc: acc, rules: map[[2]string][]Rule{}}
	if acc.Admin || len(acc.Policies) == 0 {
		return s, nil
	}
	rows, err := db.Query(ctx, `SELECT collection, action, permissions, validation, presets, fields
		FROM public.tsuzuri_permissions WHERE policy = ANY($1::uuid[]) ORDER BY id`, acc.Policies)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var collection, action string
		var perm, valid, presets []byte
		var fields []string
		if err := rows.Scan(&collection, &action, &perm, &valid, &presets, &fields); err != nil {
			return nil, err
		}
		r := Rule{Fields: fields}
		if r.Filter, err = decode(perm, acc); err != nil {
			return nil, fmt.Errorf("permission %s.%s: %w", collection, action, err)
		}
		if r.Validation, err = decode(valid, acc); err != nil {
			return nil, fmt.Errorf("permission %s.%s validation: %w", collection, action, err)
		}
		if r.Presets, err = decode(presets, acc); err != nil {
			return nil, fmt.Errorf("permission %s.%s presets: %w", collection, action, err)
		}
		key := [2]string{collection, action}
		s.rules[key] = append(s.rules[key], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if acc.App {
		for _, m := range appMinimum {
			var filter map[string]any
			if m.filter != "" {
				_ = json.Unmarshal([]byte(m.filter), &filter)
				filter = substitute(filter, acc).(map[string]any)
			}
			var validation map[string]any
			if m.validation != "" {
				_ = json.Unmarshal([]byte(m.validation), &validation)
				validation = substitute(validation, acc).(map[string]any)
			}
			for _, action := range strings.Split(m.actions, ",") {
				r := Rule{Filter: filter, Fields: []string{"*"}}
				if action == "create" {
					r.Validation = validation
				}
				key := [2]string{m.collection, action}
				s.rules[key] = append(s.rules[key], r)
			}
		}
	}
	return s, nil
}

// appMinimum is what every studio user can do, whatever their policies
// grant (the reference CMS's app access minimum permissions): read their own user,
// roles and policies and the translation strings; read their own views,
// their roles' and global bookmarks; manage their own views and bookmarks;
// read active manual flows.
var appMinimum = []struct{ collection, actions, filter, validation string }{
	{"tsuzuri_users", "read", `{"id": {"_eq": "$CURRENT_USER"}}`, ""},
	{"tsuzuri_roles", "read", `{"id": {"_in": "$CURRENT_ROLES"}}`, ""},
	{"tsuzuri_policies", "read", `{"id": {"_in": "$CURRENT_POLICIES"}}`, ""},
	{"tsuzuri_translations", "read", "", ""},
	{"tsuzuri_presets", "read", `{"_or": [{"user": {"_eq": "$CURRENT_USER"}}, {"_and": [{"user": {"_null": true}}, {"role": {"_in": "$CURRENT_ROLES"}}]}, {"_and": [{"user": {"_null": true}}, {"role": {"_null": true}}]}]}`, ""},
	{"tsuzuri_presets", "create,update,delete", `{"user": {"_eq": "$CURRENT_USER"}}`, `{"user": {"_eq": "$CURRENT_USER"}, "role": {"_null": true}}`},
	{"tsuzuri_notifications", "read,update,delete", `{"recipient": {"_eq": "$CURRENT_USER"}}`, ""},
	// Active manual flows, so the studio can show their buttons.
	{"tsuzuri_flows", "read", `{"_and": [{"trigger": {"_eq": "manual"}}, {"status": {"_eq": "active"}}]}`, ""},
}

func decode(raw []byte, acc *Accountability) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, nil
	}
	return substitute(m, acc).(map[string]any), nil
}

// substitute replaces dynamic variables. $NOW stays for the query engine,
// which evaluates it in the database.
func substitute(v any, acc *Accountability) any {
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			t[k] = substitute(c, acc)
		}
		return t
	case []any:
		for i := range t {
			t[i] = substitute(t[i], acc)
		}
		return t
	case string:
		switch t {
		case "$CURRENT_USER":
			return nullable(acc.User)
		case "$CURRENT_ROLE":
			return nullable(acc.Role)
		case "$CURRENT_ROLES":
			return list(acc.Roles)
		case "$CURRENT_POLICIES":
			return list(acc.Policies)
		}
	}
	return v
}

func list(ids []string) []any {
	out := make([]any, len(ids))
	for i, s := range ids {
		out[i] = s
	}
	return out
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ReadRules implements query.Permissions.
func (s *Set) ReadRules(collection string) ([]query.ReadRule, bool) {
	rules, ok := s.Rules(collection, "read")
	if !ok {
		return nil, false
	}
	out := make([]query.ReadRule, len(rules))
	for i, r := range rules {
		out[i] = query.ReadRule{Filter: clone(r.Filter), Fields: r.Fields}
	}
	return out, true
}

// clone deep-copies a filter so the compiler can't alter the cached rule.
func clone(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

var _ query.Permissions = (*Set)(nil)

// Warning flags an access configuration that's probably a mistake.
type Warning struct {
	Role    string `json:"role"`
	Problem string `json:"problem"`
}

// Warnings reports roles (including inherited policies) that grant content
// permissions but no app access, so their members can use the API but not
// sign in to the studio (PRD §2 reference gaps).
func Warnings(ctx context.Context, db DB) ([]Warning, error) {
	rows, err := db.Query(ctx, `
		WITH RECURSIVE chain(role, ancestor, depth) AS (
			SELECT id, id, 0 FROM public.tsuzuri_roles
			UNION ALL
			SELECT c.role, r.parent, c.depth + 1 FROM chain c JOIN public.tsuzuri_roles r ON r.id = c.ancestor
			WHERE r.parent IS NOT NULL AND c.depth < 32),
		effective AS (
			SELECT c.role, p.id AS policy, p.app_access, p.admin_access
			FROM chain c JOIN public.tsuzuri_access x ON x.role = c.ancestor JOIN public.tsuzuri_policies p ON p.id = x.policy)
		SELECT r.name FROM public.tsuzuri_roles r
		WHERE EXISTS (SELECT 1 FROM effective e JOIN public.tsuzuri_permissions perm ON perm.policy = e.policy
		              WHERE e.role = r.id AND perm.collection NOT LIKE 'tsuzuri\_%')
		  AND NOT EXISTS (SELECT 1 FROM effective e WHERE e.role = r.id AND (e.app_access OR e.admin_access))
		ORDER BY r.name`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make([]Warning, len(names))
	for i, n := range names {
		out[i] = Warning{Role: n, Problem: "grants content permissions but no app access, so members can't sign in to the studio"}
	}
	return out, nil
}

// App reports whether the caller may use the studio.
func (s *Set) App() bool { return s.Acc != nil && (s.Acc.App || s.Acc.Admin) }

// Summary describes the caller's access per collection and action, for the
// studio: "full" when one rule covers every row and field, "partial"
// otherwise. Admins get no entries: they have everything.
func (s *Set) Summary() map[string]map[string]string {
	out := map[string]map[string]string{}
	for key, rules := range s.rules {
		level := "partial"
		for _, r := range rules {
			if r.Filter == nil && slices.Contains(r.Fields, "*") {
				level = "full"
				break
			}
		}
		if out[key[0]] == nil {
			out[key[0]] = map[string]string{}
		}
		out[key[0]][key[1]] = level
	}
	return out
}
