-- +goose Up
-- MCP server (PRD MCP-1..5, SET-7). Off until an admin turns it on.
ALTER TABLE public.tsuzuri_settings
    ADD COLUMN mcp_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_allow_deletes boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_allow_schema boolean NOT NULL DEFAULT false,
    ADD COLUMN mcp_prompts_collection text,
    ADD COLUMN mcp_system_prompt text;

-- Every tool call (MCP-5): who, with which token, what it touched.
CREATE TABLE public.tsuzuri_mcp_log (
    id bigserial PRIMARY KEY,
    timestamp timestamptz NOT NULL DEFAULT now(),
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    token uuid REFERENCES public.tsuzuri_tokens (id) ON DELETE SET NULL,
    tool text NOT NULL,
    collection text,
    item text,
    status text NOT NULL CHECK (status IN ('ok', 'error', 'denied', 'limited')),
    error text,
    duration_ms integer NOT NULL DEFAULT 0
);
CREATE INDEX tsuzuri_mcp_log_time ON public.tsuzuri_mcp_log (timestamp DESC);

-- OAuth 2.1 for MCP clients (MCP-4): dynamically registered public
-- clients and one-time authorization codes (stored as hashes). Each grant
-- becomes a personal access token with the mcp surface.
CREATE TABLE public.tsuzuri_oauth_clients (
    client_id text PRIMARY KEY,
    client_name text NOT NULL CHECK (char_length(client_name) BETWEEN 1 AND 100),
    redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE public.tsuzuri_oauth_codes (
    code_hash bytea PRIMARY KEY,
    client_id text NOT NULL REFERENCES public.tsuzuri_oauth_clients (client_id) ON DELETE CASCADE,
    "user" uuid NOT NULL REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    read_only boolean NOT NULL DEFAULT true,
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);

-- +goose Down
DROP TABLE public.tsuzuri_oauth_codes;
DROP TABLE public.tsuzuri_oauth_clients;
DROP TABLE public.tsuzuri_mcp_log;
ALTER TABLE public.tsuzuri_settings DROP COLUMN mcp_enabled, DROP COLUMN mcp_allow_deletes, DROP COLUMN mcp_allow_schema,
    DROP COLUMN mcp_prompts_collection, DROP COLUMN mcp_system_prompt;
