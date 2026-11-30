-- +goose Up
-- AI providers and features (PRD AI-1..3, AI-6). Keys and headers are
-- sealed with TSUZURI_SECRET_KEY and never returned by the API.
CREATE TABLE public.tsuzuri_ai_providers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE CHECK (char_length(name) BETWEEN 1 AND 100),
    kind text NOT NULL CHECK (kind IN ('anthropic', 'openai', 'google', 'openai_compatible', 'stub')),
    base_url text,
    api_key_sealed bytea,
    headers_sealed bytea,
    models text[] NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE public.tsuzuri_settings
    ADD COLUMN ai_assistant_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_assistant_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_assistant_model text,
    ADD COLUMN ai_translation_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_translation_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_translation_model text,
    ADD COLUMN ai_translation_style text,
    ADD COLUMN ai_embeddings_provider uuid REFERENCES public.tsuzuri_ai_providers (id) ON DELETE SET NULL,
    ADD COLUMN ai_embeddings_model text,
    ADD COLUMN ai_monthly_token_budget integer CHECK (ai_monthly_token_budget IS NULL OR ai_monthly_token_budget > 0),
    -- AI-6: collections never sent to AI providers (assistant and MCP).
    -- Off by default for the system collections that hold personal data.
    ADD COLUMN ai_blocked_collections text[] NOT NULL DEFAULT '{tsuzuri_users,tsuzuri_activity,tsuzuri_revisions,tsuzuri_comments,tsuzuri_notifications,tsuzuri_shares,tsuzuri_mcp_log,tsuzuri_flow_runs}';

-- Usage per user and feature (AI-6), for the log and monthly budgets.
CREATE TABLE public.tsuzuri_ai_usage (
    id bigserial PRIMARY KEY,
    timestamp timestamptz NOT NULL DEFAULT now(),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    feature text NOT NULL CHECK (feature IN ('assistant', 'translation')),
    provider text NOT NULL,
    model text NOT NULL,
    input_tokens integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0
);
CREATE INDEX tsuzuri_ai_usage_user_time ON public.tsuzuri_ai_usage ("user", timestamp);

-- Assistant conversations (AI-2): the turns, with each provider's own
-- content kept for replay, and the write waiting for confirmation.
CREATE TABLE public.tsuzuri_ai_conversations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    title text,
    turns jsonb NOT NULL DEFAULT '[]',
    pending jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tsuzuri_ai_conversations_user ON public.tsuzuri_ai_conversations ("user", updated_at DESC);

-- Machine translations waiting for an editor (AI-3): nothing is saved
-- to content until someone applies a draft and saves.
CREATE TABLE public.tsuzuri_ai_drafts (
    id bigserial PRIMARY KEY,
    collection text NOT NULL,
    item text NOT NULL,
    language text NOT NULL,
    data jsonb NOT NULL,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'applied', 'dismissed')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tsuzuri_ai_drafts_item ON public.tsuzuri_ai_drafts (collection, item) WHERE status = 'pending';

-- +goose Down
DROP TABLE public.tsuzuri_ai_drafts;
DROP TABLE public.tsuzuri_ai_conversations;
DROP TABLE public.tsuzuri_ai_usage;
ALTER TABLE public.tsuzuri_settings DROP COLUMN ai_assistant_enabled, DROP COLUMN ai_assistant_provider, DROP COLUMN ai_assistant_model,
    DROP COLUMN ai_translation_enabled, DROP COLUMN ai_translation_provider, DROP COLUMN ai_translation_model, DROP COLUMN ai_translation_style,
    DROP COLUMN ai_embeddings_provider, DROP COLUMN ai_embeddings_model, DROP COLUMN ai_monthly_token_budget, DROP COLUMN ai_blocked_collections;
DROP TABLE public.tsuzuri_ai_providers;
