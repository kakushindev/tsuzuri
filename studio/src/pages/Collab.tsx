// Item sidebar sections (PRD EDT-5..7): revisions with compare and revert,
// comments with mentions, and share links.
import { Dialog } from "@kobalte/core/dialog";
import { Loading } from "../components/Notice.tsx";
import { Confirm } from "../components/Drawer.tsx";
import { toast } from "../components/Toast.tsx";
import { renderMarkdown } from "../lib/markdown.ts";
import { sanitizeHTML } from "../lib/sanitize.ts";
import { createEffect, createMemo, createSignal, For, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Select } from "../components/Select.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { collectionFields, fieldLabel } from "../lib/content.ts";
import { lang, t } from "../lib/i18n.ts";
import type { Item } from "../lib/item.ts";
import type { Schema } from "../lib/schema.ts";
import { state } from "../lib/session.ts";

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const path = (collection: string, key: string, what: string) => `/items/${encodeURIComponent(collection)}/${encodeURIComponent(key)}/${what}`;

type Revision = { id: number; action: string; timestamp: string; user: { id: string | null; name: string | null }; data: Item | null; delta: Item | null };

const dayOf = (iso: string) => new Date(iso).toLocaleDateString(lang(), { dateStyle: "full" });
const timeOf = (iso: string) => new Date(iso).toLocaleTimeString(lang(), { timeStyle: "short" });
const show = (v: unknown) => (v === null || v === undefined || v === "" ? "—" : typeof v === "object" ? JSON.stringify(v) : String(v));

/** Revisions timeline grouped by day; opening one compares it with the one before. */
export function Revisions(props: { schema: Schema; collection: string; itemKey: string; reloadKey: unknown; onApply: (values: Item) => void }) {
  const [list, setList] = createSignal<Revision[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [open, setOpen] = createSignal<number | undefined>();
  const load = () => get<Revision[]>(path(props.collection, props.itemKey, "revisions")).then(setList, e => setError(errorText(e)));
  createEffect(() => props.reloadKey, () => { void load(); }); // after every save
  const days = createMemo(() => {
    const groups: Array<{ day: string; items: Revision[] }> = [];
    for (const r of list() ?? []) {
      const d = dayOf(r.timestamp);
      if (groups.at(-1)?.day !== d) groups.push({ day: d, items: [] });
      groups.at(-1)!.items.push(r);
    }
    return groups;
  });
  const label = (r: Revision) => (r.action === "create" ? t("Created") : t("Updated {n} fields", { n: Object.keys(r.delta ?? {}).length }));
  return (
    <div class="grid gap-3">
      <Show when={error()}>{m => <span class="field-error">{m()}</span>}</Show>
      <Show when={list()} fallback={<Loading />}>
        <Show when={list()!.length} fallback={<p class="m-0">{t("No revisions yet.")}</p>}>
          <For each={days()}>{g => (
            <section class="grid gap-2" aria-label={g.day}>
              <h3 class="text-xs font-semibold m-0 sticky top-0 bg-bg-normal">{g.day}</h3>
              <ul class="list-none m-0 p-0 grid gap-1">
                <For each={g.items}>{r => (
                  <li>
                    <button type="button" class="nav-item items-start py-2" onClick={() => setOpen(r.id)}>
                      <span class="size-2 rounded-full bg-primary mt-2 shrink-0" aria-hidden="true" />
                      <span class="grid text-start">
                        <span class="font-semibold text-fg-accent">{label(r)}</span>
                        <span class="text-xs text-fg">{r.user.name ?? t("System")} · {timeOf(r.timestamp)}</span>
                      </span>
                    </button>
                  </li>
                )}</For>
              </ul>
            </section>
          )}</For>
        </Show>
      </Show>
      <Show when={open() !== undefined && list()}>
        <Compare schema={props.schema} collection={props.collection} revisions={list()!} id={open()!}
          onClose={() => setOpen(undefined)} onApply={v => { setOpen(undefined); props.onApply(v); }} />
      </Show>
    </div>
  );
}

/** Two columns: the revision and the one before (or the current item). */
function Compare(props: { schema: Schema; collection: string; revisions: Revision[]; id: number; onClose: () => void; onApply: (v: Item) => void }) {
  const index = () => props.revisions.findIndex(r => r.id === props.id);
  const rev = () => props.revisions[index()];
  const previous = () => props.revisions[index() + 1];
  const fields = createMemo(() => collectionFields(props.schema, props.collection).filter(f => f.schema && !f.schema.is_primary_key
    && rev()?.data && f.field in (rev()!.data as Item)));
  const changed = createMemo(() => fields().filter(f => JSON.stringify(rev()?.data?.[f.field]) !== JSON.stringify(previous()?.data?.[f.field])));
  const [picked, setPicked] = createSignal<string[]>(changed().map(f => f.field));
  return (
    <Dialog open onOpenChange={o => { if (!o) props.onClose(); }}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="card fixed z-50 inset-4 md:inset-x-[10vw] md:inset-y-12 grid grid-rows-[auto_1fr_auto] overflow-hidden"
          style={{ "box-shadow": "var(--theme--popover--menu--box-shadow)" }}>
          <div class="header"><div class="header-titles"><Dialog.Title class="header-title">{t("Compare revisions")}</Dialog.Title></div>
            <Dialog.CloseButton class="btn-icon" aria-label={t("Close")}><Icon name="close" /></Dialog.CloseButton></div>
          <div class="overflow-auto p-6">
            <Show when={changed().length} fallback={<p>{t("This revision changed no fields you can read.")}</p>}>
              <div class="grid grid-cols-2 gap-x-8">
                <h3 class="text-sm font-semibold mb-3">{previous() ? t("Previous revision") : t("Before")}</h3>
                <h3 class="text-sm font-semibold mb-3 border-s-2 border-dashed border-line ps-8">{t("This revision")}</h3>
                <For each={changed()}>{f => (
                  <>
                    <div class="py-2 border-t border-line-subdued">
                      <div class="field-label">{fieldLabel(f)}</div>
                      <div class="whitespace-pre-wrap break-words">{show(previous()?.data?.[f.field])}</div>
                    </div>
                    <label class="py-2 border-t border-line-subdued border-s-2 border-dashed ps-8 flex gap-3 items-start">
                      <input type="checkbox" class="size-5 mt-0.5" checked={picked().includes(f.field)}
                        aria-label={t("Restore {field}", { field: fieldLabel(f) })}
                        onChange={e => setPicked(p => e.currentTarget.checked ? [...p, f.field] : p.filter(x => x !== f.field))} />
                      <span><span class="field-label block">{fieldLabel(f)}</span>
                        <span class="whitespace-pre-wrap break-words">{show(rev()?.data?.[f.field])}</span></span>
                    </label>
                  </>
                )}</For>
              </div>
            </Show>
          </div>
          <div class="flex gap-3 justify-end p-4 border-t border-line">
            <Dialog.CloseButton class="btn btn-secondary">{t("Cancel")}</Dialog.CloseButton>
            <button type="button" class="btn btn-primary" aria-disabled={picked().length ? undefined : "true"}
              onClick={() => { if (!picked().length) return; const v: Item = {}; for (const k of picked()) v[k] = rev()!.data![k]; props.onApply(v); }}>
              {t("Restore selected fields")}</button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}

type Comment = { id: string; comment: string; date_created: string; date_updated: string | null; user: { id: string | null; name: string | null }; mine: boolean };
type Person = { id: string; first_name: string | null; last_name: string | null; email: string | null };

const escapeHTML = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const initialsOf = (name: string) => name.trim().split(/\s+/).slice(0, 2).map(w => w[0]?.toUpperCase() ?? "").join("") || "?";

/** "5 minutes ago", "yesterday", then a date after a week. */
function ago(iso: string): string {
  const seconds = (Date.now() - new Date(iso).getTime()) / 1000;
  const rtf = new Intl.RelativeTimeFormat(lang(), { numeric: "auto" });
  if (seconds < 60) return t("Just now");
  if (seconds < 3600) return rtf.format(-Math.floor(seconds / 60), "minute");
  if (seconds < 86400) return rtf.format(-Math.floor(seconds / 3600), "hour");
  if (seconds < 604800) return rtf.format(-Math.floor(seconds / 86400), "day");
  return new Date(iso).toLocaleDateString(lang(), { dateStyle: "medium" });
}

/** Comments with @mentions and Markdown: mentions are stored as @<user id> and shown as names. */
export function Comments(props: { collection: string; itemKey: string }) {
  const [list, setList] = createSignal<Comment[] | undefined>();
  const [people, setPeople] = createSignal<Person[]>([]);
  const [text, setText] = createSignal("");
  const [error, setError] = createSignal<string | undefined>();
  const [sending, setSending] = createSignal(false);
  const [editing, setEditing] = createSignal<string | undefined>();
  const [editText, setEditText] = createSignal("");
  const [removing, setRemoving] = createSignal<Comment | undefined>();
  const load = () => get<Comment[]>(path(props.collection, props.itemKey, "comments")).then(setList, e => setError(errorText(e)));
  onSettled(() => {
    void load();
    get<Person[]>("/users", { fields: "id,first_name,last_name,email", limit: 200, sort: "first_name" }).then(setPeople, () => undefined);
  });
  const nameOf = (id: string) => { const p = people().find(x => x.id === id); return p ? [p.first_name, p.last_name].filter(Boolean).join(" ") || p.email || id : t("someone"); };
  // Markdown first, sanitized, and only then the mention chips: the sanitizer drops class attributes.
  const render = (s: string) => sanitizeHTML(renderMarkdown(s))
    .replace(/@([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/g, (_, id: string) => `<span class="mention">@${escapeHTML(nameOf(id))}</span>`);
  // People write and read "@Name"; the API stores "@<user id>". Longest names first, so "Ann Lee" wins over "Ann".
  const named = () => people().map(p => ({ id: p.id, name: nameOf(p.id) })).sort((a, b) => b.name.length - a.name.length);
  const toStored = (s: string) => named().reduce((out, p) => out.split("@" + p.name).join("@" + p.id), s);
  const toShown = (s: string) => s.replace(/@([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/g, (m, id: string) => people().some(p => p.id === id) ? "@" + nameOf(id) : m);
  // Typing "@" suggests people; the word after it filters them.
  const [query, setQuery] = createSignal<string | undefined>();
  const [active, setActive] = createSignal(0);
  const suggestions = () => {
    const q = query();
    if (q === undefined) return [];
    return named().filter(p => p.name.toLowerCase().includes(q.toLowerCase())).sort((a, b) => a.name.localeCompare(b.name)).slice(0, 5);
  };
  const track = () => {
    const m = /(?:^|\s)@([^\s@]*)$/.exec(box.value.slice(0, box.selectionStart));
    setQuery(m ? m[1] : undefined); setActive(0);
  };
  const mention = (name: string) => {
    const caret = box.selectionStart, before = box.value.slice(0, caret);
    const m = /(?:^|\s)@([^\s@]*)$/.exec(before);
    const start = m ? caret - m[1].length - 1 : caret;
    const lead = !m && before && !/\s$/.test(before) ? " " : "";
    box.value = box.value.slice(0, start) + lead + "@" + name + " " + box.value.slice(caret);
    const at = start + lead.length + name.length + 2;
    setText(box.value); setQuery(undefined); grow(box); box.focus(); box.setSelectionRange(at, at);
  };
  let box!: HTMLTextAreaElement;
  const grow = (el: HTMLTextAreaElement) => { el.style.height = "auto"; el.style.height = Math.min(el.scrollHeight + 2, 240) + "px"; };

  async function post() {
    const body = toStored(text().trim());
    if (!body || sending()) return;
    setSending(true); setError(undefined);
    try {
      await request(path(props.collection, props.itemKey, "comments"), { method: "POST", body: { comment: body } });
      setText(""); box.value = ""; grow(box);
      await load();
    } catch (e) { setError(errorText(e)); } finally { setSending(false); }
  }
  async function saveEdit() {
    const id = editing(), body = toStored(editText().trim());
    if (!id || !body) return;
    setError(undefined);
    try {
      await request(`/comments/${id}`, { method: "PATCH", body: { comment: body } });
      setEditing(undefined);
      await load();
      toast(t("Comment updated."));
    } catch (e) { setError(errorText(e)); }
  }
  async function remove(c: Comment) {
    setRemoving(undefined); setError(undefined);
    try {
      await request(`/comments/${c.id}`, { method: "DELETE" });
      await load();
      toast(t("Comment deleted."));
    } catch (e) { setError(errorText(e)); }
  }
  const submitKey = (e: KeyboardEvent, run: () => void, cancel?: () => void) => {
    if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); run(); }
    if (e.key === "Escape" && cancel) { e.preventDefault(); e.stopPropagation(); cancel(); }
  };

  return (
    <div class="comments">
      <Show when={error()}>{m => <span class="field-error" role="alert">{m()}</span>}</Show>
      <Show when={list()} fallback={<Loading count={2} />}>
        <Show when={!list()!.length}><p class="comments-empty">{t("No comments yet. Start the conversation.")}</p></Show>
      </Show>
      <ul class="comment-list" aria-label={t("Comments")}>
        <For each={list() ?? []}>{c => (
          <li class="comment">
            <span class="avatar" aria-hidden="true">{initialsOf(c.user.name ?? "?")}</span>
            <div class="comment-main">
              <div class="comment-meta">
                <strong>{c.user.name ?? t("Someone")}</strong>
                <time datetime={c.date_created} title={new Date(c.date_created).toLocaleString(lang())}>{ago(c.date_created)}</time>
                <Show when={c.date_updated}><span title={new Date(c.date_updated!).toLocaleString(lang())}>{t("edited")}</span></Show>
                <Show when={c.mine && editing() !== c.id}>
                  <span class="comment-actions">
                    <button type="button" class="btn-icon" aria-label={t("Edit comment")} title={t("Edit comment")}
                      onClick={() => { setEditText(toShown(c.comment)); setEditing(c.id); }}><Icon name="edit" /></button>
                    <button type="button" class="btn-icon" aria-label={t("Delete comment")} title={t("Delete comment")}
                      onClick={() => setRemoving(c)}><Icon name="delete" /></button>
                  </span>
                </Show>
              </div>
              <Show when={editing() === c.id} fallback={<div class="prose comment-body" innerHTML={render(c.comment)} />}>
                <form class="composer" onSubmit={e => { e.preventDefault(); void saveEdit(); }}>
                  <textarea class="composer-input" aria-label={t("Edit comment")} ref={el => { queueMicrotask(() => { el.focus(); grow(el); }); }}
                    onInput={e => { setEditText(e.currentTarget.value); grow(e.currentTarget); }}
                    onKeyDown={e => submitKey(e, () => void saveEdit(), () => setEditing(undefined))}>{toShown(c.comment)}</textarea>
                  <div class="composer-bar">
                    <span class="flex-1" />
                    <button type="button" class="btn btn-secondary" onClick={() => setEditing(undefined)}>{t("Cancel")}</button>
                    <button type="submit" class="btn btn-primary" aria-disabled={editText().trim() ? undefined : "true"}>{t("Save comment")}</button>
                  </div>
                </form>
              </Show>
            </div>
          </li>
        )}</For>
      </ul>
      <form class="composer" onSubmit={e => { e.preventDefault(); void post(); }}>
        <label class="sr-only" for="comment-box">{t("Leave a comment")}</label>
        <textarea ref={box} id="comment-box" class="composer-input" rows={2} placeholder={t("Leave a comment…")}
          aria-autocomplete="list" aria-controls="mention-list" aria-expanded={suggestions().length ? "true" : "false"}
          onInput={e => { setText(e.currentTarget.value); grow(e.currentTarget); track(); }} onClick={track} onBlur={() => window.setTimeout(() => setQuery(undefined), 150)}
          onKeyDown={e => {
            const list = suggestions();
            if (list.length) {
              if (e.key === "ArrowDown") { e.preventDefault(); setActive(i => (i + 1) % list.length); return; }
              if (e.key === "ArrowUp") { e.preventDefault(); setActive(i => (i - 1 + list.length) % list.length); return; }
              if ((e.key === "Enter" && !e.ctrlKey && !e.metaKey) || e.key === "Tab") { e.preventDefault(); mention(list[active()]!.name); return; }
              if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); setQuery(undefined); return; }
            }
            submitKey(e, () => void post());
          }} />
        <Show when={suggestions().length}>
          <ul class="mention-list" id="mention-list" role="listbox" aria-label={t("Mention someone")}>
            <For each={suggestions()}>{(p, i) => (
              <li role="option" aria-selected={i() === active() ? "true" : "false"} onPointerDown={e => { e.preventDefault(); mention(p.name); }}>
                <span class="avatar" aria-hidden="true">{initialsOf(p.name)}</span><span class="label">{p.name}</span>
              </li>
            )}</For>
          </ul>
        </Show>
        <div class="composer-bar">
          <Show when={people().length} fallback={<span class="flex-1" />}>
            <Select compact class="composer-mention" aria-label={t("Mention someone")} value="" onChange={v => {
              if (!v) return;
              box.setSelectionRange(box.value.length, box.value.length);
              mention(nameOf(v));
            }} options={[{ value: "", text: t("Mention someone…") }, ...people().map(p => ({ value: p.id, text: nameOf(p.id) }))]} />
          </Show>
          <button type="submit" class={"btn " + (text().trim() ? "btn-primary" : "btn-secondary")} aria-disabled={!text().trim() || sending() ? "true" : undefined}>{t("Comment")}</button>
        </div>
        <span class="field-hint">{t("Type @ to mention. Markdown works. Ctrl or Cmd + Enter sends.")}</span>
      </form>
      <Confirm open={!!removing()} onOpenChange={o => { if (!o) setRemoving(undefined); }} title={t("Delete this comment?")}
        body={t("The comment is removed for everyone. This can't be undone.")} action={t("Delete comment")}
        onConfirm={() => { const c = removing(); if (c) void remove(c); }} />
    </div>
  );
}

type Share = { id: string; name: string | null; password: boolean; date_end: string | null; times_used: number; max_uses: number | null; url: string };

/** Share links: create (name, password, end date, max uses), copy, revoke. */
export function Shares(props: { collection: string; itemKey: string }) {
  const [list, setList] = createSignal<Share[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const [copied, setCopied] = createSignal<string | undefined>();
  let name!: HTMLInputElement, password!: HTMLInputElement, end!: HTMLInputElement, max!: HTMLInputElement;
  const load = () => get<Share[]>(path(props.collection, props.itemKey, "shares")).then(setList, e => setError(errorText(e)));
  onSettled(() => { void load(); });
  const s = state();
  const allowed = s.kind === "ready" && (s.access.admin || !!s.access.collections[props.collection]?.share);
  async function create() {
    try {
      await request("/shares", { method: "POST", body: { collection: props.collection, item: props.itemKey, name: name.value,
        password: password.value || undefined, date_end: end.value ? new Date(end.value).toISOString() : undefined, max_uses: max.value ? Number(max.value) : undefined } });
      name.value = password.value = end.value = max.value = "";
      await load();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <div class="grid gap-3">
      <Show when={error()}>{m => <span class="field-error" role="alert">{m()}</span>}</Show>
      <ul class="list-none m-0 p-0 grid gap-2" aria-label={t("Share links")}>
        <For each={list()}>{sh => (
          <li class="grid gap-1 border-b border-line-subdued pb-2">
            <strong class="text-fg-accent">{sh.name ?? t("Share link")}</strong>
            <span class="text-xs">{t("Used {n} times", { n: sh.times_used })}{sh.max_uses ? " / " + sh.max_uses : ""}{sh.password ? " · " + t("Password") : ""}</span>
            <span class="flex gap-1">
              <button type="button" class="btn btn-secondary" onClick={() => void navigator.clipboard?.writeText(sh.url).then(() => setCopied(sh.id), () => setCopied(sh.id))}>
                <Icon name="content_copy" size={18} />{copied() === sh.id ? t("Copied") : t("Copy link")}</button>
              <button type="button" class="btn-icon" aria-label={t("Revoke {name}", { name: sh.name ?? t("Share link") })}
                onClick={() => void request(`/shares/${sh.id}`, { method: "DELETE" }).then(load, e => setError(errorText(e)))}><Icon name="link_off" /></button>
            </span>
          </li>
        )}</For>
      </ul>
      <Show when={allowed} fallback={<p class="m-0 text-xs">{t("You can't share items in this collection.")}</p>}>
        <form class="grid gap-2" onSubmit={e => { e.preventDefault(); void create(); }}>
          <label class="field-label" for="share-name">{t("Name")}</label>
          <input ref={name} id="share-name" class="input input-compact" />
          <label class="field-label" for="share-password">{t("Password (optional)")}</label>
          <input ref={password} id="share-password" type="password" class="input input-compact" autocomplete="new-password" />
          <label class="field-label" for="share-end">{t("Ends (optional)")}</label>
          <input ref={end} id="share-end" type="datetime-local" class="input input-compact" />
          <label class="field-label" for="share-max">{t("Maximum uses (optional)")}</label>
          <input ref={max} id="share-max" type="number" min="1" class="input input-compact" />
          <button type="submit" class="btn btn-secondary"><Icon name="add_link" />{t("Create share link")}</button>
        </form>
      </Show>
    </div>
  );
}

