// Personal access tokens (PRD TOK-1..3, MCP-4): create, list, regenerate
// and revoke. OAuth grants for MCP clients appear here too.
import { createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Checkbox, SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { collections } from "../lib/session.ts";

type Token = { id: string; name: string; note: string | null; prefix: string; surfaces: string[]; read_only: boolean; collections: string[] | null;
  created_at: string; expires_at: string | null; last_used_at: string | null; last_used_ip: string | null; revoked_at: string | null };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const day = (s: string) => new Date(s).toLocaleDateString(lang(), { year: "numeric", month: "short", day: "numeric" });
const surfaceNames = (): Record<string, string> => ({ api: t("REST API"), graphql: "GraphQL", realtime: t("Realtime"), mcp: "MCP" });

function status(tk: Token): { text: string; kind: "ok" | "off" } {
  if (tk.revoked_at) return { text: t("Revoked"), kind: "off" };
  if (tk.expires_at && new Date(tk.expires_at) < new Date()) return { text: t("Expired"), kind: "off" };
  return { text: t("Active"), kind: "ok" };
}

export function Tokens() {
  const [list, setList] = createSignal<Token[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [creating, setCreating] = createSignal(false);
  const [secret, setSecret] = createSignal<{ name: string; secret: string } | undefined>();
  const [revoking, setRevoking] = createSignal<Token | undefined>();
  async function load() {
    try { setList(await get<Token[]>("/users/me/tokens")); setError(undefined); } catch (e) { setError(errorText(e)); }
  }
  onSettled(() => { void load(); });
  async function regenerate(tk: Token) {
    try {
      const r = await request<{ token: Token; secret: string }>(`/users/me/tokens/${tk.id}/regenerate`, { method: "POST", body: {} });
      setSecret({ name: tk.name, secret: r.data.secret });
      void load();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <section class="grid gap-4 max-w-[1000px]" aria-labelledby="tokens-title">
      <div class="flex flex-wrap items-center gap-3">
        <h2 id="tokens-title" class="m-0 text-lg">{t("Personal access tokens")}</h2>
        <span class="flex-1" />
        <button type="button" class="btn btn-primary" onClick={() => setCreating(true)}><Icon name="key" />{t("Create token")}</button>
      </div>
      <p class="m-0 text-fg-subdued">{t("Tokens act as you, limited to what you choose here, and never more than your access allows. MCP clients that sign in with OAuth get a token here too.")}</p>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={list()} fallback={<Show when={!error()}><div class="skeleton h-32" aria-busy="true" role="status"><span class="sr-only">{t("Loading…")}</span></div></Show>}>
        <Show when={list()!.length} fallback={<EmptyState icon="key" title={t("No tokens yet")} />}>
          <div class="overflow-x-auto card" tabindex="0" role="region" aria-label={t("Personal access tokens")}>
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Personal access tokens")}</caption>
              <thead><tr class="border-b border-line">
                <For each={[t("Name"), t("Scope"), t("Expires"), t("Last used"), t("Status"), t("Actions")]}>{h => <th scope="col" class="text-start p-2 text-fg-accent">{h}</th>}</For>
              </tr></thead>
              <tbody>
                <For each={list()}>{tk => (
                  <tr class="border-b border-line-subdued align-top">
                    <td class="p-2"><span class="font-semibold">{tk.name}</span><code class="block text-xs text-fg-subdued">tsz_{tk.prefix}_…</code></td>
                    <td class="p-2">{tk.surfaces.map(s => surfaceNames()[s] ?? s).join(", ")}
                      <span class="block text-sm text-fg-subdued">{tk.read_only ? t("Read only") : t("Read and write")}
                        {tk.collections ? ` · ${tk.collections.join(", ")}` : ""}</span></td>
                    <td class="p-2 whitespace-nowrap">{tk.expires_at ? day(tk.expires_at) : <span class="text-warning font-semibold">{t("Never")}</span>}</td>
                    <td class="p-2 whitespace-nowrap">{tk.last_used_at ? day(tk.last_used_at) : t("Never")}</td>
                    <td class="p-2">{status(tk).text}</td>
                    <td class="p-2 whitespace-nowrap">
                      <Show when={!tk.revoked_at}>
                        <button type="button" class="btn-icon" aria-label={t("Regenerate {name}", { name: tk.name })} onClick={() => void regenerate(tk)}><Icon name="autorenew" /></button>
                        <button type="button" class="btn-icon" aria-label={t("Revoke {name}", { name: tk.name })} onClick={() => setRevoking(tk)}><Icon name="block" /></button>
                      </Show>
                    </td>
                  </tr>
                )}</For>
              </tbody>
            </table>
          </div>
        </Show>
      </Show>
      <Show when={creating()}>
        <TokenDrawer onClose={() => setCreating(false)} onCreated={(name, s) => { setCreating(false); setSecret({ name, secret: s }); void load(); }} />
      </Show>
      <Show when={secret()} keyed>{s => <SecretDrawer name={s.name} secret={s.secret} onClose={() => setSecret(undefined)} />}</Show>
      <Confirm open={!!revoking()} onOpenChange={o => { if (!o) setRevoking(undefined); }} title={t("Revoke {name}?", { name: revoking()?.name ?? "" })}
        body={t("Anything using this token stops working at once. This can't be undone.")} action={t("Revoke")}
        onConfirm={() => { const tk = revoking()!; setRevoking(undefined); void request(`/users/me/tokens/${tk.id}`, { method: "DELETE" }).then(load, e => setError(errorText(e))); }} />
    </section>
  );
}

function TokenDrawer(props: { onClose: () => void; onCreated: (name: string, secret: string) => void }) {
  const [name, setName] = createSignal("");
  const [note, setNote] = createSignal("");
  const [expiry, setExpiry] = createSignal("30");
  const [custom, setCustom] = createSignal("");
  const [surfaces, setSurfaces] = createSignal<string[]>(["api", "graphql", "realtime"]);
  const [readOnly, setReadOnly] = createSignal(true);
  const [limit, setLimit] = createSignal<string[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const toggle = (s: string, on: boolean) => setSurfaces(l => (on ? [...l, s] : l.filter(x => x !== s)));
  async function save() {
    let expires_at: string | null = null;
    if (expiry() === "custom") {
      if (!custom()) { setError(t("Choose an expiry date.")); return; }
      expires_at = new Date(custom() + "T23:59:59").toISOString();
    } else if (expiry() !== "never") {
      expires_at = new Date(Date.now() + Number(expiry()) * 86_400_000).toISOString();
    }
    try {
      const r = await request<{ secret: string }>("/users/me/tokens", { method: "POST", body: { name: name(), note: note() || null, expires_at,
        surfaces: surfaces(), read_only: readOnly(), collections: limit().length ? limit() : null } });
      props.onCreated(name(), r.data.secret);
    } catch (e) { setError(errorText(e)); }
  }
  const userCollections = () => collections().filter(c => !c.collection.startsWith("tsuzuri_") && c.schema).map(c => c.collection);
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("Create token")} crumb={t("Your account")} onConfirm={() => void save()}
      confirmLabel={t("Create token")}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Name")} required value={name()} onInput={setName} autofocus hint={t("What uses it, for example the website build.")} />
          <SelectField label={t("Expires")} value={expiry()} onChange={setExpiry} options={[
            { value: "7", text: t("In 7 days") }, { value: "30", text: t("In 30 days") }, { value: "60", text: t("In 60 days") },
            { value: "90", text: t("In 90 days") }, { value: "custom", text: t("On a date") }, { value: "never", text: t("Never") }]} />
          <Show when={expiry() === "custom"}><TextField label={t("Expiry date")} type="date" value={custom()} onInput={setCustom} /></Show>
          <TextField class="md:col-span-2" label={t("Note")} value={note()} onInput={setNote} />
        </div>
        <Show when={expiry() === "never"}><Notice kind="warning">{t("A token that never expires stays valid until you revoke it. Prefer an expiry.")}</Notice></Show>
        <fieldset class="border-0 p-0 m-0">
          <legend class="field-label mb-1">{t("Where it works")}</legend>
          <div class="flex flex-wrap gap-x-6">
            <For each={Object.entries(surfaceNames())}>{([value, text]) => (
              <Checkbox label={text} checked={surfaces().includes(value)} onChange={on => toggle(value, on)} />
            )}</For>
          </div>
        </fieldset>
        <fieldset class="border-0 p-0 m-0 grid gap-1">
          <legend class="field-label mb-1">{t("Access")}</legend>
          <label class="flex items-center gap-3 min-h-11"><input type="radio" name="token-access" class="size-5" checked={readOnly()} onChange={() => setReadOnly(true)} />{t("Read only")}</label>
          <label class="flex items-center gap-3 min-h-11"><input type="radio" name="token-access" class="size-5" checked={!readOnly()} onChange={() => setReadOnly(false)} />{t("Read and write")}</label>
        </fieldset>
        <fieldset class="border-0 p-0 m-0">
          <legend class="field-label mb-1">{t("Only these collections (optional)")}</legend>
          <div class="flex flex-wrap gap-x-6">
            <For each={userCollections()}>{c => (
              <Checkbox label={c} checked={limit().includes(c)} onChange={on => setLimit(l => (on ? [...l, c] : l.filter(x => x !== c)))} />
            )}</For>
          </div>
        </fieldset>
      </div>
    </Drawer>
  );
}

function SecretDrawer(props: { name: string; secret: string; onClose: () => void }) {
  const [copied, setCopied] = createSignal(false);
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={props.name} crumb={t("Personal access tokens")} width="min(640px, 100vw)">
      <div class="grid gap-4">
        <Notice kind="warning">{t("Copy the token now. It won't be shown again.")}</Notice>
        <div class="field">
          <label class="field-label" for="token-secret">{t("Token")}</label>
          <input id="token-secret" class="input mono" readonly value={props.secret} onFocus={e => e.currentTarget.select()} />
        </div>
        <div class="flex items-center gap-3">
          <button type="button" class="btn btn-primary" onClick={() => void navigator.clipboard?.writeText(props.secret).then(() => setCopied(true))}>
            <Icon name="content_copy" />{t("Copy")}</button>
          <span role="status">{copied() ? t("Copied.") : ""}</span>
        </div>
      </div>
    </Drawer>
  );
}
