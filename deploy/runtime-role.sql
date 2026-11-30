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
-- v2 (locked mode). Metadata is read-only: schema changes go through
-- `tsuzuri schema apply` with the owner credential. Everything else in
-- public is ordinary data the API manages within its own permission checks.
GRANT USAGE ON SCHEMA public TO tsuzuri_runtime;
GRANT SELECT ON TABLE public.tsuzuri_collections, public.tsuzuri_fields, public.tsuzuri_relations,
    public.tsuzuri_migrations, public.tsuzuri_auth_providers TO tsuzuri_runtime;
GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.tsuzuri_users, public.tsuzuri_roles, public.tsuzuri_policies,
    public.tsuzuri_access, public.tsuzuri_permissions, public.tsuzuri_sessions, public.tsuzuri_access_tokens,
    public.tsuzuri_tokens, public.tsuzuri_oidc_states, public.tsuzuri_files, public.tsuzuri_folders,
    public.tsuzuri_translations, public.tsuzuri_presets, public.tsuzuri_activity, public.tsuzuri_revisions,
    public.tsuzuri_comments, public.tsuzuri_shares, public.tsuzuri_notifications, public.tsuzuri_user_links, public.tsuzuri_flows, public.tsuzuri_operations,
    public.tsuzuri_flow_runs, public.tsuzuri_flow_jobs, public.tsuzuri_mcp_log, public.tsuzuri_oauth_clients,
    public.tsuzuri_oauth_codes, public.tsuzuri_ai_providers, public.tsuzuri_ai_usage, public.tsuzuri_ai_conversations,
    public.tsuzuri_ai_drafts TO tsuzuri_runtime;
GRANT SELECT, UPDATE ON TABLE public.tsuzuri_auth_settings, public.tsuzuri_settings TO tsuzuri_runtime;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO tsuzuri_runtime;
-- Collection tables: DML on every table that isn't a tsuzuri_ system table,
-- now and for collections the owner creates later.
SELECT format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.%I TO tsuzuri_runtime', c.relname)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v') AND c.relname NOT LIKE 'tsuzuri\_%' \gexec
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO tsuzuri_runtime;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE ON SEQUENCES TO tsuzuri_runtime;
COMMIT;
