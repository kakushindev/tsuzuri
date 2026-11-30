-- +goose Up
-- Asset settings (PRD AST-2, AST-4): which transforms /assets renders, the
-- named presets, which MIME types uploads accept, and the default folder.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN storage_asset_transform text NOT NULL DEFAULT 'all' CHECK (storage_asset_transform IN ('all', 'presets', 'none')),
    -- [{"key": "card", "fit": "cover", "width": 400, "height": 300, "quality": 80, "format": "webp", "withoutEnlargement": true}]
    ADD COLUMN storage_asset_presets jsonb CHECK (storage_asset_presets IS NULL OR jsonb_typeof(storage_asset_presets) = 'array'),
    -- MIME patterns such as image/* or application/pdf; NULL accepts everything
    ADD COLUMN files_mime_type_allow_list text[],
    ADD COLUMN storage_default_folder uuid REFERENCES public.tsuzuri_folders (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE public.tsuzuri_settings
    DROP COLUMN storage_default_folder, DROP COLUMN files_mime_type_allow_list,
    DROP COLUMN storage_asset_presets, DROP COLUMN storage_asset_transform;
