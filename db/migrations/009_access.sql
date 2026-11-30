-- +goose Up
-- v2 access control (PRD ACL-1..5): nested roles, composable policies,
-- per-collection permissions. Columns mirror Directus 11 (directus_roles,
-- directus_policies, directus_access, directus_permissions) so Harbor Commons's
-- access configuration imports unchanged.

CREATE TABLE public.tsuzuri_roles (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    icon text NOT NULL DEFAULT 'supervised_user_circle',
    description text,
    -- children inherit their parents' policies
    parent uuid REFERENCES public.tsuzuri_roles (id) ON DELETE SET NULL CHECK (parent IS DISTINCT FROM id)
);

CREATE TABLE public.tsuzuri_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    icon text NOT NULL DEFAULT 'badge',
    description text,
    -- CIDR allow-list; NULL allows every address
    ip_access text[],
    enforce_tfa boolean NOT NULL DEFAULT false,
    -- admin_access bypasses permissions; app_access allows studio sign-in
    admin_access boolean NOT NULL DEFAULT false,
    app_access boolean NOT NULL DEFAULT false
);

-- Users get their role and status now; the remaining profile and credential
-- columns arrive with authentication (step 7).
ALTER TABLE public.tsuzuri_users
    ADD COLUMN role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE SET NULL,
    ADD COLUMN status text NOT NULL DEFAULT 'active'
        CHECK (status IN ('draft', 'invited', 'unverified', 'active', 'suspended', 'archived'));

-- Attaches a policy to a role, to a user, or (both NULL) to the public:
-- unauthenticated callers.
CREATE TABLE public.tsuzuri_access (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    role uuid REFERENCES public.tsuzuri_roles (id) ON DELETE CASCADE,
    "user" uuid REFERENCES public.tsuzuri_users (id) ON DELETE CASCADE,
    policy uuid NOT NULL REFERENCES public.tsuzuri_policies (id) ON DELETE CASCADE,
    sort integer,
    CHECK (role IS NULL OR "user" IS NULL)
);
CREATE INDEX tsuzuri_access_role ON public.tsuzuri_access (role);
CREATE INDEX tsuzuri_access_user ON public.tsuzuri_access ("user");
CREATE UNIQUE INDEX tsuzuri_access_public ON public.tsuzuri_access (policy) WHERE role IS NULL AND "user" IS NULL;

CREATE TABLE public.tsuzuri_permissions (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy uuid NOT NULL REFERENCES public.tsuzuri_policies (id) ON DELETE CASCADE,
    collection text NOT NULL,
    action text NOT NULL CHECK (action IN ('create', 'read', 'update', 'delete', 'share')),
    -- item rule: a filter rows must match (NULL or {} = every row)
    permissions jsonb CHECK (permissions IS NULL OR jsonb_typeof(permissions) = 'object'),
    -- payload rule for create/update
    validation jsonb CHECK (validation IS NULL OR jsonb_typeof(validation) = 'object'),
    -- values forced on create/update
    presets jsonb CHECK (presets IS NULL OR jsonb_typeof(presets) = 'object'),
    -- allowed fields; '*' means all
    fields text[]
);
CREATE INDEX tsuzuri_permissions_policy ON public.tsuzuri_permissions (policy, collection, action);

-- +goose Down
DROP TABLE public.tsuzuri_permissions;
DROP TABLE public.tsuzuri_access;
ALTER TABLE public.tsuzuri_users DROP COLUMN status, DROP COLUMN role;
DROP TABLE public.tsuzuri_policies;
DROP TABLE public.tsuzuri_roles;
