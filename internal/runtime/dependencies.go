package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/codes"
	"go.uber.org/fx"
	"tsuzuri/db"
	"tsuzuri/internal/database"
)

type volumes struct{ private, public *os.Root }

func openVolumes(dir string) (volumes, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return volumes{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return volumes{}, err
	}
	defer root.Close()
	open := func(name string) (*os.Root, error) {
		if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s must be a directory, not a link", name)
		}
		return root.OpenRoot(name)
	}
	priv, err := open("private")
	if err != nil {
		return volumes{}, err
	}
	pub, err := open("public")
	if err != nil {
		priv.Close()
		return volumes{}, err
	}
	return volumes{priv, pub}, nil
}

func (v volumes) close() { v.public.Close(); v.private.Close() }

func probe(root *os.Root) error {
	var nonce [12]byte
	rand.Read(nonce[:])
	name := fmt.Sprintf(".readiness-%x", nonce)
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write([]byte{0})
	return errors.Join(writeErr, f.Close(), root.Remove(name))
}

func disjoint(a, b string) bool {
	canonical := func(path string) string {
		p, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		p, err = filepath.Abs(p)
		if err != nil {
			return ""
		}
		return p
	}
	a, b = canonical(a), canonical(b)
	outside := func(root, target string) bool {
		rel, err := filepath.Rel(root, target)
		return err == nil && (rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
	}
	return a != "" && b != "" && outside(a, b) && outside(b, a)
}

type dependencies struct {
	pool    *pgxpool.Pool
	tele    *telemetry
	volumes volumes
}

func newDependencies(c config, pool *pgxpool.Pool, t *telemetry, lc fx.Lifecycle) *dependencies {
	d := &dependencies{pool: pool, tele: t}
	lc.Append(fx.Hook{OnStart: func(ctx context.Context) error {
		v, err := openVolumes(c.storage)
		if err != nil {
			return fmt.Errorf("open local storage: %w", err)
		}
		d.volumes = v
		if err := d.check(ctx); err != nil {
			v.close()
			return err
		}
		return nil
	}, OnStop: func(context.Context) error { d.volumes.close(); return nil }})
	return d
}

func (d *dependencies) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx, span := d.tele.tracer.Start(ctx, "db.check_schema_version")
	var migrated bool
	// Readiness requires the newest schema and the runtime's least-privilege grants.
	ledger := database.Dialect.From(database.Public(database.MigrationLedger)).Select(goqu.L("1")).
		Where(goqu.C("version_id").Eq(db.Latest()), goqu.C("is_applied").IsTrue())
	checks := []exp.Expression{goqu.L("EXISTS ?", ledger)}
	for _, grant := range []struct{ table, privilege string }{
		{database.Enrollments, "SELECT"}, {database.Policies, "SELECT"}, {database.Sessions, "INSERT"},
		{database.ContentKeys, "SELECT"}, {database.SavedViews, "DELETE"}, {database.EditorialItems, "UPDATE"},
		{database.EditorialRevisions, "INSERT"}, {database.Outbox, "INSERT"},
	} {
		checks = append(checks, goqu.Func("coalesce",
			goqu.Func("has_table_privilege", goqu.Func("to_regclass", database.CMSName(grant.table)), grant.privilege), false))
	}
	// v2 tables (public schema).
	for _, grant := range []struct{ table, privilege string }{
		{"tsuzuri_collections", "SELECT"}, {"tsuzuri_users", "UPDATE"}, {"tsuzuri_sessions", "INSERT"},
		{"tsuzuri_tokens", "UPDATE"}, {"tsuzuri_permissions", "SELECT"}, {"tsuzuri_files", "INSERT"},
	} {
		checks = append(checks, goqu.Func("coalesce",
			goqu.Func("has_table_privilege", goqu.Func("to_regclass", "public."+grant.table), grant.privilege), false))
	}
	query, args, buildErr := database.Dialect.Select(goqu.And(checks...)).Prepared(true).ToSQL()
	if buildErr != nil {
		return errors.New("database readiness query unavailable")
	}
	err := d.pool.QueryRow(ctx, query, args...).Scan(&migrated)
	if err != nil || !migrated {
		span.SetStatus(codes.Error, "database unavailable")
	}
	span.End()
	if err != nil || !migrated {
		return errors.New("database or bootstrap migration unavailable")
	}
	if err := probe(d.volumes.private); err != nil {
		return errors.New("private storage unavailable")
	}
	if err := probe(d.volumes.public); err != nil {
		return errors.New("public storage unavailable")
	}
	return nil
}
