package enrollment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
)

const usage = "usage: schema inspect SCHEMA TABLE | schema apply FILE | schema remove NAME | schema sync-grants"

type receipt struct {
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
}

// Command is an offline operator interface, not an HTTP mutation endpoint.
func Command(ctx context.Context, pool *pgxpool.Pool, args []string, output io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch args[0] {
	case "inspect":
		if len(args) != 3 {
			return errors.New(usage)
		}
		var inspected *table
		err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, catalogPath); err != nil {
				return err
			}
			cat := catalog{tx, make(map[source]*table)}
			var err error
			inspected, err = cat.inspect(ctx, source{args[1], args[2]})
			return err
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(inspected)
	case "apply":
		if len(args) != 2 {
			return errors.New(usage)
		}
		c, err := loadConfig(args[1])
		if err != nil {
			return err
		}
		return change(ctx, pool, c.Name, output, func(tx pgx.Tx) (int64, error) {
			return apply(ctx, tx, &c)
		})
	case "remove":
		if len(args) != 2 || !apiName.MatchString(args[1]) {
			return errors.New(usage)
		}
		name := args[1]
		return change(ctx, pool, name, output, func(tx pgx.Tx) (int64, error) {
			role, err := runtimeRole(ctx, tx)
			if err != nil {
				return 0, err
			}
			var revision int64
			var data []byte
			removed := database.Dialect.Delete(database.CMS(database.Enrollments)).
				Where(goqu.C("name").Eq(name)).Returning("name", "configuration", "fingerprint")
			source := database.Dialect.From(goqu.T("removed")).
				Select("name", goqu.V("remove"), "configuration", "fingerprint")
			query, queryArgs, buildErr := database.Dialect.Insert(database.CMS(database.EnrollmentAudit)).
				With("removed", removed).Cols("name", "action", "configuration", "fingerprint").
				FromQuery(source).Returning("revision", "configuration").Prepared(true).ToSQL()
			if buildErr != nil {
				return 0, buildErr
			}
			err = tx.QueryRow(ctx, query, queryArgs...).Scan(&revision, &data)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fmt.Errorf("no enrollment named %q", name)
			}
			// cms.policies references enrollments without cascade: removing
			// a mapping must never silently drop (or orphan) access rules.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return 0, fmt.Errorf("enrollment %q is referenced by policies; remove them first", name)
			}
			if err != nil {
				return 0, err
			}
			old, err := decodeConfig(data)
			if err != nil {
				return 0, fmt.Errorf("enrollment %q: invalid stored configuration", name)
			}
			return revision, regrant(ctx, tx, role, &old, nil, nil, name)
		})
	case "sync-grants":
		if len(args) != 1 {
			return errors.New(usage)
		}
		var summary syncSummary
		err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, catalogPath); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, database.LockCMS(database.Enrollments, "SHARE ROW EXCLUSIVE")); err != nil {
				return err
			}
			var err error
			summary, err = syncGrants(ctx, tx)
			return err
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(summary)
	default:
		return errors.New(usage)
	}
}

func loadConfig(path string) (config, error) {
	f, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return config{}, err
	}
	if len(data) > maxFile {
		return config{}, fmt.Errorf("configuration exceeds %d bytes", maxFile)
	}
	return decodeConfig(data)
}

func change(ctx context.Context, pool *pgxpool.Pool, name string, output io.Writer, fn func(pgx.Tx) (int64, error)) error {
	var revision int64
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, catalogPath); err != nil {
			return err
		}
		// Serialize operator changes, including the collection count check and
		// policy reference checks. ACCESS SHARE (request-time loads) remains compatible;
		// policy changes take SHARE and therefore wait.
		if _, err := tx.Exec(ctx, database.LockCMS(database.Enrollments, "SHARE ROW EXCLUSIVE")); err != nil {
			return err
		}
		var err error
		revision, err = fn(tx)
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(receipt{name, revision})
}

func apply(ctx context.Context, tx pgx.Tx, c *config) (int64, error) {
	runtime, err := runtimeRole(ctx, tx)
	if err != nil {
		return 0, err
	}
	cat := catalog{tx, make(map[source]*table)}
	m, err := cat.resolve(ctx, c, c)
	if err != nil {
		return 0, err
	}
	names := make([]string, 0, len(m.fields))
	for _, f := range m.fields {
		names = append(names, f.Name)
	}
	// Unmapping a field a policy still names would make every load of that
	// collection fail closed; refuse here so the operator updates policies first.
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name] = true
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Policies)).
		Select("role", "definition").Where(goqu.C("collection").Eq(c.Name)).Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var raw []byte
		if err = rows.Scan(&role, &raw); err != nil {
			return 0, err
		}
		var references struct {
			Read struct {
				Fields []string `json:"fields"`
				Rows   []struct {
					Field string `json:"field"`
				} `json:"rows"`
			} `json:"read"`
			Write struct {
				Fields []string `json:"fields"`
			} `json:"write"`
		}
		if err = json.Unmarshal(raw, &references); err != nil {
			return 0, err
		}
		referenced := append(references.Read.Fields, references.Write.Fields...)
		for _, row := range references.Read.Rows {
			referenced = append(referenced, row.Field)
		}
		for _, field := range referenced {
			if !allowed[field] {
				return 0, fmt.Errorf("the %s policy for %q references a field this configuration does not map", role, c.Name)
			}
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	var revision int64
	data, err := json.Marshal(c)
	if err != nil {
		return 0, err
	}
	var unchanged bool
	var stored []byte
	query, args, buildErr = database.Dialect.From(database.CMS(database.Enrollments)).
		Select("revision", goqu.And(goqu.C("fingerprint").Eq(m.fingerprint),
			goqu.C("configuration").Eq(goqu.Cast(goqu.V(string(data)), "jsonb"))), "configuration").
		Where(goqu.C("name").Eq(c.Name)).Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	err = tx.QueryRow(ctx, query, args...).Scan(&revision, &unchanged, &stored)
	var old *config
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var count int
		countSQL, countArgs, buildErr := database.Dialect.From(database.CMS(database.Enrollments)).
			Select(goqu.COUNT("*")).Prepared(true).ToSQL()
		if buildErr != nil {
			return 0, buildErr
		}
		if err := tx.QueryRow(ctx, countSQL, countArgs...).Scan(&count); err != nil {
			return 0, err
		}
		if count >= maxCollections {
			return 0, errors.New("collection limit exceeded")
		}
	case err != nil:
		return 0, err
	default:
		o, err := decodeConfig(stored)
		if err != nil {
			return 0, fmt.Errorf("enrollment %q: invalid stored configuration", c.Name)
		}
		old = &o
	}
	// Reapplying, even unchanged, revokes and reissues the runtime grants so
	// unmapped columns and replaced sources lose access in this transaction.
	if err := regrant(ctx, tx, runtime, old, c, &m, c.Name); err != nil {
		return 0, err
	}
	if unchanged {
		return revision, nil
	}
	audit, args, buildErr := database.Dialect.Insert(database.CMS(database.EnrollmentAudit)).Rows(goqu.Record{
		"name": c.Name, "action": "apply", "configuration": goqu.Cast(goqu.V(string(data)), "jsonb"),
		"fingerprint": m.fingerprint,
	}).Returning("revision").Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	if err = tx.QueryRow(ctx, audit, args...).Scan(&revision); err != nil {
		return 0, err
	}
	upsert, args, buildErr := database.Dialect.Insert(database.CMS(database.Enrollments)).Rows(goqu.Record{
		"name": c.Name, "revision": revision, "configuration": goqu.Cast(goqu.V(string(data)), "jsonb"),
		"fingerprint": m.fingerprint,
	}).OnConflict(exp.NewDoUpdateConflictExpression("name", goqu.Record{
		"revision": goqu.I("excluded.revision"), "configuration": goqu.I("excluded.configuration"),
		"fingerprint": goqu.I("excluded.fingerprint"),
	})).Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	_, err = tx.Exec(ctx, upsert, args...)
	return revision, err
}
