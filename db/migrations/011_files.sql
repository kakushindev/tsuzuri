-- +goose Up
-- File and folder metadata (PRD AST-1..6), Directus-compatible columns. The
-- bytes live in a storage location; rows here describe them.

ALTER TABLE public.tsuzuri_folders ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE public.tsuzuri_files ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE public.tsuzuri_files
    ADD COLUMN storage text NOT NULL DEFAULT 'local',
    ADD COLUMN filename_disk text,
    ADD COLUMN filename_download text NOT NULL DEFAULT '',
    ADD COLUMN title text,
    ADD COLUMN type text,
    ADD COLUMN uploaded_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    ADD COLUMN created_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN modified_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    ADD COLUMN modified_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN charset text,
    ADD COLUMN filesize bigint CHECK (filesize IS NULL OR filesize >= 0),
    ADD COLUMN width integer,
    ADD COLUMN height integer,
    ADD COLUMN duration integer,
    ADD COLUMN embed text,
    ADD COLUMN description text,
    ADD COLUMN location text,
    ADD COLUMN tags jsonb CHECK (tags IS NULL OR jsonb_typeof(tags) = 'array'),
    ADD COLUMN metadata jsonb,
    ADD COLUMN focal_point_x integer,
    ADD COLUMN focal_point_y integer,
    -- resumable uploads (tus): set while an upload is incomplete
    ADD COLUMN tus_id text,
    ADD COLUMN tus_data jsonb,
    ADD COLUMN uploaded_on timestamptz,
    -- sha-256 of the stored bytes, for integrity checks and dedupe
    ADD COLUMN checksum text CHECK (checksum IS NULL OR checksum ~ '^[0-9a-f]{64}$');
CREATE INDEX tsuzuri_files_folder ON public.tsuzuri_files (folder);
CREATE UNIQUE INDEX tsuzuri_files_tus ON public.tsuzuri_files (tus_id) WHERE tus_id IS NOT NULL;

-- +goose Down
DROP INDEX public.tsuzuri_files_tus;
DROP INDEX public.tsuzuri_files_folder;
ALTER TABLE public.tsuzuri_files
    DROP COLUMN checksum, DROP COLUMN uploaded_on, DROP COLUMN tus_data, DROP COLUMN tus_id,
    DROP COLUMN focal_point_y, DROP COLUMN focal_point_x, DROP COLUMN metadata, DROP COLUMN tags,
    DROP COLUMN location, DROP COLUMN description, DROP COLUMN embed, DROP COLUMN duration,
    DROP COLUMN height, DROP COLUMN width, DROP COLUMN filesize, DROP COLUMN charset,
    DROP COLUMN modified_on, DROP COLUMN modified_by, DROP COLUMN created_on, DROP COLUMN uploaded_by,
    DROP COLUMN type, DROP COLUMN title, DROP COLUMN filename_download, DROP COLUMN filename_disk,
    DROP COLUMN storage;
ALTER TABLE public.tsuzuri_files ALTER COLUMN id DROP DEFAULT;
ALTER TABLE public.tsuzuri_folders ALTER COLUMN id DROP DEFAULT;
