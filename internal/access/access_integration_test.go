//go:build integration

package access_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/access"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/testpg"
)

func TestMain(m *testing.M) { testpg.Main(m) }

var (
	ip    = netip.MustParseAddr("10.0.0.5")
	alice = "00000000-0000-4000-8000-00000000000a"
	bob   = "00000000-0000-4000-8000-00000000000b"
	child = "00000000-0000-4000-8000-0000000000c1"
	root  = "00000000-0000-4000-8000-0000000000c0"
)

// setup: a notes collection owned by users, two roles (child inherits
// root), and policies exercising row rules, field rules and IP limits.
func setup(t *testing.T) (*pgxpool.Pool, *query.Engine) {
	t.Helper()
	ctx := context.Background()
	pool := testpg.DB(t)
	exec(t, pool, `
		CREATE TABLE public.notes (id serial PRIMARY KEY, owner uuid REFERENCES public.tsuzuri_users(id),
			title text, secret text, status text);
		INSERT INTO public.tsuzuri_roles (id, name) VALUES ('`+root+`', 'Root'), ('`+child+`', 'Child');
		UPDATE public.tsuzuri_roles SET parent = '`+root+`' WHERE id = '`+child+`';
		INSERT INTO public.tsuzuri_users (id, role, status) VALUES ('`+alice+`', '`+child+`', 'active'), ('`+bob+`', NULL, 'active');
		INSERT INTO public.notes (owner, title, secret, status) VALUES
			('`+alice+`', 'a1', 's-a1', 'published'), ('`+alice+`', 'a2', 's-a2', 'draft'),
			('`+bob+`', 'b1', 's-b1', 'published'), ('`+bob+`', 'b2', 's-b2', 'draft');
		-- Root role: own notes, every field.
		INSERT INTO public.tsuzuri_policies (id, name) VALUES ('00000000-0000-4000-8000-0000000000f1', 'own');
		INSERT INTO public.tsuzuri_access (role, policy) VALUES ('`+root+`', '00000000-0000-4000-8000-0000000000f1');
		INSERT INTO public.tsuzuri_permissions (policy, collection, action, permissions, fields)
			VALUES ('00000000-0000-4000-8000-0000000000f1', 'notes', 'read', '{"owner":{"_eq":"$CURRENT_USER"}}', '{*}');
		-- Also on the root role: published notes of anyone, but not the secret.
		INSERT INTO public.tsuzuri_policies (id, name) VALUES ('00000000-0000-4000-8000-0000000000f2', 'published');
		INSERT INTO public.tsuzuri_access (role, policy) VALUES ('`+root+`', '00000000-0000-4000-8000-0000000000f2');
		INSERT INTO public.tsuzuri_permissions (policy, collection, action, permissions, fields)
			VALUES ('00000000-0000-4000-8000-0000000000f2', 'notes', 'read', '{"status":{"_eq":"published"}}', '{id,title,status}');
		-- Bob: an admin policy limited to an office network.
		INSERT INTO public.tsuzuri_policies (id, name, admin_access, ip_access) VALUES ('00000000-0000-4000-8000-0000000000f3', 'office admin', true, '{192.168.1.0/24}');
		INSERT INTO public.tsuzuri_access ("user", policy) VALUES ('`+bob+`', '00000000-0000-4000-8000-0000000000f3');
	`)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := schema.Configure(ctx, tx, []string{"notes"}, schema.Options{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s, _, err := schema.Read(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return pool, &query.Engine{Model: query.NewModel(s), Limits: query.DefaultLimits}
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

func perms(t *testing.T, pool *pgxpool.Pool, user string, from netip.Addr) *access.Set {
	t.Helper()
	ctx := context.Background()
	acc, err := access.ForUser(ctx, pool, user, from)
	if err != nil {
		t.Fatal(err)
	}
	s, err := access.Load(ctx, pool, acc)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func list(t *testing.T, e *query.Engine, pool *pgxpool.Pool, p query.Permissions, params string) ([]map[string]any, map[string]any, error) {
	t.Helper()
	v, _ := url.ParseQuery(params)
	q, err := query.Parse(v, query.DefaultLimits)
	if err != nil {
		return nil, nil, err
	}
	res, err := e.List(context.Background(), pool, "notes", q, p)
	if err != nil {
		return nil, nil, err
	}
	var rows []map[string]any
	_ = json.Unmarshal(res.Data, &rows)
	return rows, res.Meta, nil
}

func TestRoleInheritanceAndRowRules(t *testing.T) {
	pool, e := setup(t)
	p := perms(t, pool, alice, ip)
	if len(p.Acc.Roles) != 2 || p.Acc.Roles[0] != child || p.Acc.Roles[1] != root {
		t.Fatalf("role chain = %v, want child then root", p.Acc.Roles)
	}
	rows, meta, err := list(t, e, pool, p, "sort=title&meta=total_count,filter_count")
	if err != nil {
		t.Fatal(err)
	}
	// Alice sees her two notes and Bob's published one (union of policies).
	got := map[string]any{}
	for _, r := range rows {
		got[r["title"].(string)] = r["secret"]
	}
	if len(rows) != 3 || got["a1"] != "s-a1" || got["a2"] != "s-a2" {
		t.Fatalf("rows = %v", rows)
	}
	// Field-level item permissions: Bob's note is readable only through the
	// "published" policy, which doesn't include secret.
	if secret, ok := got["b1"]; !ok || secret != nil {
		t.Fatalf("b1 secret = %v (present %v), want null", secret, ok)
	}
	if meta["total_count"].(int64) != 3 || meta["filter_count"].(int64) != 3 {
		t.Fatalf("counts must include only readable rows: %v", meta)
	}
}

func TestHiddenFieldsCantBeUsedIndirectly(t *testing.T) {
	pool, e := setup(t)
	// A user whose only access is the "published" policy (no secret, no owner).
	exec(t, pool, `INSERT INTO public.tsuzuri_users (id, status) VALUES ('00000000-0000-4000-8000-0000000000dd', 'active');
		INSERT INTO public.tsuzuri_access ("user", policy) VALUES ('00000000-0000-4000-8000-0000000000dd', '00000000-0000-4000-8000-0000000000f2')`)
	p := perms(t, pool, "00000000-0000-4000-8000-0000000000dd", ip)
	for _, params := range []string{
		"fields=secret",
		`filter={"secret":{"_eq":"s-b1"}}`,
		"sort=secret",
		"aggregate[count]=secret",
		"groupBy=owner",
		"fields=owner",
		`filter={"_or":[{"title":{"_eq":"b1"}},{"secret":{"_nnull":true}}]}`,
	} {
		if _, _, err := list(t, e, pool, p, params); !isStatus(err, 403) {
			t.Errorf("%s: want 403, got %v", params, err)
		}
	}
	// Search doesn't look at hidden fields: "s-b1" only appears in secret.
	rows, _, err := list(t, e, pool, p, "search=s-b1")
	if err != nil || len(rows) != 0 {
		t.Fatalf("search matched a hidden field: %v %v", rows, err)
	}
	// "*" returns only readable fields, on published rows only.
	rows, _, _ = list(t, e, pool, p, "sort=title")
	if len(rows) != 2 {
		t.Fatalf("published rows = %d", len(rows))
	}
	for _, r := range rows {
		if _, ok := r["secret"]; ok {
			t.Fatalf("secret present in %v", r)
		}
	}
	// A hidden item is 404, not 403, so its existence doesn't leak.
	q, _ := query.Parse(url.Values{}, query.DefaultLimits)
	var id int
	_ = pool.QueryRow(context.Background(), "SELECT id FROM public.notes WHERE title = 'b2'").Scan(&id)
	if _, err := e.One(context.Background(), pool, "notes", itoa(id), q, p); !isStatus(err, 404) {
		t.Fatalf("hidden item: %v", err)
	}
}

func TestIPAccessAndInactiveUsers(t *testing.T) {
	pool, e := setup(t)
	// Outside the office network Bob's admin policy doesn't apply: no access.
	p := perms(t, pool, bob, ip)
	if p.Admin() {
		t.Fatal("admin policy applied outside its IP allow-list")
	}
	if _, _, err := list(t, e, pool, p, ""); !isStatus(err, 403) {
		t.Fatalf("bob outside the office: %v", err)
	}
	if !perms(t, pool, bob, netip.MustParseAddr("192.168.1.20")).Admin() {
		t.Fatal("admin policy not applied inside its IP allow-list")
	}
	if perms(t, pool, bob, netip.Addr{}).Admin() {
		t.Fatal("an unknown caller address must not satisfy an IP allow-list")
	}
	exec(t, pool, `UPDATE public.tsuzuri_users SET status = 'suspended' WHERE id = '`+alice+`'`)
	if _, err := access.ForUser(context.Background(), pool, alice, ip); !errors.Is(err, access.ErrInactive) {
		t.Fatalf("suspended user: %v", err)
	}
}

func TestChangesApplyOnNextLoad(t *testing.T) {
	pool, e := setup(t)
	before, _, _ := list(t, e, pool, perms(t, pool, alice, ip), "")
	exec(t, pool, `DELETE FROM public.tsuzuri_access WHERE policy = '00000000-0000-4000-8000-0000000000f2'`)
	after, _, _ := list(t, e, pool, perms(t, pool, alice, ip), "")
	if len(before) != 3 || len(after) != 2 {
		t.Fatalf("rows before %d, after removing a policy %d", len(before), len(after))
	}
}

func TestPublicHasNoAccessByDefault(t *testing.T) {
	pool, e := setup(t)
	acc, err := access.Public(context.Background(), pool, ip)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := access.Load(context.Background(), pool, acc)
	if _, _, err := list(t, e, pool, p, ""); !isStatus(err, 403) {
		t.Fatalf("public without a policy: %v", err)
	}
}

func isStatus(err error, status int) bool {
	var qe *query.Error
	return errors.As(err, &qe) && qe.Status == status
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

// A role whose policies grant content permissions but no app access can't
// use the studio; the reference project's "Newsroom" role is this case.
func TestRoleWarnings(t *testing.T) {
	pool, _ := setup(t)
	warnings, err := access.Warnings(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, w := range warnings {
		got[w.Role] = true
	}
	if !got["Root"] || !got["Child"] || len(warnings) != 2 {
		t.Fatalf("warnings = %+v, want Root and Child (inherits Root)", warnings)
	}
	exec(t, pool, `UPDATE public.tsuzuri_policies SET app_access = true WHERE name = 'own'`)
	if warnings, _ = access.Warnings(context.Background(), pool); len(warnings) != 0 {
		t.Fatalf("warnings after granting app access: %+v", warnings)
	}
}
