-- +goose Up
-- v2 authentication (PRD AUTH-1..5, TOK-1..5). Secrets are stored only as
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

-- +goose Down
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
