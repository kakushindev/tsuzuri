import { createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { state } from "../lib/session.ts";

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
        get<User[]>("/users", { fields: "id,email,first_name,last_name,status,provider,role.id,role.name", sort: "email", limit: 500, search: q() || undefined }),
        admin() ? get<Role[]>("/roles", { fields: "id,name", sort: "name", limit: 500 }) : Promise.resolve([]),
      ]);
      setUsers(u);
      setRoles(r);
    } catch (e) {
      setError(errorText(e));
    }
  }
  onSettled(() => { void load(); });

  const name = (u: User) => [u.first_name, u.last_name].filter(Boolean).join(" ") || u.email || u.id;

  return (
    <div class="grid gap-6">
      <div class="flex flex-wrap gap-3 items-end">
        <form class="flex gap-2 items-end" onSubmit={e => { e.preventDefault(); void load(); }}>
          <TextField label={t("Search users")} value={q()} onInput={setQ} />
          <button type="submit" class="btn btn-secondary"><Icon name="search" />{t("Search")}</button>
        </form>
        <span class="flex-1" />
        <Show when={admin()}>
          <button type="button" class="btn btn-outline" onClick={() => setInviting(true)}><Icon name="forward_to_inbox" />{t("Invite user")}</button>
          <button type="button" class="btn btn-primary" onClick={() => setEditing("new")}><Icon name="person_add" />{t("Create user")}</button>
        </Show>
      </div>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={users()} fallback={<Show when={!error()}><p aria-busy="true">{t("Loading…")}</p></Show>}>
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
                          <button type="button" class="bg-transparent border-0 p-0 font-semibold text-primary-text underline cursor-pointer min-h-6" onClick={() => setEditing(u)}>{name(u)}</button>
                        </Show></td>
                        <td class="p-3">{u.email ?? "--"}</td>
                        <td class="p-3">{u.role?.name ?? "--"}</td>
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
      crumb={t("User directory")} onConfirm={() => void save()} busy={busy()}>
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
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("Invite user")} crumb={t("User directory")} onConfirm={() => void send()}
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
