-- +goose Up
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

-- +goose Down
DROP TABLE public.tsuzuri_translations;
