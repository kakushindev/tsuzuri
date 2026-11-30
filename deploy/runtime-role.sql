-- Local single-project deployment only. Run with psql as the database owner after Goose.
-- The runtime role reads metadata and manages identity rows; it never gets DDL,
-- business-table access, or write access to enrollments/policies (operator CLI only).
\set ON_ERROR_STOP on
\getenv runtime_password TSUZURI_RUNTIME_PASSWORD
BEGIN;
SELECT 'CREATE ROLE tsuzuri_runtime LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS'
WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'tsuzuri_runtime') \gexec
ALTER ROLE tsuzuri_runtime PASSWORD :'runtime_password';
GRANT USAGE ON SCHEMA cms TO tsuzuri_runtime;
GRANT SELECT ON TABLE public.tsuzuri_goose_version, cms.enrollments, cms.policies TO tsuzuri_runtime;
GRANT SELECT, INSERT (email, role, password_hash), UPDATE (role, disabled) ON TABLE cms.accounts TO tsuzuri_runtime;
GRANT SELECT, INSERT, DELETE ON TABLE cms.sessions, cms.read_tokens TO tsuzuri_runtime;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE cms.login_throttle TO tsuzuri_runtime;
GRANT INSERT ON TABLE cms.identity_audit TO tsuzuri_runtime;
GRANT SELECT ON TABLE cms.content_keys TO tsuzuri_runtime;
GRANT SELECT, INSERT (account_id, collection, name, query), UPDATE (name, query, updated_at), DELETE
    ON TABLE cms.saved_views TO tsuzuri_runtime;
GRANT SELECT, INSERT, UPDATE ON TABLE cms.editorial_items TO tsuzuri_runtime;
GRANT SELECT, INSERT ON TABLE cms.editorial_revisions TO tsuzuri_runtime;
GRANT INSERT ON TABLE cms.editorial_audit TO tsuzuri_runtime;
GRANT SELECT, INSERT, UPDATE ON TABLE cms.outbox TO tsuzuri_runtime;
-- v2 metadata (locked mode): read-only. Schema changes go through
-- `tsuzuri schema apply` with the owner credential.
GRANT SELECT ON TABLE public.tsuzuri_collections, public.tsuzuri_fields, public.tsuzuri_relations TO tsuzuri_runtime;
GRANT SELECT ON TABLE public.tsuzuri_roles, public.tsuzuri_policies, public.tsuzuri_access, public.tsuzuri_permissions,
    public.tsuzuri_users TO tsuzuri_runtime;
-- Business tables: column-level SELECT only, granted per enrollment by `tsuzuri schema apply|sync-grants`.
COMMIT;
