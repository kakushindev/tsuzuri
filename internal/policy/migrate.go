package policy

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/doug-martin/goqu/v9"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/database"
	"tsuzuri/internal/enrollment"
)

// Enrollment rewrites are audited as 'migrate'. The widened check outlives a
// rollback because audit history (including those rows) is immutable.
const schemaUp = `
ALTER TABLE cms.enrollment_audit DROP CONSTRAINT enrollment_audit_action_check,
    ADD CONSTRAINT enrollment_audit_action_check CHECK (action IN ('apply', 'remove', 'migrate'));
CREATE TABLE cms.policy_audit (
    revision bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    role text NOT NULL,
    collection text NOT NULL,
    action text NOT NULL CHECK (action IN ('apply', 'remove')),
    actor text NOT NULL DEFAULT session_user,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    definition jsonb NOT NULL
);
-- No cascade: removing an enrollment must fail while policies reference it.
CREATE TABLE cms.policies (
    role text NOT NULL CHECK (role IN ('anonymous', 'editor', 'publisher', 'admin')),
    collection text NOT NULL REFERENCES cms.enrollments (name) ON UPDATE RESTRICT ON DELETE RESTRICT,
    revision bigint NOT NULL REFERENCES cms.policy_audit (revision),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'
        AND role = definition->>'role' AND collection = definition->>'collection'
        AND octet_length(definition::text) <= 131072
        AND (role <> 'anonymous' OR (NOT definition ? 'write' AND definition->'publish' = 'false'::jsonb))),
    PRIMARY KEY (role, collection)
);
CREATE INDEX policies_collection ON cms.policies (collection);`

// MigrateUp is migration 004: it creates the policy tables, converts legacy
// publicRead flags into equivalent anonymous policies and strips the flags,
// keeping undrifted enrollments valid without reapply.
func MigrateUp(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, catalogPath); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, schemaUp); err != nil {
		return err
	}
	grants, err := enrollment.StripPublicRead(ctx, tx)
	if err != nil {
		return err
	}
	for _, g := range grants {
		def := definition{Role: "anonymous", Collection: g.Collection, Read: readRule{Fields: g.Fields}}
		if def.Read.Fields == nil {
			def.Read.Fields = []string{}
		}
		if err := def.validate(); err != nil {
			return fmt.Errorf("legacy grant for %q: %w", g.Collection, err)
		}
		data, err := json.Marshal(def)
		if err != nil {
			return err
		}
		audit, args, buildErr := database.Dialect.Insert(database.CMS(database.PolicyAudit)).Rows(goqu.Record{
			"role": "anonymous", "collection": g.Collection, "action": "apply",
			"definition": goqu.Cast(goqu.V(string(data)), "jsonb"),
		}).Returning("revision").Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		var revision int64
		if err := tx.QueryRow(ctx, audit, args...).Scan(&revision); err != nil {
			return err
		}
		insert, args, buildErr := database.Dialect.Insert(database.CMS(database.Policies)).Rows(goqu.Record{
			"role": "anonymous", "collection": g.Collection, "revision": revision,
			"definition": goqu.Cast(goqu.V(string(data)), "jsonb"),
		}).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, insert, args...); err != nil {
			return err
		}
	}
	return nil
}

// MigrateDown restores publicRead flags from anonymous policies and drops the
// policy tables. Legacy flags cannot express row rules, so an anonymous policy
// with rows becomes private rather than broader; role policies are dropped.
func MigrateDown(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, catalogPath); err != nil {
		return err
	}
	query, args, buildErr := database.Dialect.From(database.CMS(database.Policies)).
		Select("definition").Where(goqu.C("role").Eq("anonymous")).
		Order(goqu.C("collection").Asc()).Prepared(true).ToSQL()
	if buildErr != nil {
		return buildErr
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	defs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (definition, error) {
		var data []byte
		if err := row.Scan(&data); err != nil {
			return definition{}, err
		}
		return decodeDefinition(data)
	})
	if err != nil {
		return err
	}
	var grants []enrollment.PublicRead
	for _, def := range defs {
		if len(def.Read.Rows) == 0 {
			grants = append(grants, enrollment.PublicRead{Collection: def.Collection, Fields: def.Read.Fields})
		}
	}
	if _, err := tx.Exec(ctx, `DROP TABLE cms.policies; DROP TABLE cms.policy_audit`); err != nil {
		return err
	}
	return enrollment.RestorePublicRead(ctx, tx, grants)
}
