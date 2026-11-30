-- +goose Up
-- v2 metadata core (PRD MOD-1..13, §5 "One schema, public"). System tables
-- live in public with the reserved tsuzuri_ prefix; every non-folder
-- collection is a real public.<collection> table and every non-alias field a
-- real column. Column and constraint facts are read from the catalog, never
-- duplicated here; these tables hold only what the catalog can't express.
-- The v1 cms.* tables stay until the steps that replace them.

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

-- +goose Down
DROP TABLE public.tsuzuri_files;
DROP TABLE public.tsuzuri_folders;
DROP TABLE public.tsuzuri_users;
DROP TABLE public.tsuzuri_migrations;
DROP TABLE public.tsuzuri_relations;
DROP TABLE public.tsuzuri_fields;
DROP TABLE public.tsuzuri_collections;
