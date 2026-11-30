// Package database centralizes PostgreSQL identifiers and goqu construction.
package database

import (
	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/postgres"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
)

const (
	CMSSchema     = "cms"
	PublicSchema  = "public"
	CatalogSchema = "pg_catalog"

	Accounts           = "accounts"
	ContentKeys        = "content_keys"
	EditorialAudit     = "editorial_audit"
	EditorialItems     = "editorial_items"
	EditorialRevisions = "editorial_revisions"
	EnrollmentAudit    = "enrollment_audit"
	Enrollments        = "enrollments"
	IdentityAudit      = "identity_audit"
	LoginThrottle      = "login_throttle"
	Outbox             = "outbox"
	Policies           = "policies"
	PolicyAudit        = "policy_audit"
	ReadTokens         = "read_tokens"
	SavedViews         = "saved_views"
	Sessions           = "sessions"
	PGAttribute        = "pg_attribute"
	PGClass            = "pg_class"
	PGConstraint       = "pg_constraint"
	PGDepend           = "pg_depend"
	PGInherits         = "pg_inherits"
	PGIndex            = "pg_index"
	PGNamespace        = "pg_namespace"
	PGRoles            = "pg_roles"
	PGType             = "pg_type"
	MigrationLedger    = "tsuzuri_goose_version"
)

var Dialect = goqu.Dialect("postgres")

func CMS(table string) exp.IdentifierExpression     { return goqu.S(CMSSchema).Table(table) }
func Public(table string) exp.IdentifierExpression  { return goqu.S(PublicSchema).Table(table) }
func Catalog(table string) exp.IdentifierExpression { return goqu.S(CatalogSchema).Table(table) }

func Qualified(schema, table string) string { return schema + "." + table }
func CMSName(table string) string           { return Qualified(CMSSchema, table) }

func LockCMS(table, mode string) string {
	return "LOCK TABLE " + pgx.Identifier{CMSSchema, table}.Sanitize() + " IN " + mode + " MODE"
}
