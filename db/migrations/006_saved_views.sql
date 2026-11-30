-- +goose Up
-- Saved list queries per account and collection. The collection is not a
-- foreign key: a view outlives its enrollment and is reported as invalid.
-- Queries are revalidated against the owner's current grants on every read.
CREATE TABLE cms.saved_views (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES cms.accounts (id),
    collection text NOT NULL CHECK (collection ~ '^[A-Za-z_][A-Za-z0-9_]{0,62}$'),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    query jsonb NOT NULL CHECK (jsonb_typeof(query) = 'object' AND octet_length(query::text) <= 32768),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (account_id, collection, name)
);
CREATE INDEX saved_views_page ON cms.saved_views (account_id, collection, created_at, id);

-- +goose Down
DROP TABLE cms.saved_views;
