-- +goose Up
-- Single-row secret for content cursors. Three version-4 UUIDs supply 366
-- random bits (48 bytes); the runtime role only needs SELECT.
CREATE TABLE cms.content_keys (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    cursor_key bytea NOT NULL CHECK (octet_length(cursor_key) >= 32)
);
INSERT INTO cms.content_keys (cursor_key) VALUES (decode(replace(
    gen_random_uuid()::text || gen_random_uuid()::text || gen_random_uuid()::text, '-', ''), 'hex'));

-- +goose Down
DROP TABLE cms.content_keys;
