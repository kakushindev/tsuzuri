package policy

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
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
	"tsuzuri/internal/enrollment"
)

const usage = "usage: policy apply FILE | policy remove ROLE COLLECTION | policy list"

type receipt struct {
	Role       string `json:"role"`
	Collection string `json:"collection"`
	Revision   int64  `json:"revision"`
}

type listed struct {
	definition
	Revision int64 `json:"revision"`
}

// Command is an offline operator interface, not an HTTP mutation endpoint.
func Command(ctx context.Context, pool *pgxpool.Pool, args []string, output io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch args[0] {
	case "apply":
		if len(args) != 2 {
			return errors.New(usage)
		}
		def, err := loadDefinition(args[1])
		if err != nil {
			return err
		}
		return change(ctx, pool, def.Role, def.Collection, output, func(tx pgx.Tx) (int64, error) {
			return apply(ctx, tx, &def)
		})
	case "remove":
		if len(args) != 3 || !validRole(args[1]) || !apiName.MatchString(args[2]) {
			return errors.New(usage)
		}
		role, collection := args[1], args[2]
		return change(ctx, pool, role, collection, output, func(tx pgx.Tx) (int64, error) {
			var revision int64
			removed := database.Dialect.Delete(database.CMS(database.Policies)).
				Where(goqu.C("role").Eq(role), goqu.C("collection").Eq(collection)).
				Returning("role", "collection", "definition")
			source := database.Dialect.From(goqu.T("removed")).
				Select("role", "collection", goqu.V("remove"), "definition")
			query, queryArgs, buildErr := database.Dialect.Insert(database.CMS(database.PolicyAudit)).
				With("removed", removed).Cols("role", "collection", "action", "definition").
				FromQuery(source).Returning("revision").Prepared(true).ToSQL()
			if buildErr != nil {
				return 0, buildErr
			}
			err := tx.QueryRow(ctx, query, queryArgs...).Scan(&revision)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fmt.Errorf("no %s policy for %q", role, collection)
			}
			return revision, err
		})
	case "list":
		if len(args) != 1 {
			return errors.New(usage)
		}
		policies := []listed{}
		err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, catalogPath); err != nil {
				return err
			}
			query, args, buildErr := database.Dialect.From(database.CMS(database.Policies)).
				Select("definition", "revision").
				Order(goqu.C("collection").Asc(), goqu.C("role").Asc()).Prepared(true).ToSQL()
			if buildErr != nil {
				return buildErr
			}
			rows, err := tx.Query(ctx, query, args...)
			if err != nil {
				return err
			}
			policies, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (listed, error) {
				var l listed
				var data []byte
				if err := row.Scan(&data, &l.Revision); err != nil {
					return l, err
				}
				l.definition, err = decodeDefinition(data)
				return l, err
			})
			return err
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(policies)
	default:
		return errors.New(usage)
	}
}

func loadDefinition(path string) (definition, error) {
	f, err := os.Open(path)
	if err != nil {
		return definition{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return definition{}, err
	}
	return decodeDefinition(data)
}

func change(ctx context.Context, pool *pgxpool.Pool, role, collection string, output io.Writer, fn func(pgx.Tx) (int64, error)) error {
	var revision int64
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, catalogPath); err != nil {
			return err
		}
		// Validate against a mapping no enrollment change can alter until
		// commit, and serialize policy changes. Request-time loads (ACCESS
		// SHARE) remain compatible with both locks.
		if _, err := tx.Exec(ctx, database.LockCMS(database.Enrollments, "SHARE")); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, database.LockCMS(database.Policies, "SHARE ROW EXCLUSIVE")); err != nil {
			return err
		}
		var err error
		revision, err = fn(tx)
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(receipt{role, collection, revision})
}

func apply(ctx context.Context, tx pgx.Tx, def *definition) (int64, error) {
	models, err := enrollment.Resolve(ctx, tx, []string{def.Collection})
	if err != nil {
		return 0, fmt.Errorf("collection %q: %w", def.Collection, err)
	}
	if err := def.check(&models[0]); err != nil {
		return 0, err
	}
	data, err := json.Marshal(def)
	if err != nil {
		return 0, err
	}
	var revision int64
	var unchanged bool
	query, args, buildErr := database.Dialect.From(database.CMS(database.Policies)).
		Select(goqu.C("revision"), goqu.C("definition").Eq(goqu.Cast(goqu.V(string(data)), "jsonb"))).
		Where(goqu.C("role").Eq(def.Role), goqu.C("collection").Eq(def.Collection)).
		Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	err = tx.QueryRow(ctx, query, args...).Scan(&revision, &unchanged)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return 0, err
	case unchanged:
		return revision, nil
	}
	audit, args, buildErr := database.Dialect.Insert(database.CMS(database.PolicyAudit)).Rows(goqu.Record{
		"role": def.Role, "collection": def.Collection, "action": "apply",
		"definition": goqu.Cast(goqu.V(string(data)), "jsonb"),
	}).Returning("revision").Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	if err = tx.QueryRow(ctx, audit, args...).Scan(&revision); err != nil {
		return 0, err
	}
	upsert, args, buildErr := database.Dialect.Insert(database.CMS(database.Policies)).Rows(goqu.Record{
		"role": def.Role, "collection": def.Collection, "revision": revision,
		"definition": goqu.Cast(goqu.V(string(data)), "jsonb"),
	}).OnConflict(exp.NewDoUpdateConflictExpression("role,collection", goqu.Record{
		"revision": goqu.I("excluded.revision"), "definition": goqu.I("excluded.definition"),
	})).Prepared(true).ToSQL()
	if buildErr != nil {
		return 0, buildErr
	}
	_, err = tx.Exec(ctx, upsert, args...)
	return revision, err
}
