-- +goose Up
-- Collaborative editing (PRD EDT-9): presence, soft field locks and live
-- form updates. On by default; an admin can switch it off for the project.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN collaborative_editing boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE public.tsuzuri_settings DROP COLUMN collaborative_editing;
