-- Tsuzuri's schema: metadata, access, authentication, files, settings,
-- translations, presets, accountability, collaboration, flows, MCP and AI,
-- all in public with the tsuzuri_ prefix. Content tables are created by the
-- DDL engine, never by migrations.

-- +goose Up
-- metadata

-- Metadata core (PRD MOD-1..13, §5 "One schema, public"). System tables
-- live in public with the reserved tsuzuri_ prefix; every non-folder
-- collection is a real public.<collection> table and every non-alias field a
-- real column. Column and constraint facts are read from the catalog, never
-- duplicated here; these tables hold only what the catalog can't express.

-- Collection metadata, one row per collection (table-backed or folder).
-- Columns mirror Directus 11 directus_collections so snapshots round-trip.
CREATE TABLE public.tsuzuri_collections (
    collection text PRIMARY KEY
        CHECK (collection ~ '^[A-Za-z_][A-Za-z0-9_]{0,62}$'
               AND collection NOT LIKE 'tsuzuri\_%' AND collection NOT LIKE 'directus\_%'),
    icon text,
    note text,
    display_template text,
    hidden boolean NOT NULL DEFAULT false,
    singleton boolean NOT NULL DEFAULT false,
    translations jsonb CHECK (translations IS NULL OR jsonb_typeof(translations) = 'array'),
    archive_field text,
    archive_app_filter boolean NOT NULL DEFAULT true,
    archive_value text,
    unarchive_value text,
    sort_field text,
    accountability text DEFAULT 'all' CHECK (accountability IS NULL OR accountability IN ('all', 'activity')),
    color text,
    item_duplication_fields jsonb CHECK (item_duplication_fields IS NULL OR jsonb_typeof(item_duplication_fields) = 'array'),
    sort integer,
    "group" text REFERENCES public.tsuzuri_collections (collection) ON UPDATE CASCADE ON DELETE SET NULL,
    collapse text NOT NULL DEFAULT 'open' CHECK (collapse IN ('open', 'closed', 'locked')),
    preview_url text,
    versioning boolean NOT NULL DEFAULT false,
    -- false for folder collections (no table)
    has_table boolean NOT NULL DEFAULT true
);

-- Field metadata. Alias fields (relations, presentation, groups) exist only
-- here; other fields also exist as columns of public.<collection>.
CREATE TABLE public.tsuzuri_fields (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    collection text NOT NULL REFERENCES public.tsuzuri_collections (collection) ON UPDATE CASCADE ON DELETE CASCADE,
    field text NOT NULL CHECK (field ~ '^[A-Za-z_][A-Za-z0-9_-]{0,63}$'),
    type text NOT NULL,
    special text[],
    interface text,
    options jsonb,
    display text,
    display_options jsonb,
    readonly boolean NOT NULL DEFAULT false,
    hidden boolean NOT NULL DEFAULT false,
    sort integer,
    width text NOT NULL DEFAULT 'full' CHECK (width IN ('half', 'half-left', 'half-right', 'full', 'fill')),
    translations jsonb CHECK (translations IS NULL OR jsonb_typeof(translations) = 'array'),
    note text,
    conditions jsonb CHECK (conditions IS NULL OR jsonb_typeof(conditions) = 'array'),
    required boolean NOT NULL DEFAULT false,
    "group" text,
    validation jsonb CHECK (validation IS NULL OR jsonb_typeof(validation) = 'object'),
    validation_message text,
    searchable boolean NOT NULL DEFAULT true,
    UNIQUE (collection, field)
);

-- Relation metadata. The foreign-key constraint itself lives in the catalog;
-- this row adds what the catalog can't: the reverse alias, junctions,
-- many-to-any targets, sort fields and deselect behaviour.
CREATE TABLE public.tsuzuri_relations (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    many_collection text NOT NULL,
    many_field text NOT NULL,
    one_collection text,
    one_field text,
    one_collection_field text,
    one_allowed_collections jsonb CHECK (one_allowed_collections IS NULL OR jsonb_typeof(one_allowed_collections) = 'array'),
    junction_field text,
    sort_field text,
    one_deselect_action text NOT NULL DEFAULT 'nullify' CHECK (one_deselect_action IN ('nullify', 'delete')),
    UNIQUE (many_collection, many_field)
);

-- Audit of every schema change applied by the DDL engine (MOD-1, MOD-12).
CREATE TABLE public.tsuzuri_migrations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    actor text NOT NULL DEFAULT session_user,
    origin text NOT NULL CHECK (origin IN ('cli', 'api', 'import')),
    steps jsonb NOT NULL CHECK (jsonb_typeof(steps) = 'array'),
    before_hash text NOT NULL CHECK (before_hash ~ '^[0-9a-f]{64}$'),
    after_hash text NOT NULL CHECK (after_hash ~ '^[0-9a-f]{64}$')
);

-- System collections that user collections can reference (user_created,
-- file and image fields, folders). Created with their keys only so relations
-- get real foreign keys now; steps 7 (users) and 12 (files, folders) add the
-- remaining columns with ALTER TABLE.
CREATE TABLE public.tsuzuri_users (id uuid PRIMARY KEY);
CREATE TABLE public.tsuzuri_folders (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    parent uuid REFERENCES public.tsuzuri_folders (id)
);
CREATE TABLE public.tsuzuri_files (
    id uuid PRIMARY KEY,
    folder uuid REFERENCES public.tsuzuri_folders (id) ON DELETE SET NULL
);

-- access

-- Access control (PRD ACL-1..5): nested roles, composable policies,
-- per-collection permissions. Columns mirror Directus 11 (directus_roles,
-- directus_policies, directus_access, directus_permissions) so a Directus
-- project's access configuration imports unchanged.

CREATE TABLE public.tsuzuri_roles (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    icon text NOT NULL DEFAULT 'supervised_user_circle',
    description text,
    -- children inherit their parents' policies
    parent uuid REFERENCES public.tsuzuri_roles (id) ON DELETE SET NULL CHECK (parent IS DISTINCT FROM id)
);

CREATE TABLE public.tsuzuri_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    icon text NOT NULL DEFAULT 'badge',
    description text,
    -- CIDR allow-list; NULL allows every address
    ip_access text[],
    enforce_tfa boolean NOT NULL DEFAULT false,
    -- admin_access bypasses permissions; app_access allows studio sign-in
    admin_access boolean NOT NULL DEFAULT false,
    app_access boolean NOT NULL DEFAULT false
);

-- Users get their role and status; profile and credential columns follow
-- with authentication below.
ALTER TABLE public.tsuzuri_users
    ADD COLUMN role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE SET NULL,
    ADD COLUMN status text NOT NULL DEFAULT 'active'
        CHECK (status IN ('draft', 'invited', 'unverified', 'active', 'suspended', 'archived'));

-- Attaches a policy to a role, to a user, or (both NULL) to the public:
-- unauthenticated callers.
CREATE TABLE public.tsuzuri_access (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE CASCADE,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    policy uuid NOT NULL REFERENCES public.tsuzuri_policies (id) ON DELETE CASCADE,
    sort integer,
    CHECK (role IS NULL OR "user" IS NULL)
);
CREATE INDEX tsuzuri_access_role ON public.tsuzuri_access (role);
CREATE INDEX tsuzuri_access_user ON public.tsuzuri_access ("user");
CREATE UNIQUE INDEX tsuzuri_access_public ON public.tsuzuri_access (policy) WHERE role IS NULL AND "user" IS NULL;

CREATE TABLE public.tsuzuri_permissions (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy uuid NOT NULL REFERENCES public.tsuzuri_policies (id) ON DELETE CASCADE,
    collection text NOT NULL,
    action text NOT NULL CHECK (action IN ('create', 'read', 'update', 'delete', 'share')),
    -- item rule: a filter rows must match (NULL or {} = every row)
    permissions jsonb CHECK (permissions IS NULL OR jsonb_typeof(permissions) = 'object'),
    -- payload rule for create/update
    validation jsonb CHECK (validation IS NULL OR jsonb_typeof(validation) = 'object'),
    -- values forced on create/update
    presets jsonb CHECK (presets IS NULL OR jsonb_typeof(presets) = 'object'),
    -- allowed fields; '*' means all
    fields text[]
);
CREATE INDEX tsuzuri_permissions_policy ON public.tsuzuri_permissions (policy, collection, action);

-- auth

-- Authentication (PRD AUTH-1..5, TOK-1..5). Secrets are stored only as
-- domain-separated SHA-256 hashes; TOTP secrets and OIDC client secrets are
-- encrypted with the instance key (TSUZURI_SECRET_KEY), never stored plain.

ALTER TABLE public.tsuzuri_users ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE public.tsuzuri_users
    ADD COLUMN email text CHECK (email = lower(btrim(email)) AND octet_length(email) BETWEEN 3 AND 254),
    ADD COLUMN password text CHECK (password LIKE '$argon2id$%'),
    ADD COLUMN first_name text,
    ADD COLUMN last_name text,
    ADD COLUMN title text,
    ADD COLUMN description text,
    ADD COLUMN location text,
    ADD COLUMN tags jsonb CHECK (tags IS NULL OR jsonb_typeof(tags) = 'array'),
    ADD COLUMN avatar uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    ADD COLUMN language text,
    ADD COLUMN text_direction text NOT NULL DEFAULT 'auto' CHECK (text_direction IN ('auto', 'ltr', 'rtl')),
    ADD COLUMN appearance text CHECK (appearance IS NULL OR appearance IN ('auto', 'light', 'dark')),
    ADD COLUMN theme_light text,
    ADD COLUMN theme_dark text,
    ADD COLUMN theme_light_overrides jsonb,
    ADD COLUMN theme_dark_overrides jsonb,
    ADD COLUMN email_notifications boolean NOT NULL DEFAULT true,
    -- 'default' is local email and password; otherwise an OIDC provider key
    ADD COLUMN provider text NOT NULL DEFAULT 'default',
    ADD COLUMN external_identifier text,
    ADD COLUMN auth_data jsonb,
    ADD COLUMN tfa_secret bytea, -- encrypted
    -- service accounts own tokens only and can't sign in (TOK-5)
    ADD COLUMN service boolean NOT NULL DEFAULT false,
    ADD COLUMN failed_logins integer NOT NULL DEFAULT 0 CHECK (failed_logins >= 0),
    ADD COLUMN last_access timestamptz,
    ADD COLUMN last_page text,
    ADD COLUMN created_at timestamptz NOT NULL DEFAULT clock_timestamp();
CREATE UNIQUE INDEX tsuzuri_users_email ON public.tsuzuri_users (email) WHERE email IS NOT NULL;
CREATE UNIQUE INDEX tsuzuri_users_external ON public.tsuzuri_users (provider, external_identifier) WHERE external_identifier IS NOT NULL;

-- One row per signed-in session. Cookie sessions ('session') and JSON-mode
-- refresh tokens ('refresh') both live here; refresh rotates the row.
CREATE TABLE public.tsuzuri_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('session', 'refresh')),
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    last_used_at timestamptz,
    ip inet,
    user_agent text CHECK (octet_length(user_agent) <= 512),
    CHECK (expires_at > created_at)
);
CREATE INDEX tsuzuri_sessions_user ON public.tsuzuri_sessions ("user");
CREATE INDEX tsuzuri_sessions_expiry ON public.tsuzuri_sessions (expires_at);

-- Short-lived bearer tokens issued by JSON-mode login and refresh.
CREATE TABLE public.tsuzuri_access_tokens (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    session uuid NOT NULL REFERENCES public.tsuzuri_sessions (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX tsuzuri_access_tokens_expiry ON public.tsuzuri_access_tokens (expires_at);

-- Personal access tokens (TOK-1..4): tsz_<prefix>_<secret>.
CREATE TABLE public.tsuzuri_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    note text CHECK (char_length(note) <= 500),
    prefix text NOT NULL UNIQUE CHECK (prefix ~ '^[a-z0-9]{12}$'),
    secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    surfaces text[] NOT NULL DEFAULT '{api}' CHECK (surfaces <@ ARRAY['api', 'graphql', 'realtime', 'mcp'] AND cardinality(surfaces) >= 1),
    read_only boolean NOT NULL DEFAULT true,
    collections text[] CHECK (collections IS NULL OR cardinality(collections) BETWEEN 1 AND 256),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz CHECK (expires_at IS NULL OR expires_at > created_at),
    last_used_at timestamptz,
    last_used_ip inet,
    revoked_at timestamptz,
    UNIQUE ("user", name)
);
CREATE INDEX tsuzuri_tokens_user ON public.tsuzuri_tokens ("user", created_at);

-- OIDC providers (AUTH-2).
CREATE TABLE public.tsuzuri_auth_providers (
    key text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_-]{0,31}$' AND key <> 'default'),
    driver text NOT NULL DEFAULT 'oidc' CHECK (driver IN ('oidc')),
    label text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 100),
    icon text,
    enabled boolean NOT NULL DEFAULT false,
    issuer_url text NOT NULL CHECK (issuer_url ~ '^https?://'),
    client_id text NOT NULL,
    client_secret bytea, -- encrypted
    scopes text[] NOT NULL DEFAULT '{openid,profile,email}',
    identifier_key text NOT NULL DEFAULT 'sub',
    allow_public_registration boolean NOT NULL DEFAULT false,
    default_role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE SET NULL,
    role_mapping jsonb CHECK (role_mapping IS NULL OR jsonb_typeof(role_mapping) = 'object'),
    require_verified_email boolean NOT NULL DEFAULT true,
    sort integer
);

-- In-flight OIDC sign-ins: state, nonce and PKCE verifier, used once.
CREATE TABLE public.tsuzuri_oidc_states (
    state_hash bytea PRIMARY KEY CHECK (octet_length(state_hash) = 32),
    provider text NOT NULL REFERENCES public.tsuzuri_auth_providers (key) ON DELETE CASCADE,
    nonce text NOT NULL,
    verifier text NOT NULL,
    redirect text,
    mode text NOT NULL DEFAULT 'session',
    expires_at timestamptz NOT NULL
);

-- Instance settings for authentication; a single row.
CREATE TABLE public.tsuzuri_auth_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    local_enabled boolean NOT NULL DEFAULT true,
    login_attempts integer NOT NULL DEFAULT 25 CHECK (login_attempts BETWEEN 1 AND 1000),
    password_policy text, -- regular expression new passwords must match
    token_max_days integer CHECK (token_max_days IS NULL OR token_max_days BETWEEN 1 AND 3650),
    token_allow_no_expiry boolean NOT NULL DEFAULT true
);
INSERT INTO public.tsuzuri_auth_settings DEFAULT VALUES;

-- files

-- File and folder metadata (PRD AST-1..6), Directus-compatible columns. The
-- bytes live in a storage location; rows here describe them.

ALTER TABLE public.tsuzuri_folders ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE public.tsuzuri_files ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE public.tsuzuri_files
    ADD COLUMN storage text NOT NULL DEFAULT 'local',
    ADD COLUMN filename_disk text,
    ADD COLUMN filename_download text NOT NULL DEFAULT '',
    ADD COLUMN title text,
    ADD COLUMN type text,
    ADD COLUMN uploaded_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    ADD COLUMN created_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN modified_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    ADD COLUMN modified_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN charset text,
    ADD COLUMN filesize bigint CHECK (filesize IS NULL OR filesize >= 0),
    ADD COLUMN width integer,
    ADD COLUMN height integer,
    ADD COLUMN duration integer,
    ADD COLUMN embed text,
    ADD COLUMN description text,
    ADD COLUMN location text,
    ADD COLUMN tags jsonb CHECK (tags IS NULL OR jsonb_typeof(tags) = 'array'),
    ADD COLUMN metadata jsonb,
    ADD COLUMN focal_point_x integer,
    ADD COLUMN focal_point_y integer,
    -- resumable uploads (tus): set while an upload is incomplete
    ADD COLUMN tus_id text,
    ADD COLUMN tus_data jsonb,
    ADD COLUMN uploaded_on timestamptz,
    -- sha-256 of the stored bytes, for integrity checks and dedupe
    ADD COLUMN checksum text CHECK (checksum IS NULL OR checksum ~ '^[0-9a-f]{64}$');
CREATE INDEX tsuzuri_files_folder ON public.tsuzuri_files (folder);
CREATE UNIQUE INDEX tsuzuri_files_tus ON public.tsuzuri_files (tus_id) WHERE tus_id IS NOT NULL;

-- settings

-- Project settings (PRD SET-1..4): one row. Appearance values drive the
-- studio theme; the contrast guard runs in the studio (BRAND.md §4.3).
CREATE TABLE public.tsuzuri_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    project_name text NOT NULL DEFAULT 'Tsuzuri' CHECK (char_length(project_name) BETWEEN 1 AND 100),
    project_descriptor text CHECK (project_descriptor IS NULL OR char_length(project_descriptor) <= 100),
    project_url text CHECK (project_url IS NULL OR project_url ~ '^https?://'),
    project_color text NOT NULL DEFAULT '#2F5BEA' CHECK (project_color ~ '^#[0-9A-Fa-f]{6}$'),
    project_logo uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_foreground uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_background uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_favicon uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_note text CHECK (public_note IS NULL OR char_length(public_note) <= 2000),
    powered_by boolean NOT NULL DEFAULT true,
    default_appearance text NOT NULL DEFAULT 'auto' CHECK (default_appearance IN ('auto', 'light', 'dark')),
    default_theme_light text NOT NULL DEFAULT 'tsuzuri-light',
    default_theme_dark text NOT NULL DEFAULT 'tsuzuri-dark',
    theme_light_overrides jsonb CHECK (theme_light_overrides IS NULL OR jsonb_typeof(theme_light_overrides) = 'object'),
    theme_dark_overrides jsonb CHECK (theme_dark_overrides IS NULL OR jsonb_typeof(theme_dark_overrides) = 'object'),
    -- false only after the admin confirmed the failing pairs (BRAND.md §4.3)
    contrast_guard boolean NOT NULL DEFAULT true,
    custom_css text CHECK (custom_css IS NULL OR octet_length(custom_css) <= 65536),
    default_language text NOT NULL DEFAULT 'en-US',
    modified_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    modified_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL
);
INSERT INTO public.tsuzuri_settings DEFAULT VALUES;

-- translations

-- Custom translation strings (PRD L10N-1..4): `$t:key` in collection and
-- field labels, notes, choices and display templates resolves through this
-- table for the user's language, falling back to the key.
CREATE TABLE public.tsuzuri_translations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.-]{1,128}$'),
    language text NOT NULL CHECK (language ~ '^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$'),
    value text NOT NULL
);
CREATE UNIQUE INDEX tsuzuri_translations_key ON public.tsuzuri_translations (key, language);

-- presets

-- Saved views and bookmarks (PRD CNT-7). A row without bookmark is a user's
-- automatically saved view of a collection; with bookmark it's a named view
-- for its user, a role (user null) or everyone (both null).
CREATE TABLE public.tsuzuri_presets (
    id integer GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    bookmark text CHECK (bookmark IS NULL OR char_length(bookmark) BETWEEN 1 AND 100),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE CASCADE,
    collection text NOT NULL,
    search text,
    layout text NOT NULL DEFAULT 'tabular',
    layout_query jsonb CHECK (layout_query IS NULL OR jsonb_typeof(layout_query) = 'object'),
    layout_options jsonb CHECK (layout_options IS NULL OR jsonb_typeof(layout_options) = 'object'),
    refresh_interval integer CHECK (refresh_interval IS NULL OR refresh_interval >= 5),
    filter jsonb CHECK (filter IS NULL OR jsonb_typeof(filter) = 'object'),
    icon text NOT NULL DEFAULT 'bookmark',
    color text CHECK (color IS NULL OR color ~ '^#[0-9A-Fa-f]{6}$'),
    CHECK (bookmark IS NOT NULL OR "user" IS NOT NULL)
);
-- One automatic view per user and collection.
CREATE UNIQUE INDEX tsuzuri_presets_view ON public.tsuzuri_presets ("user", collection) WHERE bookmark IS NULL;
CREATE INDEX tsuzuri_presets_collection ON public.tsuzuri_presets (collection);

-- assets

-- Asset settings (PRD AST-2, AST-4): which transforms /assets renders, the
-- named presets, which MIME types uploads accept, and the default folder.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN storage_asset_transform text NOT NULL DEFAULT 'all' CHECK (storage_asset_transform IN ('all', 'presets', 'none')),
    -- [{"key": "card", "fit": "cover", "width": 400, "height": 300, "quality": 80, "format": "webp", "withoutEnlargement": true}]
    ADD COLUMN storage_asset_presets jsonb CHECK (storage_asset_presets IS NULL OR jsonb_typeof(storage_asset_presets) = 'array'),
    -- MIME patterns such as image/* or application/pdf; NULL accepts everything
    ADD COLUMN files_mime_type_allow_list text[],
    ADD COLUMN storage_default_folder uuid REFERENCES public.tsuzuri_folders (id) ON DELETE SET NULL;

-- accountability

-- Accountability (PRD SET-9..11, EDT-5..7, AUTH-1): activity and revisions
-- written in the item's transaction, comments, shares, notifications, and
-- one-time links for password reset and invitations.

CREATE TABLE public.tsuzuri_activity (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    action text NOT NULL CHECK (action IN ('create', 'update', 'delete', 'login', 'comment', 'share')),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    timestamp timestamptz NOT NULL DEFAULT clock_timestamp(),
    ip text,
    user_agent text,
    collection text NOT NULL,
    item text NOT NULL,
    origin text
);
CREATE INDEX tsuzuri_activity_item ON public.tsuzuri_activity (collection, item, id DESC);
CREATE INDEX tsuzuri_activity_time ON public.tsuzuri_activity (timestamp DESC);

CREATE TABLE public.tsuzuri_revisions (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    activity bigint NOT NULL REFERENCES public.tsuzuri_activity (id) ON DELETE CASCADE,
    collection text NOT NULL,
    item text NOT NULL,
    data jsonb,  -- the item after the write
    delta jsonb  -- the fields this write changed
);
CREATE INDEX tsuzuri_revisions_item ON public.tsuzuri_revisions (collection, item, id DESC);

CREATE TABLE public.tsuzuri_comments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    collection text NOT NULL,
    item text NOT NULL,
    comment text NOT NULL CHECK (char_length(comment) BETWEEN 1 AND 10000),
    date_created timestamptz NOT NULL DEFAULT clock_timestamp(),
    date_updated timestamptz,
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    user_updated uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL
);
CREATE INDEX tsuzuri_comments_item ON public.tsuzuri_comments (collection, item, date_created);

CREATE TABLE public.tsuzuri_shares (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text CHECK (name IS NULL OR char_length(name) <= 200),
    collection text NOT NULL,
    item text NOT NULL,
    role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE CASCADE, -- NULL: read as the creator
    password text CHECK (password IS NULL OR password LIKE '$argon2id$%'),
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    date_created timestamptz NOT NULL DEFAULT clock_timestamp(),
    date_start timestamptz,
    date_end timestamptz,
    times_used integer NOT NULL DEFAULT 0 CHECK (times_used >= 0),
    max_uses integer CHECK (max_uses IS NULL OR max_uses > 0)
);
CREATE INDEX tsuzuri_shares_item ON public.tsuzuri_shares (collection, item);

CREATE TABLE public.tsuzuri_notifications (
    id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    timestamp timestamptz NOT NULL DEFAULT clock_timestamp(),
    status text NOT NULL DEFAULT 'inbox' CHECK (status IN ('inbox', 'archived')),
    recipient uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    sender uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    subject text NOT NULL CHECK (char_length(subject) BETWEEN 1 AND 300),
    message text,
    collection text,
    item text
);
CREATE INDEX tsuzuri_notifications_recipient ON public.tsuzuri_notifications (recipient, status, id DESC);

-- One-time links: password reset and invitation acceptance. Only a hash of
-- the token is stored.
CREATE TABLE public.tsuzuri_user_links (
    token_hash bytea PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('password_reset', 'invite')),
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX tsuzuri_user_links_user ON public.tsuzuri_user_links ("user", kind);

ALTER TABLE public.tsuzuri_settings
    ADD COLUMN activity_retention_days integer CHECK (activity_retention_days IS NULL OR activity_retention_days >= 1);

-- collaboration

-- Collaborative editing (PRD EDT-9): presence, soft field locks and live
-- form updates. On by default; an admin can switch it off for the project.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN collaborative_editing boolean NOT NULL DEFAULT true;

-- flows

-- Flows (PRD FLW-1..4): a trigger plus a graph of operations, each with a
-- resolve and a reject path. Directus-compatible columns, plus run logs and
-- a job queue so action hooks, schedules and async webhooks run once even
-- with several API instances.
CREATE TABLE public.tsuzuri_flows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    icon text,
    color text,
    description text,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    trigger text CHECK (trigger IN ('event', 'webhook', 'schedule', 'operation', 'manual')),
    accountability text DEFAULT 'all' CHECK (accountability IS NULL OR accountability IN ('all', 'activity')),
    options jsonb NOT NULL DEFAULT '{}',
    operation uuid UNIQUE,
    date_created timestamptz NOT NULL DEFAULT now(),
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    -- schedule bookkeeping: the next due time and the cron it came from
    next_run timestamptz,
    next_run_cron text
);

CREATE TABLE public.tsuzuri_operations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text,
    key text NOT NULL CHECK (key ~ '^[a-z0-9_]{1,64}$'),
    type text NOT NULL CHECK (type IN ('condition', 'exec', 'item-create', 'item-read', 'item-update', 'item-delete',
        'mail', 'notification', 'request', 'transform', 'trigger', 'sleep', 'log', 'json-web-token', 'throw-error')),
    position_x integer NOT NULL DEFAULT 0,
    position_y integer NOT NULL DEFAULT 0,
    options jsonb NOT NULL DEFAULT '{}',
    resolve uuid UNIQUE REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL,
    reject uuid UNIQUE REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    date_created timestamptz NOT NULL DEFAULT now(),
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    UNIQUE (flow, key)
);

ALTER TABLE public.tsuzuri_flows
    ADD CONSTRAINT tsuzuri_flows_operation_fkey FOREIGN KEY (operation) REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL;

-- Run logs (FLW-4). Steps hold each operation's options, result, timing and
-- error, with secrets redacted; flows with accountability 'activity' keep
-- the run row without step data.
CREATE TABLE public.tsuzuri_flow_runs (
    id bigserial PRIMARY KEY,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    status text NOT NULL CHECK (status IN ('running', 'success', 'failed')),
    trigger jsonb,
    steps jsonb NOT NULL DEFAULT '[]',
    error text,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX tsuzuri_flow_runs_flow ON public.tsuzuri_flow_runs (flow, id DESC);
CREATE INDEX tsuzuri_flow_runs_started ON public.tsuzuri_flow_runs (started_at);

CREATE TABLE public.tsuzuri_flow_jobs (
    id bigserial PRIMARY KEY,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    trigger jsonb NOT NULL,
    run_after timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0,
    locked_until timestamptz
);
CREATE INDEX tsuzuri_flow_jobs_due ON public.tsuzuri_flow_jobs (run_after);

ALTER TABLE public.tsuzuri_settings
    ADD COLUMN flow_run_retention_days integer NOT NULL DEFAULT 30 CHECK (flow_run_retention_days >= 1);

-- mcp

-- MCP server (PRD MCP-1..5, SET-7). Off until an admin turns it on.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN mcp_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_allow_deletes boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_allow_schema boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_prompts_collection text,
    ADD COLUMN mcp_system_prompt text;

-- Every tool call (MCP-5): who, with which token, what it touched.
CREATE TABLE public.tsuzuri_mcp_log (
    id bigserial PRIMARY KEY,
    timestamp timestamptz NOT NULL DEFAULT now(),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    token uuid REFERENCES public.tsuzuri_tokens (id) ON DELETE SET NULL,
    tool text NOT NULL,
    collection text,
    item text,
    status text NOT NULL CHECK (status IN ('ok', 'error', 'denied', 'limited')),
    error text,
    duration_ms integer NOT NULL DEFAULT 0
);
CREATE INDEX tsuzuri_mcp_log_time ON public.tsuzuri_mcp_log (timestamp DESC);

-- OAuth 2.1 for MCP clients (MCP-4): dynamically registered public
-- clients and one-time authorization codes (stored as hashes). Each grant
-- becomes a personal access token with the mcp surface.
CREATE TABLE public.tsuzuri_oauth_clients (
    client_id text PRIMARY KEY,
    client_name text NOT NULL CHECK (char_length(client_name) BETWEEN 1 AND 100),
    redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.tsuzuri_oauth_codes (
    code_hash bytea PRIMARY KEY,
    client_id text NOT NULL REFERENCES public.tsuzuri_oauth_clients (client_id) ON DELETE CASCADE,
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    read_only boolean NOT NULL DEFAULT true,
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);

-- ai

-- AI providers and features (PRD AI-1..3, AI-6). Keys and headers are
-- sealed with TSUZURI_SECRET_KEY and never returned by the API.
CREATE TABLE public.tsuzuri_ai_providers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 100),
    kind text NOT NULL CHECK (kind IN ('anthropic', 'openai', 'google', 'openai_compatible', 'stub')),
    base_url text,
    api_key_sealed bytea,
    headers_sealed bytea,
    models text[] NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE public.tsuzuri_settings
    ADD COLUMN ai_assistant_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_assistant_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_assistant_model text,
    ADD COLUMN ai_translation_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_translation_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_translation_model text,
    ADD COLUMN ai_translation_style text,
    ADD COLUMN ai_embeddings_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_embeddings_model text,
    ADD COLUMN ai_monthly_token_budget integer CHECK (ai_monthly_token_budget IS NULL OR ai_monthly_token_budget > 0),
    -- AI-6: collections never sent to AI providers (assistant and MCP).
    -- Off by default for the system collections that hold personal data.
    ADD COLUMN ai_blocked_collections text[] NOT NULL DEFAULT '{tsuzuri_users,tsuzuri_activity,tsuzuri_revisions,tsuzuri_comments,tsuzuri_notifications,tsuzuri_shares,tsuzuri_mcp_log,tsuzuri_flow_runs}';

-- Usage per user and feature (AI-6), for the log and monthly budgets.
CREATE TABLE public.tsuzuri_ai_usage (
    id bigserial PRIMARY KEY,
    timestamp timestamptz NOT NULL DEFAULT now(),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    feature text NOT NULL CHECK (feature IN ('assistant', 'translation')),
    provider text NOT NULL,
    model text NOT NULL,
    input_tokens integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0
);
CREATE INDEX tsuzuri_ai_usage_user_time ON public.tsuzuri_ai_usage ("user", timestamp);

-- Assistant conversations (AI-2): the turns, with each provider's own
-- content kept for replay, and the write waiting for confirmation.
CREATE TABLE public.tsuzuri_ai_conversations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    title text,
    turns jsonb NOT NULL DEFAULT '[]',
    pending jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tsuzuri_ai_conversations_user ON public.tsuzuri_ai_conversations ("user", updated_at DESC);

-- Machine translations waiting for an editor (AI-3): nothing is saved
-- to content until someone applies a draft and saves.
CREATE TABLE public.tsuzuri_ai_drafts (
    id bigserial PRIMARY KEY,
    collection text NOT NULL,
    item text NOT NULL,
    language text NOT NULL,
    data jsonb NOT NULL,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'applied', 'dismissed')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tsuzuri_ai_drafts_item ON public.tsuzuri_ai_drafts (collection, item) WHERE status = 'pending';

-- +goose Down
-- ai
DROP TABLE public.tsuzuri_ai_drafts;
DROP TABLE public.tsuzuri_ai_conversations;
DROP TABLE public.tsuzuri_ai_usage;
ALTER TABLE public.tsuzuri_settings DROP COLUMN ai_assistant_enabled, DROP COLUMN ai_assistant_provider, DROP COLUMN ai_assistant_model,
    DROP COLUMN ai_translation_enabled, DROP COLUMN ai_translation_provider, DROP COLUMN ai_translation_model, DROP COLUMN ai_translation_style,
    DROP COLUMN ai_embeddings_provider, DROP COLUMN ai_embeddings_model, DROP COLUMN ai_monthly_token_budget, DROP COLUMN ai_blocked_collections;
DROP TABLE public.tsuzuri_ai_providers;

-- mcp
DROP TABLE public.tsuzuri_oauth_codes;
DROP TABLE public.tsuzuri_oauth_clients;
DROP TABLE public.tsuzuri_mcp_log;
ALTER TABLE public.tsuzuri_settings DROP COLUMN mcp_enabled, DROP COLUMN mcp_allow_deletes, DROP COLUMN mcp_allow_schema,
    DROP COLUMN mcp_prompts_collection, DROP COLUMN mcp_system_prompt;

-- flows
ALTER TABLE public.tsuzuri_settings DROP COLUMN flow_run_retention_days;
DROP TABLE public.tsuzuri_flow_jobs;
DROP TABLE public.tsuzuri_flow_runs;
ALTER TABLE public.tsuzuri_flows DROP CONSTRAINT tsuzuri_flows_operation_fkey;
DROP TABLE public.tsuzuri_operations;
DROP TABLE public.tsuzuri_flows;

-- collaboration
ALTER TABLE public.tsuzuri_settings DROP COLUMN collaborative_editing;

-- accountability
ALTER TABLE public.tsuzuri_settings DROP COLUMN activity_retention_days;
DROP TABLE public.tsuzuri_user_links;
DROP TABLE public.tsuzuri_notifications;
DROP TABLE public.tsuzuri_shares;
DROP TABLE public.tsuzuri_comments;
DROP TABLE public.tsuzuri_revisions;
DROP TABLE public.tsuzuri_activity;

-- assets
ALTER TABLE public.tsuzuri_settings
    DROP COLUMN storage_default_folder, DROP COLUMN files_mime_type_allow_list,
    DROP COLUMN storage_asset_presets, DROP COLUMN storage_asset_transform;

-- presets
DROP TABLE public.tsuzuri_presets;

-- translations
DROP TABLE public.tsuzuri_translations;

-- settings
DROP TABLE public.tsuzuri_settings;

-- files
DROP INDEX public.tsuzuri_files_tus;
DROP INDEX public.tsuzuri_files_folder;
ALTER TABLE public.tsuzuri_files
    DROP COLUMN checksum, DROP COLUMN uploaded_on, DROP COLUMN tus_data, DROP COLUMN tus_id,
    DROP COLUMN focal_point_y, DROP COLUMN focal_point_x, DROP COLUMN metadata, DROP COLUMN tags,
    DROP COLUMN location, DROP COLUMN description, DROP COLUMN embed, DROP COLUMN duration,
    DROP COLUMN height, DROP COLUMN width, DROP COLUMN filesize, DROP COLUMN charset,
    DROP COLUMN modified_on, DROP COLUMN modified_by, DROP COLUMN created_on, DROP COLUMN uploaded_by,
    DROP COLUMN type, DROP COLUMN title, DROP COLUMN filename_download, DROP COLUMN filename_disk,
    DROP COLUMN storage;
ALTER TABLE public.tsuzuri_files ALTER COLUMN id DROP DEFAULT;
ALTER TABLE public.tsuzuri_folders ALTER COLUMN id DROP DEFAULT;

-- auth
DROP TABLE public.tsuzuri_auth_settings;
DROP TABLE public.tsuzuri_oidc_states;
DROP TABLE public.tsuzuri_auth_providers;
DROP TABLE public.tsuzuri_tokens;
DROP TABLE public.tsuzuri_access_tokens;
DROP TABLE public.tsuzuri_sessions;
DROP INDEX public.tsuzuri_users_external;
DROP INDEX public.tsuzuri_users_email;
ALTER TABLE public.tsuzuri_users
    DROP COLUMN created_at, DROP COLUMN last_page, DROP COLUMN last_access, DROP COLUMN failed_logins,
    DROP COLUMN service, DROP COLUMN tfa_secret, DROP COLUMN auth_data, DROP COLUMN external_identifier,
    DROP COLUMN provider, DROP COLUMN email_notifications, DROP COLUMN theme_dark_overrides,
    DROP COLUMN theme_light_overrides, DROP COLUMN theme_dark, DROP COLUMN theme_light, DROP COLUMN appearance,
    DROP COLUMN text_direction, DROP COLUMN language, DROP COLUMN avatar, DROP COLUMN tags, DROP COLUMN location,
    DROP COLUMN description, DROP COLUMN title, DROP COLUMN last_name, DROP COLUMN first_name, DROP COLUMN password,
    DROP COLUMN email;
ALTER TABLE public.tsuzuri_users ALTER COLUMN id DROP DEFAULT;

-- access
DROP TABLE public.tsuzuri_permissions;
DROP TABLE public.tsuzuri_access;
ALTER TABLE public.tsuzuri_users DROP COLUMN status, DROP COLUMN role;
DROP TABLE public.tsuzuri_policies;
DROP TABLE public.tsuzuri_roles;

-- metadata
DROP TABLE public.tsuzuri_files;
DROP TABLE public.tsuzuri_folders;
DROP TABLE public.tsuzuri_users;
DROP TABLE public.tsuzuri_migrations;
DROP TABLE public.tsuzuri_relations;
DROP TABLE public.tsuzuri_fields;
DROP TABLE public.tsuzuri_collections;
