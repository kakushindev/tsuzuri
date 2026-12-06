import { createEffect, createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice, Loading } from "../components/Notice.tsx";
import { HeaderActions } from "../components/HeaderActions.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { BASE, location } from "../lib/router.ts";
import { state, tx } from "../lib/session.ts";

/** The directory's current group: ?role=<id|none> or ?policy=<id>. */
function group(): { role?: string; policy?: string } {
  const q = new URL(location(), "http://x").searchParams;
  return { role: q.get("role") ?? undefined, policy: q.get("policy") ?? undefined };
}

function groupFilter(): string | undefined {
  const g = group();
  if (g.role === "none") return JSON.stringify({ role: { _null: true } });
  if (g.role) return JSON.stringify({ role: { _eq: g.role } });
  if (g.policy) return JSON.stringify({ _or: [{ policies: { policy: { _eq: g.policy } } }, { role: { policies: { policy: { _eq: g.policy } } } }] });
  return undefined;
}

type NamedGroup = { id: string; name: string; icon: string | null };

/** User directory navigation: everyone, then roles and policies. */
export function UsersNav() {
  const [roles, setRoles] = createSignal<NamedGroup[]>([]);
  const [policies, setPolicies] = createSignal<NamedGroup[]>([]);
  const [counts, setCounts] = createSignal<Record<string, number>>({});
  onSettled(() => {
    get<NamedGroup[]>("/roles", { fields: "id,name,icon", sort: "name", limit: -1 }).then(setRoles, () => undefined);
    get<NamedGroup[]>("/policies", { fields: "id,name,icon", sort: "name", limit: -1 }).then(setPolicies, () => undefined);
    get<Array<{ role: string | null; count: string | number }>>("/users", { "aggregate[count]": "*", groupBy: "role" })
      .then(rows => setCounts(Object.fromEntries(rows.map(r => [r.role ?? "none", Number(r.count)]))), () => undefined);
  });
  const total = () => Object.values(counts()).reduce((a, b) => a + b, 0);
  const item = (href: string, icon: string, name: string, current: () => boolean, count?: () => number | undefined) => (
    <li>
      <a class="tree-item" href={href} aria-current={current() ? "page" : undefined} title={tx(name)}>
        <span class="tree-tile" aria-hidden="true"><Icon name={icon} /></span>
        <span class="label">{tx(name)}</span>
        <Show when={count?.() !== undefined}><span class="nav-count">{count!()}</span></Show>
      </a>
    </li>
  );
  return (
    <div class="grid gap-3 pt-2">
      <ul class="tree">{item(`${BASE}/users`, "people_alt", t("All users"), () => !group().role && !group().policy, () => (Object.keys(counts()).length ? total() : undefined))}</ul>
      <Show when={roles().length}>
        <section aria-labelledby="nav-roles">
          <h2 id="nav-roles" class="nav-heading">{t("Roles")}</h2>
          <ul class="tree">
            <For each={roles()}>{r => item(`${BASE}/users?role=${r.id}`, r.icon || "badge", r.name, () => group().role === r.id, () => counts()[r.id] ?? 0)}</For>
            {item(`${BASE}/users?role=none`, "person_off", t("No role"), () => group().role === "none", () => counts().none ?? 0)}
          </ul>
        </section>
      </Show>
      <Show when={policies().length}>
        <section aria-labelledby="nav-policies">
          <h2 id="nav-policies" class="nav-heading">{t("Policies")}</h2>
          <ul class="tree">
            <For each={policies()}>{p => item(`${BASE}/users?policy=${p.id}`, p.icon || "admin_panel_settings", p.name, () => group().policy === p.id)}</For>
          </ul>
        </section>
      </Show>
    </div>
  );
}

type User = { id: string; email: string | null; first_name: string | null; last_name: string | null; status: string; role: { id: string; name: string } | null; provider: string };
type Role = { id: string; name: string };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const statuses = () => [
  { value: "active", text: t("Active") }, { value: "draft", text: t("Draft") }, { value: "invited", text: t("Invited") },
  { value: "suspended", text: t("Suspended") }, { value: "archived", text: t("Archived") },
];

/** User directory (ACL-1): list, create with a password, edit role and status. */
export function Users() {
  const [users, setUsers] = createSignal<User[] | undefined>();
  const [roles, setRoles] = createSignal<Role[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const [editing, setEditing] = createSignal<User | "new" | undefined>();
  const [q, setQ] = createSignal("");
  const [inviting, setInviting] = createSignal(false);
  const admin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };

  async function load() {
    try {
      const [u, r] = await Promise.all([
        get<User[]>("/users", { fields: "id,email,first_name,last_name,status,provider,role.id,role.name", sort: "email", limit: 500, search: q() || undefined,
          filter: groupFilter() }),
        admin() ? get<Role[]>("/roles", { fields: "id,name", sort: "name", limit: 500 }) : Promise.resolve([]),
      ]);
      setUsers(u);
      setRoles(r);
    } catch (e) {
      setError(errorText(e));
    }
  }
  createEffect(() => groupFilter(), () => { void load(); });

  let searchTimer: number | undefined;
  const name = (u: User) => [u.first_name, u.last_name].filter(Boolean).join(" ") || u.email || u.id;

  return (
    <div class="grid gap-6">
      <div class="table-toolbar">
        <div class="search-field">
          <Icon name="search" />
          <label class="sr-only" for="user-search">{t("Search users")}</label>
          <input id="user-search" type="search" class="input" placeholder={t("Search…")} value={q()}
            onInput={e => { setQ(e.currentTarget.value); window.clearTimeout(searchTimer); searchTimer = window.setTimeout(() => void load(), 300); }} />
        </div>
        <Show when={admin()}>
          <HeaderActions>
            <button type="button" class="btn btn-secondary btn-round btn-labelled" aria-label={t("Invite user")} onClick={() => setInviting(true)}><Icon name="forward_to_inbox" /><span class="btn-label">{t("Invite user")}</span></button>
            <button type="button" class="btn btn-primary btn-round btn-labelled" aria-label={t("Create user")} onClick={() => setEditing("new")}><Icon name="person_add" /><span class="btn-label">{t("Create user")}</span></button>
          </HeaderActions>
        </Show>
      </div>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={users()} fallback={<Show when={!error()}><Loading /></Show>}>
        {list => (
          <Show when={list().length} fallback={<EmptyState icon="people_alt" title={t("No users found")} />}>
            <div class="overflow-x-auto card">
              <table class="w-full border-collapse">
                <caption class="sr-only">{t("Users")}</caption>
                <thead><tr class="text-start border-b border-line">
                  <th scope="col" class="text-start p-3 text-fg-accent">{t("Name")}</th>
                  <th scope="col" class="text-start p-3 text-fg-accent">{t("Email")}</th>
                  <th scope="col" class="text-start p-3 text-fg-accent">{t("Role")}</th>
                  <th scope="col" class="text-start p-3 text-fg-accent">{t("Status")}</th>
                </tr></thead>
                <tbody>
                  <For each={list()}>
                    {u => (
                      <tr class="border-b border-line-subdued">
                        <td class="p-3"><Show when={admin()} fallback={name(u)}>
                          <button type="button" class="bg-transparent border-0 p-0 font-medium text-fg-accent hover:underline cursor-pointer min-h-6 text-start" onClick={() => setEditing(u)}>{name(u)}</button>
                        </Show></td>
                        <td class="p-3">{u.email ?? "—"}</td>
                        <td class="p-3">{u.role?.name ?? "—"}</td>
                        <td class="p-3">{statuses().find(s => s.value === u.status)?.text ?? u.status}</td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </div>
          </Show>
        )}
      </Show>
      <Show when={inviting()}>
        <InviteDrawer roles={roles()} onClose={() => setInviting(false)} onSaved={() => { setInviting(false); void load(); }} />
      </Show>
      <Show when={editing()} keyed>
        {u => <UserDrawer user={u === "new" ? undefined : u} roles={roles()} onClose={() => setEditing(undefined)} onSaved={() => { setEditing(undefined); void load(); }} />}
      </Show>
    </div>
  );
}

function UserDrawer(props: { user?: User; roles: Role[]; onClose: () => void; onSaved: () => void }) {
  const u = props.user;
  const [email, setEmail] = createSignal(u?.email ?? "");
  const [first, setFirst] = createSignal(u?.first_name ?? "");
  const [last, setLast] = createSignal(u?.last_name ?? "");
  const [password, setPassword] = createSignal("");
  const [role, setRole] = createSignal(u?.role?.id ?? "");
  const [status, setStatus] = createSignal(u?.status ?? "active");
  const [error, setError] = createSignal<string | undefined>();
  const [busy, setBusy] = createSignal(false);
  const [confirm, setConfirm] = createSignal(false);

  async function save() {
    if (busy()) return;
    setBusy(true);
    setError(undefined);
    const body: Record<string, unknown> = { email: email() || null, first_name: first() || null, last_name: last() || null, role: role() || null, status: status() };
    if (password()) body.password = password();
    try {
      if (u) await request(`/users/${u.id}`, { method: "PATCH", body });
      else await request("/users", { method: "POST", body });
      props.onSaved();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={u ? ([u.first_name, u.last_name].filter(Boolean).join(" ") || u.email || t("User")) : t("Create user")}
      crumb={t("Users")} onConfirm={() => void save()} busy={busy()}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("First name")} value={first()} onInput={setFirst} autofocus />
          <TextField label={t("Last name")} value={last()} onInput={setLast} />
          <TextField label={t("Email")} type="email" value={email()} onInput={setEmail} required={!u} />
          <TextField label={u ? t("New password") : t("Password")} type="password" value={password()} onInput={setPassword}
            hint={u ? t("Leave empty to keep the current password. Changing it signs the user out everywhere.") : t("At least 12 characters.")} />
          <SelectField label={t("Role")} value={role()} onChange={setRole} options={[{ value: "", text: t("No role") }, ...props.roles.map(r => ({ value: r.id, text: r.name }))]} />
          <SelectField label={t("Status")} value={status()} onChange={setStatus} options={statuses()} />
        </div>
        <Show when={u}>
          <div><button type="button" class="btn btn-danger" onClick={() => setConfirm(true)}><Icon name="delete" />{t("Delete user")}</button></div>
          <Confirm open={confirm()} onOpenChange={setConfirm} title={t("Delete {name}?", { name: u!.email ?? u!.id })}
            body={t("The user loses access immediately. Items they created stay. This can't be undone.")} action={t("Delete user")}
            onConfirm={() => { setConfirm(false); void request(`/users/${u!.id}`, { method: "DELETE" }).then(props.onSaved, e => setError(errorText(e))); }} />
        </Show>
      </div>
    </Drawer>
  );
}

function InviteDrawer(props: { roles: Role[]; onClose: () => void; onSaved: () => void }) {
  const [email, setEmail] = createSignal("");
  const [role, setRole] = createSignal("");
  const [error, setError] = createSignal<string | undefined>();
  async function send() {
    try {
      await request("/users/invite", { method: "POST", body: { email: email(), role: role() || null } });
      props.onSaved();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("Invite user")} crumb={t("Users")} onConfirm={() => void send()}
      confirmLabel={t("Send invitation")} width="min(560px, 100vw)">
      <div class="grid gap-6">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <TextField label={t("Email")} type="email" required value={email()} onInput={setEmail} autofocus
          hint={t("They get a link to choose a password; it works for 7 days.")} />
        <SelectField label={t("Role")} value={role()} onChange={setRole} options={[{ value: "", text: t("No role") }, ...props.roles.map(r => ({ value: r.id, text: r.name }))]} />
      </div>
    </Drawer>
  );
}
