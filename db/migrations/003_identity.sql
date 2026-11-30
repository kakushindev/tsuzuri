-- +goose Up
CREATE TABLE cms.accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email text NOT NULL UNIQUE CHECK (email = lower(btrim(email)) AND octet_length(email) BETWEEN 3 AND 254),
    role text NOT NULL CHECK (role IN ('editor', 'publisher', 'admin')),
    password_hash text NOT NULL CHECK (password_hash LIKE '$argon2id$%'),
    disabled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX accounts_page ON cms.accounts (created_at, id);

-- Rows exist only while valid; logout, revocation and disable delete them.
CREATE TABLE cms.sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES cms.accounts (id),
    secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at)
);
CREATE INDEX sessions_account ON cms.sessions (account_id);

CREATE TABLE cms.read_tokens (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES cms.accounts (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    collections text[] CHECK (collections IS NULL OR cardinality(collections) BETWEEN 1 AND 128),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz CHECK (expires_at > created_at)
);
CREATE INDEX read_tokens_page ON cms.read_tokens (account_id, created_at, id);

-- Keyed by a hash of the normalized email so unknown addresses are not stored.
CREATE TABLE cms.login_throttle (
    email_hash bytea PRIMARY KEY CHECK (octet_length(email_hash) = 32),
    attempts integer NOT NULL CHECK (attempts > 0),
    window_start timestamptz NOT NULL
);
CREATE INDEX login_throttle_window ON cms.login_throttle (window_start);

CREATE TABLE cms.identity_audit (
    revision bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    action text NOT NULL CHECK (action IN ('bootstrap', 'account_create', 'role_change',
        'account_disable', 'account_enable', 'token_create', 'token_revoke')),
    actor_account_id uuid REFERENCES cms.accounts (id),
    account_id uuid NOT NULL REFERENCES cms.accounts (id),
    token_id uuid,
    actor text NOT NULL DEFAULT session_user,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    details jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(details) = 'object')
);

-- +goose Down
DROP TABLE cms.identity_audit;
DROP TABLE cms.login_throttle;
DROP TABLE cms.read_tokens;
DROP TABLE cms.sessions;
DROP TABLE cms.accounts;
