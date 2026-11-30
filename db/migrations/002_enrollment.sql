-- +goose Up
CREATE TABLE cms.enrollment_audit (
    revision bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    action text NOT NULL CHECK (action IN ('apply', 'remove')),
    actor text NOT NULL DEFAULT session_user,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    configuration jsonb NOT NULL,
    fingerprint text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$')
);
CREATE TABLE cms.enrollments (
    name text PRIMARY KEY,
    revision bigint NOT NULL REFERENCES cms.enrollment_audit (revision),
    configuration jsonb NOT NULL CHECK (jsonb_typeof(configuration) = 'object'
        AND configuration ?& ARRAY['name','schema','table','fields']
        AND name = configuration->>'name' AND octet_length(configuration::text) <= 131072),
    fingerprint text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$')
);
CREATE UNIQUE INDEX enrollments_source ON cms.enrollments
    ((configuration->>'schema'), (configuration->>'table'));

-- +goose Down
DROP TABLE cms.enrollments;
DROP TABLE cms.enrollment_audit;
