-- +goose Up
-- Flows (PRD FLW-1..4): a trigger plus a graph of operations, each with a
-- resolve and a reject path. Directus-compatible columns, plus run logs and
-- a job queue so action hooks, schedules and async webhooks run once even
-- with several API instances.
CREATE TABLE public.tsuzuri_flows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    icon text,
    color text,
    description text,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    trigger text CHECK (trigger IN ('event', 'webhook', 'schedule', 'operation', 'manual')),
    accountability text DEFAULT 'all' CHECK (accountability IS NULL OR accountability IN ('all', 'activity')),
    options jsonb NOT NULL DEFAULT '{}',
    operation uuid UNIQUE,
    date_created timestamptz NOT NULL DEFAULT now(),
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    -- schedule bookkeeping: the next due time and the cron it came from
    next_run timestamptz,
    next_run_cron text
);

CREATE TABLE public.tsuzuri_operations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text,
    key text NOT NULL CHECK (key ~ '^[a-z0-9_]{1,64}$'),
    type text NOT NULL CHECK (type IN ('condition', 'exec', 'item-create', 'item-read', 'item-update', 'item-delete',
        'mail', 'notification', 'request', 'transform', 'trigger', 'sleep', 'log', 'json-web-token', 'throw-error')),
    position_x integer NOT NULL DEFAULT 0,
    position_y integer NOT NULL DEFAULT 0,
    options jsonb NOT NULL DEFAULT '{}',
    resolve uuid UNIQUE REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL,
    reject uuid UNIQUE REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    date_created timestamptz NOT NULL DEFAULT now(),
    user_created uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    UNIQUE (flow, key)
);

ALTER TABLE public.tsuzuri_flows
    ADD CONSTRAINT tsuzuri_flows_operation_fkey FOREIGN KEY (operation) REFERENCES public.tsuzuri_operations (id) ON DELETE SET NULL;

-- Run logs (FLW-4). Steps hold each operation's options, result, timing and
-- error, with secrets redacted; flows with accountability 'activity' keep
-- the run row without step data.
CREATE TABLE public.tsuzuri_flow_runs (
    id bigserial PRIMARY KEY,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    status text NOT NULL CHECK (status IN ('running', 'success', 'failed')),
    trigger jsonb,
    steps jsonb NOT NULL DEFAULT '[]',
    error text,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE SET NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX tsuzuri_flow_runs_flow ON public.tsuzuri_flow_runs (flow, id DESC);
CREATE INDEX tsuzuri_flow_runs_started ON public.tsuzuri_flow_runs (started_at);

CREATE TABLE public.tsuzuri_flow_jobs (
    id bigserial PRIMARY KEY,
    flow uuid NOT NULL REFERENCES public.tsuzuri_flows (id) ON DELETE CASCADE,
    trigger jsonb NOT NULL,
    run_after timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0,
    locked_until timestamptz
);
CREATE INDEX tsuzuri_flow_jobs_due ON public.tsuzuri_flow_jobs (run_after);

ALTER TABLE public.tsuzuri_settings
    ADD COLUMN flow_run_retention_days integer NOT NULL DEFAULT 30 CHECK (flow_run_retention_days >= 1);

-- +goose Down
ALTER TABLE public.tsuzuri_settings DROP COLUMN flow_run_retention_days;
DROP TABLE public.tsuzuri_flow_jobs;
DROP TABLE public.tsuzuri_flow_runs;
ALTER TABLE public.tsuzuri_flows DROP CONSTRAINT tsuzuri_flows_operation_fkey;
DROP TABLE public.tsuzuri_operations;
DROP TABLE public.tsuzuri_flows;
