import { DropdownMenu } from "@kobalte/core/dropdown-menu";
import { createMemo, createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Checkbox, JSONField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { BASE, navigate } from "../lib/router.ts";
import { load as reloadSession } from "../lib/session.ts";

type Policy = { id: string; name: string; icon: string; description: string | null; admin_access: boolean; app_access: boolean; enforce_tfa: boolean; ip_access: string[] | null };
type Role = { id: string; name: string; icon: string; description: string | null; parent: string | null };
type Access = { id: string; role: string | null; user: string | null; policy: string };
type Permission = { id: number; policy: string; collection: string; action: Action; permissions: Record<string, unknown> | null;
  validation: Record<string, unknown> | null; presets: Record<string, unknown> | null; fields: string[] | null };
type Action = "create" | "read" | "update" | "delete" | "share";

const actions: Action[] = ["create", "read", "update", "delete", "share"];
const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const actionLabel = (a: Action) => ({ create: t("Create"), read: t("Read"), update: t("Update"), delete: t("Delete"), share: t("Share") })[a];

/** Access policies and roles (ACL-1..4). */
export function Policies() {
  const [policies, setPolicies] = createSignal<Policy[] | undefined>();
  const [roles, setRoles] = createSignal<Role[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const [create, setCreate] = createSignal<"policy" | "role" | undefined>();
  const [name, setName] = createSignal("");

  async function load() {
    try {
      const [p, r] = await Promise.all([
        get<Policy[]>("/policies", { sort: "name", limit: 500 }),
        get<Role[]>("/roles", { sort: "name", limit: 500 }),
      ]);
      setPolicies(p);
      setRoles(r);
    } catch (e) {
      setError(errorText(e));
    }
  }
  onSettled(() => { void load(); });

  async function save() {
    if (!name().trim()) return;
    try {
      const created = await request<{ id: string }>(create() === "policy" ? "/policies" : "/roles", { method: "POST", body: { name: name().trim(), ...(create() === "policy" ? { app_access: true } : {}) } });
      const kind = create();
      setCreate(undefined);
      setName("");
      if (kind === "policy") navigate(`${BASE}/settings/policies/${created.data.id}`);
      else await load();
    } catch (e) {
      setError(errorText(e));
    }
  }

  return (
    <div class="grid gap-10 max-w-[1000px]">
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <section class="grid gap-4" aria-labelledby="pol-title">
        <div class="flex items-center gap-3"><h2 id="pol-title" class="text-base font-semibold flex-1">{t("Policies")}</h2>
          <button type="button" class="btn btn-primary" onClick={() => setCreate("policy")}><Icon name="add" />{t("Create policy")}</button></div>
        <Show when={policies()} fallback={<p aria-busy="true">{t("Loading…")}</p>}>
          <ul class="list-none m-0 p-0 grid gap-2">
            <For each={policies()}>
              {p => (
                <li class="card flex items-center gap-3 min-h-[52px] px-3">
                  <Icon name={p.icon} class="text-primary-text" />
                  <a class="flex-1 font-semibold text-fg-accent" href={`${BASE}/settings/policies/${p.id}`}>{p.name}</a>
                  <Show when={p.admin_access}><span class="text-xs font-semibold">{t("Admin access")}</span></Show>
                  <Show when={p.app_access && !p.admin_access}><span class="text-xs">{t("App access")}</span></Show>
                </li>
              )}
            </For>
          </ul>
        </Show>
      </section>
      <section class="grid gap-4" aria-labelledby="role-title">
        <div class="flex items-center gap-3"><h2 id="role-title" class="text-base font-semibold flex-1">{t("Roles")}</h2>
          <button type="button" class="btn btn-outline" onClick={() => setCreate("role")}><Icon name="add" />{t("Create role")}</button></div>
        <Show when={roles().length} fallback={<EmptyState icon="supervised_user_circle" title={t("No roles yet")} />}>
          <ul class="list-none m-0 p-0 grid gap-2">
            <For each={roles()}>{r => <RoleRow role={r} roles={roles()} policies={policies() ?? []} onChange={load} />}</For>
          </ul>
        </Show>
      </section>
      <Drawer open={create() !== undefined} onOpenChange={o => { if (!o) setCreate(undefined); }} width="min(560px, 100vw)"
        title={create() === "policy" ? t("Create policy") : t("Create role")} onConfirm={() => void save()}>
        <TextField label={t("Name")} required value={name()} onInput={setName} autofocus />
      </Drawer>
    </div>
  );
}

function RoleRow(props: { role: Role; roles: Role[]; policies: Policy[]; onChange: () => void }) {
  const [links, setLinks] = createSignal<Access[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const load = () => get<Access[]>("/access", { filter: JSON.stringify({ role: { _eq: props.role.id } }), limit: 500 }).then(setLinks, e => setError(errorText(e)));
  onSettled(() => { void load(); });
  const attached = (p: Policy) => links().find(l => l.policy === p.id);
  async function toggle(p: Policy, on: boolean) {
    try {
      const l = attached(p);
      if (on && !l) await request("/access", { method: "POST", body: { role: props.role.id, policy: p.id } });
      if (!on && l) await request(`/access/${l.id}`, { method: "DELETE" });
      await load();
      void reloadSession({ quiet: true });
    } catch (e) {
      setError(errorText(e));
    }
  }
  return (
    <li class="card grid gap-2 p-3">
      <div class="flex items-center gap-3"><Icon name={props.role.icon} class="text-primary-text" /><strong class="text-fg-accent flex-1">{props.role.name}</strong></div>
      <Show when={error()}>{m => <span class="field-error">{m()}</span>}</Show>
      <fieldset class="border-0 p-0 m-0 flex flex-wrap gap-x-6">
        <legend class="sr-only">{t("Policies for {role}", { role: props.role.name })}</legend>
        <For each={props.policies}>{p => <Checkbox label={p.name} checked={!!attached(p)} onChange={v => void toggle(p, v)} />}</For>
      </fieldset>
    </li>
  );
}

type Level = "all" | "custom" | "none";

/** One policy: settings and the permission matrix (BRAND.md §7). */
export function PolicyPage(props: { id: string }) {
  const [policy, setPolicy] = createSignal<Policy | undefined>();
  const [perms, setPerms] = createSignal<Permission[]>([]);
  const [collections, setCollections] = createSignal<string[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const [saved, setSaved] = createSignal(false);
  const [custom, setCustom] = createSignal<{ collection: string; action: Action } | undefined>();
  const [confirm, setConfirm] = createSignal(false);

  async function load() {
    try {
      const [p, list, cols] = await Promise.all([
        get<Policy>(`/policies/${props.id}`),
        get<Permission[]>("/permissions", { filter: JSON.stringify({ policy: { _eq: props.id } }), limit: 5000 }),
        get<Array<{ collection: string; schema: unknown }>>("/collections"),
      ]);
      setPolicy(p);
      setPerms(list);
      setCollections(cols.filter(c => c.schema !== null).map(c => c.collection).sort((a, b) => Number(a.startsWith("tsuzuri_")) - Number(b.startsWith("tsuzuri_")) || a.localeCompare(b)));
    } catch (e) {
      setError(errorText(e));
    }
  }
  onSettled(() => { void load(); });

  const level = (collection: string, action: Action): Level => {
    const p = perms().find(x => x.collection === collection && x.action === action);
    if (!p) return "none";
    const allFields = !p.fields || p.fields.includes("*");
    const noRule = !p.permissions || Object.keys(p.permissions).length === 0;
    return allFields && noRule && !p.validation && !p.presets ? "all" : "custom";
  };

  async function setLevel(collection: string, action: Action, to: Level) {
    setError(undefined);
    try {
      const existing = perms().find(x => x.collection === collection && x.action === action);
      if (to === "none" && existing) await request(`/permissions/${existing.id}`, { method: "DELETE" });
      if (to === "all") {
        const body = { permissions: null, validation: null, presets: null, fields: ["*"] };
        if (existing) await request(`/permissions/${existing.id}`, { method: "PATCH", body });
        else await request("/permissions", { method: "POST", body: { policy: props.id, collection, action, ...body } });
      }
      if (to === "custom" && !existing) await request("/permissions", { method: "POST", body: { policy: props.id, collection, action, fields: ["*"] } });
      await load();
      if (to === "custom") setCustom({ collection, action });
    } catch (e) {
      setError(errorText(e));
    }
  }

  async function saveSettings() {
    const p = policy();
    if (!p) return;
    try {
      setPolicy(await request<Policy>(`/policies/${p.id}`, { method: "PATCH", body: {
        name: p.name, icon: p.icon, description: p.description, admin_access: p.admin_access, app_access: p.app_access,
        enforce_tfa: p.enforce_tfa, ip_access: p.ip_access?.length ? p.ip_access : null,
      } }).then(r => r.data));
      setSaved(true);
      void reloadSession({ quiet: true });
    } catch (e) {
      setError(errorText(e));
    }
  }

  const edit = <K extends keyof Policy>(k: K, v: Policy[K]) => { setSaved(false); setPolicy(p => (p ? { ...p, [k]: v } : p)); };
  const chipLabel = (c: string, a: Action, l: Level) => t("{action} on {collection}: {level}", { action: actionLabel(a), collection: c,
    level: l === "all" ? t("full access") : l === "custom" ? t("custom access") : t("no access") });

  return (
    <Show when={policy()} fallback={<Show when={error()} fallback={<p aria-busy="true">{t("Loading…")}</p>}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>}>
      {p => (
        <div class="grid gap-10 max-w-[1000px]">
          <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <section class="grid gap-6" aria-label={t("Policy settings")}>
            <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
              <TextField label={t("Name")} value={p().name} onInput={v => edit("name", v)} />
              <TextField label={t("Icon")} mono value={p().icon} onInput={v => edit("icon", v)} />
              <TextField class="md:col-span-2" label={t("Description")} value={p().description} onInput={v => edit("description", v || null)} />
              <TextField class="md:col-span-2" mono label={t("IP allow-list")} value={(p().ip_access ?? []).join(", ")}
                onInput={v => edit("ip_access", v.split(",").map(s => s.trim()).filter(Boolean))} hint={t("Comma-separated addresses or CIDR ranges. Empty allows every address.")} />
              <div class="md:col-span-2 grid md:grid-cols-3 gap-x-8">
                <Checkbox label={t("Admin access")} hint={t("Bypasses every permission.")} checked={p().admin_access} onChange={v => edit("admin_access", v)} />
                <Checkbox label={t("App access")} hint={t("Can sign in to the studio.")} checked={p().app_access} onChange={v => edit("app_access", v)} />
                <Checkbox label={t("Require two-factor")} checked={p().enforce_tfa} onChange={v => edit("enforce_tfa", v)} />
              </div>
            </div>
            <div class="flex items-center gap-4">
              <button type="button" class="btn btn-primary" onClick={() => void saveSettings()}>{t("Save")}</button>
              <div role="status" aria-live="polite"><Show when={saved()}><span class="text-success flex items-center gap-1"><Icon name="check_circle" />{t("Saved.")}</span></Show></div>
              <span class="flex-1" />
              <button type="button" class="btn btn-danger" onClick={() => setConfirm(true)}><Icon name="delete" />{t("Delete policy")}</button>
            </div>
          </section>

          <section class="grid gap-4" aria-labelledby="perm-title">
            <h2 id="perm-title" class="text-base font-semibold">{t("Permissions")}</h2>
            <Show when={p().admin_access} fallback={
              <div class="overflow-x-auto card">
                <table class="w-full border-collapse">
                  <caption class="sr-only">{t("Permissions by collection and action")}</caption>
                  <thead><tr class="border-b border-line">
                    <th scope="col" class="text-start p-3 text-fg-accent">{t("Collection")}</th>
                    <For each={actions}>{a => <th scope="col" class="p-3 text-fg-accent">{actionLabel(a)}</th>}</For>
                  </tr></thead>
                  <tbody>
                    <For each={collections()}>
                      {c => (
                        <tr class="border-b border-line-subdued">
                          <th scope="row" class="text-start p-3 font-normal"><code>{c}</code></th>
                          <For each={actions}>
                            {a => {
                              const l = () => level(c, a);
                              return (
                                <td class="p-2 text-center">
                                  <DropdownMenu>
                                    <DropdownMenu.Trigger class="perm-chip" data-level={l()} aria-label={chipLabel(c, a, l())}>
                                      <Icon name={l() === "all" ? "check" : l() === "custom" ? "rule" : "block"} size={18} />
                                    </DropdownMenu.Trigger>
                                    <DropdownMenu.Portal>
                                      <DropdownMenu.Content class="popover">
                                        <DropdownMenu.Item class="menu-item" onSelect={() => void setLevel(c, a, "all")}><Icon name="check" />{t("All access")}</DropdownMenu.Item>
                                        <DropdownMenu.Item class="menu-item" onSelect={() => void setLevel(c, a, "none")}><Icon name="block" />{t("No access")}</DropdownMenu.Item>
                                        <DropdownMenu.Item class="menu-item" onSelect={() => void setLevel(c, a, "custom")}><Icon name="rule" />{t("Use custom")}</DropdownMenu.Item>
                                      </DropdownMenu.Content>
                                    </DropdownMenu.Portal>
                                  </DropdownMenu>
                                </td>
                              );
                            }}
                          </For>
                        </tr>
                      )}
                    </For>
                  </tbody>
                </table>
              </div>
            }>
              <Notice>{t("This policy has admin access: it can do everything, so permissions don't apply.")}</Notice>
            </Show>
          </section>
          <Show when={custom() && perms().find(x => x.collection === custom()!.collection && x.action === custom()!.action)} keyed>
            {perm => <CustomPermission permission={perm}
              onClose={() => setCustom(undefined)} onSaved={() => { setCustom(undefined); void load(); }} />}
          </Show>
          <Confirm open={confirm()} onOpenChange={setConfirm} title={t("Delete {name}?", { name: p().name })}
            body={t("Roles and users lose what this policy grants. This can't be undone.")} action={t("Delete policy")}
            onConfirm={() => { setConfirm(false); void request(`/policies/${p().id}`, { method: "DELETE" }).then(() => navigate(`${BASE}/settings/policies`), e => setError(errorText(e))); }} />
        </div>
      )}
    </Show>
  );
}

function CustomPermission(props: { permission: Permission; onClose: () => void; onSaved: () => void }) {
  const p = props.permission;
  const [rule, setRule] = createSignal<unknown>(p.permissions);
  const [validation, setValidation] = createSignal<unknown>(p.validation);
  const [presets, setPresets] = createSignal<unknown>(p.presets);
  const [fields, setFields] = createSignal((p.fields ?? ["*"]).join(", "));
  const [error, setError] = createSignal<string | undefined>();
  const write = createMemo(() => p.action === "create" || p.action === "update");
  async function save() {
    try {
      await request(`/permissions/${p.id}`, { method: "PATCH", body: {
        permissions: rule() ?? null, validation: write() ? validation() ?? null : null, presets: write() ? presets() ?? null : null,
        fields: fields().split(",").map(s => s.trim()).filter(Boolean),
      } });
      props.onSaved();
    } catch (e) {
      setError(errorText(e));
    }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("{action} on {collection}", { action: actionLabel(p.action), collection: p.collection })}
      crumb={t("Custom permission")} onConfirm={() => void save()}>
      <div class="grid gap-6 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <JSONField label={t("Item rule")} value={rule()} onChange={(v, ok) => { if (ok) setRule(v); }}
          hint={t("A filter the items must match; empty means every item. Example: {example}", { example: '{"user_created": {"_eq": "$CURRENT_USER"}}' })} />
        <TextField label={t("Fields")} mono value={fields()} onInput={setFields} hint={t("Comma-separated field keys; * means every field.")} />
        <Show when={write()}>
          <JSONField label={t("Validation")} value={validation()} onChange={(v, ok) => { if (ok) setValidation(v); }} hint={t("A filter the submitted values must match.")} />
          <JSONField label={t("Presets")} value={presets()} onChange={(v, ok) => { if (ok) setPresets(v); }} hint={t("Default values applied to submitted items.")} />
        </Show>
      </div>
    </Drawer>
  );
}
