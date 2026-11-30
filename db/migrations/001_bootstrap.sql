-- +goose Up
CREATE SCHEMA cms;

-- +goose Down
-- RESTRICT prevents rollback from deleting unrelated or later objects.
DROP SCHEMA cms RESTRICT;
