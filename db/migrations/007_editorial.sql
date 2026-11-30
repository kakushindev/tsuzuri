-- +goose Up
CREATE TABLE cms.editorial_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    collection text NOT NULL CHECK (collection ~ '^[A-Za-z_][A-Za-z0-9_]{0,62}$'),
    business_id text,
    current_revision bigint NOT NULL DEFAULT 0 CHECK (current_revision >= 0),
    published_revision bigint,
    live_values jsonb,
    created_by uuid NOT NULL REFERENCES cms.accounts (id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (collection, business_id),
    CHECK (business_id IS NOT NULL OR published_revision IS NULL),
    CHECK (published_revision IS NULL OR published_revision <= current_revision)
);
CREATE TABLE cms.editorial_revisions (
    item_id uuid NOT NULL REFERENCES cms.editorial_items (id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    values jsonb NOT NULL CHECK (jsonb_typeof(values) = 'object' AND octet_length(values::text) <= 1048576),
    author_id uuid NOT NULL REFERENCES cms.accounts (id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (item_id, revision)
);
ALTER TABLE cms.editorial_items ADD CONSTRAINT editorial_published_revision
    FOREIGN KEY (id, published_revision) REFERENCES cms.editorial_revisions (item_id, revision)
    DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX editorial_items_delivery ON cms.editorial_items (collection, business_id)
    WHERE published_revision IS NOT NULL;
CREATE TABLE cms.editorial_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    item_id uuid NOT NULL REFERENCES cms.editorial_items (id),
    revision bigint,
    actor_id uuid NOT NULL REFERENCES cms.accounts (id),
    action text NOT NULL CHECK (action IN ('draft_created','draft_saved','published','unpublished')),
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE cms.outbox (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL CHECK (kind IN ('content_published','content_unpublished')),
    item_id uuid NOT NULL REFERENCES cms.editorial_items (id),
    revision bigint,
    traceparent text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    processed_at timestamptz
);
CREATE INDEX outbox_pending ON cms.outbox (created_at, id) WHERE processed_at IS NULL;

-- +goose Down
DROP TABLE cms.outbox;
DROP TABLE cms.editorial_audit;
ALTER TABLE cms.editorial_items DROP CONSTRAINT editorial_published_revision;
DROP TABLE cms.editorial_revisions;
DROP TABLE cms.editorial_items;
