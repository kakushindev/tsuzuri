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

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/codes"
	"go.uber.org/fx"
	"tsuzuri/db"
)

// openStorage opens STORAGE_DIR/private, where uploads, staged uploads and
// the transform cache live. It must be a real directory, not a link.
func openStorage(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir("private", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := root.Lstat("private")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("private must be a directory, not a link")
	}
	return root.OpenRoot("private")
}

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
	private *os.Root
}

func newDependencies(c config, pool *pgxpool.Pool, t *telemetry, lc fx.Lifecycle) *dependencies {
	d := &dependencies{pool: pool, tele: t}
	lc.Append(fx.Hook{OnStart: func(ctx context.Context) error {
		root, err := openStorage(c.storage)
		if err != nil {
			return fmt.Errorf("open local storage: %w", err)
		}
		d.private = root
		if err := d.check(ctx); err != nil {
			root.Close()
			return err
		}
		return nil
	}, OnStop: func(context.Context) error { return d.private.Close() }})
	return d
}

// readiness needs the newest migration and the runtime role's grants on the
// tables every request touches.
const readiness = `SELECT EXISTS (SELECT 1 FROM public.tsuzuri_goose_version WHERE version_id = $1 AND is_applied)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_collections'), 'SELECT'), false)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_users'), 'UPDATE'), false)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_sessions'), 'INSERT'), false)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_tokens'), 'UPDATE'), false)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_permissions'), 'SELECT'), false)
	AND coalesce(has_table_privilege(to_regclass('public.tsuzuri_files'), 'INSERT'), false)`

func (d *dependencies) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx, span := d.tele.tracer.Start(ctx, "db.check_schema_version")
	var ready bool
	err := d.pool.QueryRow(ctx, readiness, db.Latest()).Scan(&ready)
	if err != nil || !ready {
		span.SetStatus(codes.Error, "database unavailable")
	}
	span.End()
	if err != nil || !ready {
		return errors.New("database or migrations unavailable")
	}
	if err := probe(d.private); err != nil {
		return errors.New("private storage unavailable")
	}
	return nil
}
