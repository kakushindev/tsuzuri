-- +goose Up
-- Project settings (PRD SET-1..4): one row. Appearance values drive the
-- studio theme; the contrast guard runs in the studio (BRAND.md §4.3).
CREATE TABLE public.tsuzuri_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    project_name text NOT NULL DEFAULT 'Tsuzuri' CHECK (char_length(project_name) BETWEEN 1 AND 100),
    project_descriptor text CHECK (project_descriptor IS NULL OR char_length(project_descriptor) <= 100),
    project_url text CHECK (project_url IS NULL OR project_url ~ '^https?://'),
    project_color text NOT NULL DEFAULT '#2F5BEA' CHECK (project_color ~ '^#[0-9A-Fa-f]{6}$'),
    project_logo uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_foreground uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_background uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_favicon uuid REFERENCES public.tsuzuri_files (id) ON DELETE SET NULL,
    public_note text CHECK (public_note IS NULL OR char_length(public_note) <= 2000),
    powered_by boolean NOT NULL DEFAULT true,
    default_appearance text NOT NULL DEFAULT 'auto' CHECK (default_appearance IN ('auto', 'light', 'dark')),
    default_theme_light text NOT NULL DEFAULT 'tsuzuri-light',
    default_theme_dark text NOT NULL DEFAULT 'tsuzuri-dark',
    theme_light_overrides jsonb CHECK (theme_light_overrides IS NULL OR jsonb_typeof(theme_light_overrides) = 'object'),
    theme_dark_overrides jsonb CHECK (theme_dark_overrides IS NULL OR jsonb_typeof(theme_dark_overrides) = 'object'),
    -- false only after the admin confirmed the failing pairs (BRAND.md §4.3)
    contrast_guard boolean NOT NULL DEFAULT true,
    custom_css text CHECK (custom_css IS NULL OR octet_length(custom_css) <= 65536),
    default_language text NOT NULL DEFAULT 'en-US',
    modified_on timestamptz NOT NULL DEFAULT clock_timestamp(),
    modified_by uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL
);
INSERT INTO public.tsuzuri_settings DEFAULT VALUES;

-- +goose Down
DROP TABLE public.tsuzuri_settings;
