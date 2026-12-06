import { DropdownMenu } from "@kobalte/core/dropdown-menu";
import { createEffect, createMemo, createSignal, flush, For, onCleanup, onSettled, Show } from "solid-js";
import { Confirm } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Notice, Loading } from "../components/Notice.tsx";
import { toast } from "../components/Toast.tsx";
import { FieldControl } from "../interfaces/Widgets.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { primaryKey } from "../lib/browse.ts";
import { canWrite, collectionFields, contentPath, fieldLabel, itemsPath, rowTitle } from "../lib/content.ts";
import { applyConditions, type Condition } from "../lib/filter.ts";
import { defaults, readPaths, relation, toPayload, type Item } from "../lib/item.ts";
import { t } from "../lib/i18n.ts";
import { guardNavigation, navigate } from "../lib/router.ts";
import type { Collection, Field, Schema } from "../lib/schema.ts";
import { aiSaveHeaders, aiStatus, markAIAssisted } from "../lib/ai.ts";
import { focusField, joinPresence, othersHere, subscribe, type Viewer } from "../lib/realtime.ts";
import { project, state, tx } from "../lib/session.ts";

type Conflict = { current: Item; revision: string };

export function useItem(schema: () => Schema, collection: () => Collection, key: () => string | undefined) {
  const name = () => collection().collection;
  const fields = createMemo(() => collectionFields(schema(), name()));
  const pk = () => primaryKey(schema(), name())?.field ?? "id";
  const [original, setOriginal] = createSignal<Item | undefined>();
  const [edited, setEdited] = createSignal<Item>({});
  const [revision, setRevision] = createSignal<string | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [fieldError, setFieldError] = createSignal<{ field: string; message: string } | undefined>();
  const [conflict, setConflict] = createSignal<Conflict | undefined>();
  const [saving, setSaving] = createSignal(false);
  const [saved, setSaved] = createSignal(false);
  const singleton = () => !!collection().meta?.singleton;
  const isNew = () => !key() && !singleton();

  async function load() {
    setError(undefined);
    if (isNew()) {
      const d = defaults(fields());
      setOriginal({});
      setEdited(d);
      return;
    }
    try {
      const path = singleton() ? itemsPath(name()) : itemsPath(name(), key());
      const res = await request<Item>(path, { query: { fields: readPaths(schema(), name(), fields()).join(","), revision: singleton() ? undefined : "true" } });
      setOriginal(res.data ?? {});
      setEdited(structuredClone(res.data ?? {}));
      setRevision(res.meta.revision);
    } catch (e) {
      setError(e instanceof ApiError && (e.status === 404 || e.status === 403) ? t("This item doesn't exist or you can't read it.") : errorText(e));
    }
  }

  const payload = () => (original() ? toPayload(schema(), name(), fields(), original()!, edited()) : {});
  const dirty = () => Object.keys(payload()).length > 0 && !!original();

  /** Saves; returns the item's key, or undefined when the save didn't happen. */
  async function save(mode: "stay" | "copy" = "stay", force = false): Promise<string | undefined> {
    if (saving()) return;
    setSaving(true);
    setError(undefined); setFieldError(undefined); setSaved(false);
    try {
      const query = { fields: readPaths(schema(), name(), fields()).join(",") };
      if (isNew() || mode === "copy") {
        const body = mode === "copy" ? copyOf(toPayload(schema(), name(), fields(), {}, edited())) : payload();
        const res = await request<Item>(itemsPath(name()), { method: "POST", body, query });
        // The new item is saved: nothing here is unsaved any more.
        setOriginal(structuredClone(edited()));
        setSaved(true);
        return String(res.data?.[pk()] ?? "");
      }
      const target = singleton() ? String(original()?.[pk()] ?? "") : key()!;
      if (!dirty()) return target;
      const res = await request<Item>(itemsPath(name(), target), { method: "PATCH", body: payload(), query: { ...query, revision: "true" },
        revision: force ? undefined : revision(), headers: aiSaveHeaders(name(), target) });
      setOriginal(res.data ?? {});
      setEdited(structuredClone(res.data ?? {}));
      setRevision(res.meta.revision);
      setConflict(undefined);
      setSaved(true);
      return target;
    } catch (e) {
      if (e instanceof ApiError && e.code === "revision_conflict" && e.details) {
        setConflict({ current: e.details.current as Item, revision: e.details.revision as string });
      } else if (e instanceof ApiError && typeof e.details?.field === "string") {
        setFieldError({ field: e.details.field, message: e.message });
        setError(t("Couldn't save. Check {field}.", { field: e.details.field }));
        queueMicrotask(() => document.querySelector<HTMLElement>(`[id^="field-${e.details!.field}-"]`)?.focus());
      } else {
        setError(errorText(e));
      }
    } finally {
      setSaving(false);
    }
  }

  function copyOf(p: Item): Item {
    const out = { ...p };
    delete out[pk()];
    for (const f of fields()) if (f.schema?.is_unique) delete out[f.field];
    return out;
  }

  /** Resolve a conflict: keep mine (save over theirs) or take theirs. */
  async function resolve(keep: "mine" | "theirs") {
    const c = conflict();
    if (!c) return;
    if (keep === "theirs") {
      setOriginal(c.current); setEdited(structuredClone(c.current)); setRevision(c.revision); setConflict(undefined);
      return;
    }
    setOriginal(c.current); setRevision(c.revision); setConflict(undefined);
    flush(); // Solid applies the writes on flush; save must see the new revision
    await save("stay");
  }

  /** The saved item's key, once known (singletons learn it on load). */
  const itemKey = () => {
    if (isNew()) return undefined;
    if (!singleton()) return key();
    const k = original()?.[pk()];
    return k === undefined || k === null ? undefined : String(k);
  };

  return { fields, pk, original, edited, setEdited, revision, error, fieldError, conflict, saving, saved, isNew, singleton, dirty, payload, load, save, resolve, setError, itemKey };
}

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
type ItemState = ReturnType<typeof useItem>;

export function ItemActions(props: { it: ItemState; collection: Collection }) {
  const it = props.it;
  const name = props.collection.collection;
  const [confirm, setConfirm] = createSignal<"delete" | "discard" | undefined>();
  const archive = props.collection.meta?.archive_field;
  const writable = () => canWrite(name, it.isNew() ? "create" : "update");

  // A finished save is confirmed in a toast, so the form doesn't jump.
  createEffect(() => it.saved(), saved => { if (saved) toast(t("Saved.")); });

  const canRemove = () => !it.isNew() && !it.singleton() && canWrite(name, archive ? "update" : "delete");

  // An existing item with nothing edited has nothing to save; the button says so instead of doing nothing.
  const unchanged = () => !it.isNew() && !!it.original() && !it.dirty();

  async function saveAnd(next: "stay" | "new" | "copy" | "back") {
    const key = await it.save(next === "copy" ? "copy" : "stay");
    if (key === undefined) return;
    if (next === "new") navigate(contentPath(name) + "?create=1");
    else if (next === "copy" || (next === "stay" && it.isNew())) navigate(contentPath(name, key));
    else if (next === "back") navigate(contentPath(name));
  }

  onSettled(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") { e.preventDefault(); if (writable()) void saveAnd("stay"); }
    };
    window.addEventListener("keydown", onKey);
    onCleanup(() => window.removeEventListener("keydown", onKey));
  });

  async function remove() {
    setConfirm(undefined);
    try {
      if (archive && props.collection.meta?.archive_value) {
        await request(itemsPath(name, String(it.original()?.[it.pk()])), { method: "PATCH", body: { [archive]: props.collection.meta.archive_value } });
      } else {
        await request(itemsPath(name, String(it.original()?.[it.pk()])), { method: "DELETE" });
      }
      it.setEdited(structuredClone(it.original() ?? {}));
      navigate(contentPath(name));
    } catch (e) { it.setError(errorText(e)); }
  }

  return (
    <>
      {/* With a save menu, delete lives in it; a read-only viewer who may delete keeps the button. */}
      <Show when={canRemove() && !writable()}>
        <button type="button" class="btn-icon" aria-label={archive ? t("Archive item") : t("Delete item")} onClick={() => setConfirm("delete")}>
          <Icon name={archive ? "archive" : "delete"} /></button>
      </Show>
      <Show when={writable()}>
        <button type="button" class={"btn btn-round btn-labelled " + (unchanged() ? "btn-secondary" : "btn-primary")} aria-label={t("Save")} aria-disabled={it.saving() || unchanged() ? "true" : undefined}
          title={unchanged() ? t("No changes to save") : `${t("Save")} (${/Mac|iPhone|iPad/.test(navigator.platform) ? "⌘" : "Ctrl+"}S)`}
          onClick={() => void saveAnd("stay")}><Icon name={it.saving() ? "hourglass_empty" : "check"} /><span class="btn-label">{t("Save")}</span></button>
        <DropdownMenu placement="bottom-end">
          <DropdownMenu.Trigger class="btn-icon" aria-label={t("More actions")}><Icon name="more_vert" /></DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content class="popover">
              <DropdownMenu.Item class="menu-item" onSelect={() => void saveAnd("stay")}><Icon name="check" />{t("Save and stay")}</DropdownMenu.Item>
              <Show when={!it.singleton()}>
                <DropdownMenu.Item class="menu-item" onSelect={() => void saveAnd("new")}><Icon name="add" />{t("Save and create new")}</DropdownMenu.Item>
                <Show when={!it.isNew() && canWrite(name, "create")}>
                  <DropdownMenu.Item class="menu-item" onSelect={() => void saveAnd("copy")}><Icon name="content_copy" />{t("Save as copy")}</DropdownMenu.Item>
                </Show>
              </Show>
              <DropdownMenu.Item class="menu-item" disabled={!it.dirty()} onSelect={() => setConfirm("discard")}><Icon name="undo" />{t("Discard all changes")}</DropdownMenu.Item>
              <Show when={canRemove()}>
                <DropdownMenu.Separator class="menu-separator" />
                <DropdownMenu.Item class="menu-item menu-item-danger" onSelect={() => setConfirm("delete")}><Icon name={archive ? "archive" : "delete"} />{archive ? t("Archive item") : t("Delete item")}</DropdownMenu.Item>
              </Show>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu>
      </Show>
      <Confirm open={confirm() === "delete"} onOpenChange={o => { if (!o) setConfirm(undefined); }}
        title={archive ? t("Archive this item?") : t("Delete this item?")} body={archive ? t("It moves to the archive; you can unarchive it later.") : t("This can't be undone.")}
        action={archive ? t("Archive") : t("Delete")} onConfirm={() => void remove()} />
      <Confirm open={confirm() === "discard"} onOpenChange={o => { if (!o) setConfirm(undefined); }} title={t("Discard all changes?")}
        body={t("Your unsaved changes to this item will be lost.")} action={t("Discard")}
        onConfirm={() => { setConfirm(undefined); it.setEdited(structuredClone(it.original() ?? {})); }} />
    </>
  );
}

export function ItemForm(props: { it: ItemState; schema: Schema; collection: Collection }) {
  const it = props.it;
  const name = props.collection.collection;
  onSettled(() => {
    void it.load();
    const off = guardNavigation(() => !it.dirty() || confirm(t("You have unsaved changes. Leave this item anyway?")));
    const onUnload = (e: BeforeUnloadEvent) => { if (it.dirty()) e.preventDefault(); };
    window.addEventListener("beforeunload", onUnload);
    onCleanup(() => { off(); window.removeEventListener("beforeunload", onUnload); });
  });

  // Live updates and presence (API-4, EDT-9).
  const [remote, setRemote] = createSignal<"changed" | "deleted" | undefined>();
  const collaborative = () => project()?.collaborative_editing !== false;
  createEffect(() => (collaborative() ? it.itemKey() : undefined), k => {
    if (!k) return;
    const off = subscribe(name, e => {
      if (e.event === "delete") { setRemote("deleted"); return; }
      // Our own save is in flight; its result replaces the form anyway.
      if (e.event !== "update" || it.saving()) return;
      if (it.dirty()) setRemote("changed");
      else { setRemote(undefined); void it.load(); }
    }, { item: k, query: { fields: it.pk() } });
    const leave = joinPresence(name, k);
    return () => { off(); leave(); };
  });
  const me = () => { const s = state(); return s.kind === "ready" ? s.me.id : undefined; };
  const others = () => { const k = it.itemKey(); return k ? othersHere(name, k, me()) : []; };
  const editing = (f: Field) => others().filter(u => u.field === f.field);
  // Soft lock: a field someone else is in is read-only until "Edit anyway".
  const [overrides, setOverrides] = createSignal<Set<string>>(new Set());
  const locked = (f: Field) => editing(f).length > 0 && !overrides().has(f.field);

  const writable = () => canWrite(name, it.isNew() ? "create" : "update");
  const fieldState = (f: Field) => applyConditions(
    { readonly: !!f.meta?.readonly || !writable() || locked(f) || (!!f.schema?.is_primary_key && !it.isNew()) || (f.meta?.special ?? []).some(s => /^(user|date)-/.test(s)) || (f.schema?.has_auto_increment ?? false),
      hidden: !!f.meta?.hidden, required: !!f.meta?.required, options: {} },
    (f.meta?.conditions ?? null) as Condition[] | null, it.edited());
  const top = createMemo(() => it.fields().filter(f => !f.meta?.group));
  const childrenOf = (g: string) => it.fields().filter(f => f.meta?.group === g);
  const isGroup = (f: Field) => (f.meta?.special ?? []).includes("group");

  const changedByThem = () => {
    const c = it.conflict();
    if (!c) return [];
    return it.fields().filter(f => f.field in c.current && JSON.stringify(c.current[f.field]) !== JSON.stringify(it.original()?.[f.field]));
  };

  function Fields(p: { list: Field[] }) {
    return (
      <div class="form-grid">
        <For each={p.list}>{f => (
          <Show when={!fieldState(f).hidden}>
            <div data-width={f.meta?.width?.startsWith("half") ? "half" : f.meta?.width ?? "full"} data-field={f.field}
              class={{ "presence-field": editing(f).length > 0 }}>
              <Show when={editing(f).length && !isGroup(f)}>
                <p class="m-0 mb-1 text-sm text-primary-text flex flex-wrap items-center gap-2">
                  <span class="flex items-center gap-1"><Icon name={locked(f) ? "lock" : "edit"} />
                    {t("Editing now: {names}", { names: editing(f).map(u => u.name).join(", ") })}</span>
                  <Show when={locked(f) && writable() && !f.meta?.readonly}>
                    <button type="button" class="bg-transparent border-0 p-0 font-semibold text-primary-text underline cursor-pointer min-h-6" onClick={() => setOverrides(o => new Set(o).add(f.field))}>
                      {t("Edit {field} anyway", { field: fieldLabel(f) })}</button>
                  </Show>
                </p>
              </Show>
              <Show when={isGroup(f)} fallback={
                <FieldControl field={f} value={it.edited()[f.field]} onChange={v => it.setEdited(e => ({ ...e, [f.field]: v }))}
                  schema={props.schema} collection={name} item={it.edited()} readonly={fieldState(f).readonly} required={fieldState(f).required}
                  options={fieldState(f).options} error={it.fieldError()?.field === f.field ? it.fieldError()!.message : undefined} />
              }>
                <details class="card p-4" open={f.meta?.options?.start !== "closed"}>
                  <summary class="font-semibold text-fg-accent cursor-pointer min-h-8 flex items-center gap-2">
                    <Show when={f.meta?.options?.headerIcon}><Icon name={f.meta!.options!.headerIcon as string} /></Show>{fieldLabel(f)}</summary>
                  <div class="pt-4"><Fields list={childrenOf(f.field)} /></div>
                </details>
              </Show>
            </div>
          </Show>
        )}</For>
      </div>
    );
  }

  return (
    <div class="grid gap-6 max-w-[792px]">
      <Show when={it.conflict()}>
        <div class="notice" data-kind="warning" role="alert">
          <Icon name="sync_problem" />
          <div class="grid gap-3">
            <strong>{t("Someone else changed this item since you opened it.")}</strong>
            <Show when={changedByThem().length}>
              <ul class="m-0 ps-5">
                <For each={changedByThem()}>{f => <li>{t("{field} is now: {value}", { field: fieldLabel(f), value: summary(it.conflict()!.current[f.field]) })}</li>}</For>
              </ul>
            </Show>
            <p class="m-0">{t("Your changes are kept in the form. Choose which version to keep.")}</p>
            <div class="flex flex-wrap gap-2">
              <button type="button" class="btn btn-primary" onClick={() => void it.resolve("mine")}>{t("Save my version")}</button>
              <button type="button" class="btn btn-secondary" onClick={() => void it.resolve("theirs")}>{t("Use their version")}</button>
            </div>
          </div>
        </div>
      </Show>
      <Show when={others().length}>
        <Viewers users={others()} />
      </Show>
      <Show when={remote() === "deleted"}>
        <Notice kind="danger" live>{t("Someone deleted this item. Saving now would fail.")}</Notice>
      </Show>
      <Show when={remote() === "changed" && !it.conflict()}>
        <div class="notice" data-kind="warning" role="status">
          <Icon name="sync" />
          <div class="grid gap-2">
            <span>{t("Someone else saved this item while you were editing. Your changes are kept; saving will ask which version to keep.")}</span>
            <div><button type="button" class="btn btn-secondary" onClick={() => { setRemote(undefined); void it.load(); }}>{t("Discard mine and load theirs")}</button></div>
          </div>
        </div>
      </Show>
      <Show when={aiStatus()?.translation.enabled && it.itemKey()}>
        <AIDrafts it={it} schema={props.schema} collection={name} />
      </Show>
      <Show when={it.error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={it.original()} fallback={<Show when={!it.error()}><Loading kind="form" /></Show>}>
        <form onSubmit={e => e.preventDefault()} aria-label={t("Item")}
          onFocusIn={e => focusField((e.target as HTMLElement).closest<HTMLElement>("[data-field]")?.dataset.field)}
          onFocusOut={e => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) focusField(undefined); }}>
          <Fields list={top()} />
        </form>
      </Show>
    </div>
  );
}

/** Machine translations from a batch job, waiting for an editor (AI-3). */
function AIDrafts(props: { it: ItemState; schema: Schema; collection: string }) {
  type Draft = { id: number; language: string; data: Item };
  const [drafts, setDrafts] = createSignal<Draft[]>([]);
  createEffect(() => props.it.itemKey(), key => {
    if (!key) return;
    get<Draft[]>("/ai/drafts", { collection: props.collection, item: key }).then(setDrafts, () => setDrafts([]));
  });
  const field = () => props.it.fields().find(f => (f.meta?.special ?? []).includes("translations"));
  async function apply(d: Draft) {
    const f = field();
    const rel = f && relation(props.schema, props.collection, f);
    if (!f || !rel || rel.kind !== "translations") return;
    const lf = rel.languageField;
    props.it.setEdited(e => {
      const rows = Array.isArray(e[f.field]) ? (e[f.field] as Item[]) : [];
      const existing = rows.find(r => String(r[lf]) === d.language);
      const next = existing ? rows.map(r => (r === existing ? { ...r, ...d.data } : r)) : [...rows, { [lf]: d.language, ...d.data }];
      return { ...e, [f.field]: next };
    });
    markAIAssisted(props.collection, props.it.itemKey()!);
    await request(`/ai/drafts/${d.id}`, { method: "PATCH", body: { status: "applied" } }).catch(() => undefined);
    setDrafts(list => list.filter(x => x.id !== d.id));
  }
  async function dismiss(d: Draft) {
    await request(`/ai/drafts/${d.id}`, { method: "PATCH", body: { status: "dismissed" } }).catch(() => undefined);
    setDrafts(list => list.filter(x => x.id !== d.id));
  }
  return (
    <For each={drafts()}>{d => (
      <div class="notice" data-kind="info" role="status">
        <Icon name="translate" />
        <div class="flex flex-wrap items-center gap-3">
          <span>{t("A machine translation for {language} is ready. Applying it puts it in the form; review it, then save.", { language: d.language })}</span>
          <button type="button" class="btn btn-secondary" onClick={() => void apply(d)}>{t("Apply")}</button>
          <button type="button" class="btn btn-outline" onClick={() => void dismiss(d)}>{t("Dismiss")}</button>
        </div>
      </div>
    )}</For>
  );
}

/** Who else has this item open. */
function Viewers(props: { users: Viewer[] }) {
  const initials = (n: string) => n.split(/\s+/).filter(Boolean).slice(0, 2).map(w => w[0]!.toUpperCase()).join("");
  return (
    <div class="flex items-center gap-2 text-fg-subdued">
      <span>{t("Also here:")}</span>
      <ul class="flex gap-1 m-0 p-0 list-none" aria-label={t("People viewing this item")}>
        <For each={props.users}>{u => (
          <li class="avatar" title={u.name}><span aria-hidden="true">{initials(u.name)}</span><span class="sr-only">{u.name}</span></li>
        )}</For>
      </ul>
    </div>
  );
}

function summary(v: unknown): string {
  if (v === null || v === undefined || v === "") return t("empty");
  if (typeof v === "object") return Array.isArray(v) ? t("{n} items", { n: v.length }) : t("a related item");
  const s = String(v);
  return s.length > 60 ? s.slice(0, 60) + "…" : s;
}

export function itemTitle(it: ItemState, collection: Collection): string {
  if (it.isNew()) return t("Creating item");
  const o = it.original();
  return o ? tx(rowTitle(o, collection, it.fields().find(f => f.field === it.pk()))) : t("Item");
}
