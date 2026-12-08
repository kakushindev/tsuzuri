import { createEffect, createMemo, createSignal, For, onCleanup, onSettled, Show, untrack } from "solid-js";
import { DropdownMenu } from "@kobalte/core/dropdown-menu";
import { ContentFilters } from "../components/ContentFilters.tsx";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Select } from "../components/Select.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice, Loading } from "../components/Notice.tsx";
import { SortHandle } from "../components/SortHandle.tsx";
import { toast } from "../components/Toast.tsx";
import { API, ApiError, get, request } from "../lib/api.ts";
import {
  columnTemplate, defaultView, listQuery, moveSort, pageSizes, primaryKey, rangeText, relationOf, type Layout, type View,
} from "../lib/browse.ts";
import { canWrite, collectionFields, contentPath, fieldLabel, itemsPath, rowTitle } from "../lib/content.ts";
import { renderTemplate, show } from "../lib/display.ts";
import { thumbURL } from "../lib/files.ts";
import { lang, t } from "../lib/i18n.ts";
import { subscribe } from "../lib/realtime.ts";
import { aiStatus } from "../lib/ai.ts";
import { ManualFlows } from "./Flows.tsx";
import { location, navigate } from "../lib/router.ts";
import { displayName, type Collection, type Field, type Schema } from "../lib/schema.ts";
import { project, state } from "../lib/session.ts";

type Row = Record<string, unknown>;
type Preset = { id: number; bookmark: string | null; layout: Layout; layout_query: Record<string, unknown> | null; layout_options: Record<string, unknown> | null;
  filter: Record<string, unknown> | null; search: string | null; refresh_interval: number | null; icon: string; color: string | null; user: string | null; role: string | null };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const me = () => { const s = state(); return s.kind === "ready" ? s.me.id : ""; };

function toView(base: View, p: Preset | undefined): View {
  if (!p) return base;
  const q = (p.layout_query?.[p.layout] ?? {}) as Partial<View>;
  return { ...base, layout: p.layout ?? base.layout, fields: q.fields?.length ? q.fields : base.fields, sort: q.sort ?? base.sort,
    limit: q.limit ?? base.limit, spacing: (q.spacing as View["spacing"]) ?? base.spacing, filter: (p.filter as View["filter"]) ?? null,
    search: p.search ?? "", options: (p.layout_options?.[p.layout] as Record<string, unknown>) ?? {} };
}

function fromView(v: View, previous: Preset | undefined) {
  return {
    layout: v.layout,
    layout_query: { ...(previous?.layout_query ?? {}), [v.layout]: { fields: v.fields, sort: v.sort, limit: v.limit, spacing: v.spacing } },
    layout_options: { ...(previous?.layout_options ?? {}), [v.layout]: v.options },
    filter: v.filter, search: v.search || null,
  };
}

export function useBrowse(schema: () => Schema, collection: () => Collection) {
  const name = () => collection().collection;
  const bookmarkId = () => new URL(location(), "http://x").searchParams.get("bookmark");
  const [view, setView] = createSignal<View>(defaultView(schema(), name()));
  const [preset, setPreset] = createSignal<Preset | undefined>();
  const [ready, setReady] = createSignal(false);
  const [rows, setRows] = createSignal<Row[] | undefined>();
  const [total, setTotal] = createSignal<number | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [loading, setLoading] = createSignal(false);
  const [refresh, setRefresh] = createSignal(0);
  const [interval, setIntervalSecs] = createSignal<number | null>(null);
  const [selected, setSelected] = createSignal<string[]>([]);

  // The saved view (or a bookmark from ?bookmark=).
  createEffect(() => [name(), bookmarkId()] as const, ([c, b]) => {
    setReady(false);
    const base = defaultView(schema(), c);
    const filter = b ? { id: { _eq: b } } : { _and: [{ user: { _eq: me() } }, { collection: { _eq: c } }, { bookmark: { _null: true } }] };
    get<Preset[]>("/presets", { filter: JSON.stringify(filter), limit: 1 }).then(list => {
      setPreset(b ? undefined : list[0]);
      setView({ ...toView(base, list[0]), page: 1 });
      setIntervalSecs(list[0]?.refresh_interval ?? null);
      setReady(true);
    }, () => { setView(base); setReady(true); });
  });

  // Load a page whenever the view changes.
  let current: AbortController | undefined;
  createEffect(() => ({ v: view(), r: refresh(), ok: ready() }), ({ v, ok }) => {
    if (!ok) return;
    current?.abort();
    const ac = new AbortController();
    current = ac;
    setLoading(true);
    request<Row[]>(itemsPath(name()), { query: listQuery(schema(), collection(), v), signal: ac.signal }).then(res => {
      setRows(res.data);
      setTotal(res.meta.pagination?.total);
      setError(undefined);
    }, e => { if ((e as Error).name !== "AbortError") setError(errorText(e)); }).finally(() => { if (current === ac) setLoading(false); });
  });

  // Save the view automatically (debounced), unless a bookmark is open.
  let timer: number | undefined;
  createEffect(() => ({ v: view(), ok: ready() }), ({ v, ok }) => {
    if (!ok || bookmarkId()) return;
    window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      const p = untrack(preset);
      const body = { ...fromView(v, p), refresh_interval: untrack(interval) };
      const save = p ? request<Preset>(`/presets/${p.id}`, { method: "PATCH", body })
        : request<Preset>("/presets", { method: "POST", body: { ...body, user: me(), collection: name() } });
      save.then(r => setPreset(r.data), () => undefined);
    }, 600);
  });

  // Auto refresh.
  createEffect(() => interval(), secs => {
    if (!secs) return;
    const id = window.setInterval(() => setRefresh(n => n + 1), secs * 1000);
    return () => window.clearInterval(id);
  });
  // Live: refresh shortly after anyone commits a change (API-4).
  let liveTimer: number | undefined;
  createEffect(() => name(), c => {
    const off = subscribe(c, e => {
      if (e.event === "init") return;
      window.clearTimeout(liveTimer);
      liveTimer = window.setTimeout(() => setRefresh(n => n + 1), 300);
    }, { query: { fields: primaryKey(schema(), c)?.field ?? "id", limit: 1 } });
    return off;
  });
  onCleanup(() => { window.clearTimeout(timer); window.clearTimeout(liveTimer); current?.abort(); });

  const update = (patch: Partial<View>) => setView(v => ({ ...v, page: "page" in patch ? patch.page! : 1, ...patch }));
  return { view, update, rows, total, error, loading, reload: () => setRefresh(n => n + 1), preset, interval, setInterval: setIntervalSecs, bookmarkId,
    selected, setSelected };
}

type Browse = ReturnType<typeof useBrowse>;

/** Header actions: search, filter, count, create. */
export function BrowseActions(props: { b: Browse; schema: Schema; collection: Collection }) {
  return (
    <>
      <Show when={canWrite(props.collection.collection, "create")}>
        <a class="btn btn-primary btn-round btn-labelled" href={contentPath(props.collection.collection) + "?create=1"} aria-label={t("Create item")}><Icon name="add" /><span class="btn-label">{t("Create item")}</span></a>
      </Show>
    </>
  );
}

export function BrowseBody(props: { b: Browse; schema: Schema; collection: Collection }) {
  const b = props.b;
  const name = () => props.collection.collection;
  const pk = () => primaryKey(props.schema, name())?.field ?? "id";
  const fields = createMemo(() => collectionFields(props.schema, name()));
  const fieldOf = (f: string) => fields().find(x => x.field === f);
  const [selected, setSelected] = [b.selected, b.setSelected];
  // AI-3: a background job writes drafts; editors apply them on each item.
  const [aiMessage, setAIMessage] = createSignal("");
  async function translateSelected() {
    try {
      await request("/ai/translate/batch", { method: "POST", body: { collection: name(), keys: selected(), from: project()?.default_language ?? "en-US" } });
      setAIMessage(t("Translating {n} items. You'll get a notification when the drafts are ready to review.", { n: selected().length }));
    } catch (e) { setAIMessage(errorText(e)); }
  }
  const [confirm, setConfirm] = createSignal<"delete" | "archive" | "unarchive" | undefined>();
  const [batchEdit, setBatchEdit] = createSignal(false);
  const [actionError, setActionError] = createSignal<string | undefined>();
  const keyOf = (r: Row) => String(r[pk()]);
  const archive = props.collection.meta?.archive_field;
  let searchTimer: number | undefined;
  onCleanup(() => window.clearTimeout(searchTimer));
  const columnChoices = () => collectionFields(props.schema, name()).filter(f => f.type !== "alias" || ["o2m", "m2m", "files", "translations"].some(s => f.meta?.special?.includes(s)));
  const sortField = () => props.collection.meta?.sort_field;
  const manual = () => !!sortField() && b.view().sort.length === 0 && canWrite(name(), "update");

  createEffect(() => b.rows(), () => { setSelected([]); });

  async function batch(kind: "delete" | "archive" | "unarchive") {
    setConfirm(undefined);
    try {
      if (kind === "delete") await request(itemsPath(name()), { method: "DELETE", body: selected() });
      else await request(itemsPath(name()), { method: "PATCH", body: { keys: selected(),
        data: { [archive!]: kind === "archive" ? props.collection.meta!.archive_value : props.collection.meta!.unarchive_value } } });
      b.reload();
    } catch (e) {
      setActionError(errorText(e));
    }
  }

  async function move(from: number, to: number) {
    const body = moveSort(b.rows() ?? [], from, to, pk(), sortField()!);
    if (!body.length) return;
    try {
      await request(itemsPath(name()), { method: "PATCH", body });
      b.reload();
    } catch (e) {
      setActionError(errorText(e));
    }
  }

  // A related item's name opens a sheet with its data.
  const [peek, setPeek] = createSignal<{ collection: string; key: string; title: string } | undefined>();
  const related = (r: Row, f: string) => {
    const rel = relationOf(props.schema, name(), f), v = r[f];
    if (rel?.kind !== "m2o" || rel.related.startsWith("tsuzuri_") || !v || typeof v !== "object") return undefined;
    const key = (v as Row)[primaryKey(props.schema, rel.related)?.field ?? "id"];
    return key === undefined || key === null ? undefined : { collection: rel.related, key: String(key) };
  };
  const cell = (r: Row, f: string, link = true) => {
    const field = fieldOf(f);
    const s = field ? show(field, r[f], columnTemplate(props.schema, name(), f)) : { text: String(r[f] ?? "—") };
    const to = link ? related(r, f) : undefined;
    if (to && !s.empty) return (
      <button type="button" class="cell-link" aria-haspopup="dialog" onClick={() => setPeek({ ...to, title: s.text })}>
        <span class="truncate">{s.text}</span><Icon name="arrow_outward" size={14} />
      </button>
    );
    return (
      <Show when={s.labels} fallback={
        <span class={"cell-value" + (s.empty ? " text-fg-subdued" : "")} data-icon={s.icon} title={s.text.length > 40 ? s.text : undefined}>
          <Show when={s.icon}><Icon name={s.icon!} size={16} /></Show>
          <Show when={s.color}><span class="inline-block size-3 rounded-full me-1 align-middle border border-line" style={{ background: s.color }} /></Show>
          {s.text}
        </span>
      }>
        <span class="flex flex-wrap gap-1">
          <For each={s.labels}>{l => <span class="chip" style={l.color ? { "--chip": l.color } : undefined}>{l.text}</span>}</For>
        </span>
      </Show>
    );
  };

  const toggleSort = (f: string) => {
    const s = b.view().sort[0];
    b.update({ sort: s === f ? ["-" + f] : s === "-" + f ? [] : [f] });
  };
  const ariaSort = (f: string) => (b.view().sort[0] === f ? "ascending" : b.view().sort[0] === "-" + f ? "descending" : undefined);

  return (
    <div class="grid gap-3">
      <div class="table-toolbar">
        <div class="search-field">
          <Icon name="search" />
          <label class="sr-only" for="browse-search">{t("Search items")}</label>
          <input id="browse-search" type="search" class="input" placeholder={t("Search…")} value={b.view().search}
            onInput={e => { const v = e.currentTarget.value; window.clearTimeout(searchTimer); searchTimer = window.setTimeout(() => b.update({ search: v }), 300); }} />
        </div>
        <ContentFilters schema={props.schema} collection={name()} value={b.view().filter} onApply={f => b.update({ filter: f ?? null })} />
        <Show when={b.view().layout === "tabular"}>
          <DropdownMenu placement="bottom-start">
            <DropdownMenu.Trigger class="btn btn-secondary"><Icon name="view_column" />{t("Columns")}</DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content class="popover column-menu">
                <For each={columnChoices()}>
                  {c => (
                    <DropdownMenu.CheckboxItem class="menu-item" closeOnSelect={false} checked={b.view().fields.includes(c.field)}
                      disabled={b.view().fields.length === 1 && b.view().fields[0] === c.field}
                      onChange={on => b.update({ fields: columnChoices().map(x => x.field).filter(x => x === c.field ? on : b.view().fields.includes(x)), page: b.view().page })}>
                      <span class="menu-check"><DropdownMenu.ItemIndicator><Icon name="check" /></DropdownMenu.ItemIndicator></span>
                      <span class="truncate">{fieldLabel(c)}</span>
                    </DropdownMenu.CheckboxItem>
                  )}
                </For>
                <DropdownMenu.Separator class="menu-separator" />
                <DropdownMenu.Item class="menu-item" onSelect={() => b.update({ fields: defaultView(props.schema, name()).fields, page: b.view().page })}>
                  <Icon name="restart_alt" />{t("Reset columns")}
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu>
        </Show>
        <Show when={archive && props.collection.meta?.archive_value}>
          <label class="flex items-center gap-2 row-control">
            <input type="checkbox" checked={b.view().archived} onChange={e => b.update({ archived: e.currentTarget.checked })} />
            {t("Show archived items")}
          </label>
        </Show>
        <span class="flex-1" />
        <Show when={selected().length > 0}>
          <span class="font-medium text-fg-accent whitespace-nowrap" role="status">{t("{n} selected", { n: selected().length })}</span>
          <Show when={canWrite(name(), "update")}>
            <button type="button" class="btn btn-secondary" onClick={() => setBatchEdit(true)}><Icon name="edit" />{t("Edit")}</button>
            <Show when={archive && props.collection.meta?.archive_value}>
              <button type="button" class="btn btn-secondary" onClick={() => setConfirm(b.view().archived ? "unarchive" : "archive")}>
                <Icon name={b.view().archived ? "unarchive" : "archive"} />{b.view().archived ? t("Unarchive") : t("Archive")}</button>
            </Show>
          </Show>
          <Show when={canWrite(name(), "delete")}>
            <button type="button" class="btn btn-danger" onClick={() => setConfirm("delete")}><Icon name="delete" />{t("Delete")}</button>
          </Show>
          <Show when={aiStatus()?.translation.enabled && fields().some(f => (f.meta?.special ?? []).includes("translations"))}>
            <button type="button" class="btn btn-outline" onClick={() => void translateSelected()}><Icon name="translate" />{t("Translate missing languages")}</button>
          </Show>
        </Show>
        <div role="status" aria-live="polite" class="basis-full empty:hidden">{aiMessage()}</div>
      </div>
      <Show when={b.error() ?? actionError()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={b.rows()} fallback={<Loading />}>
        {list => (
          <Show when={list().length} fallback={
            <EmptyState icon="inbox" title={b.view().search || b.view().filter ? t("No items match") : t("No items")}
              action={canWrite(name(), "create") && !b.view().search && !b.view().filter ? <a class="btn btn-primary" href={contentPath(name()) + "?create=1"}>{t("Create item")}</a> : undefined}>
              {b.view().search || b.view().filter ? t("Try a different search or filter.") : t("Items you create show up here.")}
            </EmptyState>
          }>
            <div aria-busy={b.loading() ? "true" : "false"}>
              <Show when={b.view().layout === "tabular"}>
                <div class="overflow-x-auto card">
                  <table class="w-full border-collapse data-table" data-spacing={b.view().spacing}>
                    <caption class="sr-only">{t("Items")}</caption>
                    <thead class="sticky top-0 bg-bg">
                      <tr class="border-b border-line">
                        <th scope="col" class="w-11 p-2">
                          <input type="checkbox" aria-label={t("Select all on this page")}
                            ref={el => createEffect(() => selected().length > 0 && selected().length < list().length, some => { el.indeterminate = some; })}
                            checked={selected().length === list().length} onChange={e => setSelected(e.currentTarget.checked ? list().map(keyOf) : [])} />
                        </th>
                        <Show when={manual()}><th scope="col" class="sort-cell"><span class="sr-only">{t("Order")}</span></th></Show>
                        <For each={b.view().fields}>
                          {f => (
                            <th scope="col" class="text-start p-2 whitespace-nowrap" aria-sort={ariaSort(f)}>
                              <button type="button" class="bg-transparent border-0 p-0 font-semibold text-fg-accent cursor-pointer inline-flex items-center gap-1 min-h-6"
                                onClick={() => toggleSort(f)}>
                                {fieldOf(f) ? fieldLabel(fieldOf(f)!) : f}
                                <Icon name={ariaSort(f) === "ascending" ? "arrow_upward" : ariaSort(f) === "descending" ? "arrow_downward" : "unfold_more"} size={14} />
                              </button>
                            </th>
                          )}
                        </For>
                      </tr>
                    </thead>
                    <tbody>
                      <For each={list()}>
                        {(r, i) => (
                          <tr class="border-b border-line-subdued" data-sort-item data-selected={selected().includes(keyOf(r)) ? "" : undefined}>
                            <td class="p-2"><input type="checkbox" aria-label={t("Select {item}", { item: rowTitle(r, props.collection, fieldOf(pk())) })}
                              checked={selected().includes(keyOf(r))} onChange={e => setSelected(s => e.currentTarget.checked ? [...s, keyOf(r)] : s.filter(k => k !== keyOf(r)))} /></td>
                            <Show when={manual()}>
                              <td class="sort-cell">
                                <SortHandle id={`sort-${keyOf(r)}`} index={i()} count={list().length} name={rowTitle(r, props.collection, fieldOf(pk()))} onMove={move} />
                              </td>
                            </Show>
                            <For each={b.view().fields}>
                              {(f, j) => (
                                <td class="p-2 max-w-80 truncate">
                                  <Show when={j() === 0} fallback={cell(r, f)}>
                                    <a class="text-fg-accent font-semibold" href={contentPath(name(), keyOf(r))}>{cell(r, f, false)}</a>
                                  </Show>
                                </td>
                              )}
                            </For>
                          </tr>
                        )}
                      </For>
                    </tbody>
                  </table>
                </div>
              </Show>
              <Show when={b.view().layout === "cards"}><Cards b={b} rows={list()} collection={props.collection} schema={props.schema} /></Show>
              <Show when={b.view().layout === "calendar"}><Calendar b={b} rows={list()} collection={props.collection} schema={props.schema} /></Show>
              <Show when={b.view().layout === "kanban"}><Kanban b={b} rows={list()} collection={props.collection} schema={props.schema} /></Show>
            </div>
            <Pagination b={b} />
          </Show>
        )}
      </Show>
      <Confirm open={confirm() !== undefined} onOpenChange={o => { if (!o) setConfirm(undefined); }}
        title={confirm() === "delete" ? t("Delete {n} items?", { n: selected().length }) : confirm() === "archive" ? t("Archive {n} items?", { n: selected().length }) : t("Unarchive {n} items?", { n: selected().length })}
        body={confirm() === "delete" ? t("This can't be undone.") : t("You can change this back later.")}
        action={confirm() === "delete" ? t("Delete") : confirm() === "archive" ? t("Archive") : t("Unarchive")}
        onConfirm={() => void batch(confirm()!)} />
      <Show when={peek()} keyed>{p => <Peek schema={props.schema} collection={p.collection} itemKey={p.key} title={p.title} onClose={() => setPeek(undefined)} />}</Show>
      <Show when={batchEdit()}>
        <BatchEdit fields={fields().filter(f => f.schema && !f.schema.is_primary_key && !f.meta?.readonly && !f.schema.is_unique)}
          keys={selected()} collection={name()} onClose={() => setBatchEdit(false)} onSaved={() => { setBatchEdit(false); b.reload(); }} />
      </Show>
    </div>
  );
}

/** A read-only sheet with one related item's data, and a way to open it in full. */
function Peek(props: { schema: Schema; collection: string; itemKey: string; title: string; onClose: () => void }) {
  const [item, setItem] = createSignal<Row | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const fields = () => collectionFields(props.schema, props.collection).filter(f => f.type !== "alias" && !f.meta?.hidden);
  const about = () => props.schema.collections.find(c => c.collection === props.collection);
  onSettled(() => { get<Row>(itemsPath(props.collection) + "/" + encodeURIComponent(props.itemKey)).then(setItem, e => setError(errorText(e))); });
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={props.title} crumb={displayName(props.collection, about()?.meta?.translations, lang())} width="min(480px, 100vw)">
      <div class="grid gap-5">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <Show when={item()} fallback={<Show when={!error()}><Loading kind="form" /></Show>}>
          {it => (
            <dl class="peek-list">
              <For each={fields()}>
                {f => { const s = show(f, it()[f.field], columnTemplate(props.schema, props.collection, f.field)); return (
                  <div><dt>{fieldLabel(f)}</dt><dd class={s.empty ? "text-fg-subdued" : ""}>
                    <Show when={s.labels} fallback={s.text}><span class="flex flex-wrap gap-1"><For each={s.labels}>{l => <span class="chip" style={l.color ? { "--chip": l.color } : undefined}>{l.text}</span>}</For></span></Show>
                  </dd></div>
                ); }}
              </For>
            </dl>
          )}
        </Show>
        <div><a class="btn btn-secondary" href={contentPath(props.collection, props.itemKey)}><Icon name="open_in_new" />{t("Open item")}</a></div>
      </div>
    </Drawer>
  );
}

/** Range, page size and page controls under any list. */
function Pagination(props: { b: Browse }) {
  const v = () => props.b.view();
  const pages = () => Math.max(1, Math.ceil((props.b.total() ?? 0) / v().limit));
  const range = () => rangeText(v().page, v().limit, props.b.rows()?.length ?? 0, props.b.total());
  const go = (page: number) => props.b.update({ page: Math.min(pages(), Math.max(1, page)) });
  return (
    <nav class="pager" aria-label={t("Pagination")}>
      <span class="pager-range" role="status" aria-live="polite">{t("{from}–{to} of {total} items", { from: range().from, to: range().to, total: range().total ?? "?" })}</span>
      <Select compact class="pager-size" aria-label={t("Per page")} value={String(v().limit)} onChange={x => props.b.update({ limit: Number(x) })}
        options={pageSizes.map(n => ({ value: String(n), text: t("{n} per page", { n }) }))} />
      <div class="pager-buttons">
        <button type="button" class="btn-icon" aria-label={t("Previous")} title={t("Previous")} disabled={v().page <= 1} onClick={() => go(v().page - 1)}><Icon name="chevron_left" /></button>
        <span class="pager-page" title={t("Page {page} of {pages}", { page: v().page, pages: pages() })}>
          <span class="sr-only">{t("Page {page} of {pages}", { page: v().page, pages: pages() })}</span>
          <span aria-hidden="true">{v().page} / {pages()}</span>
        </span>
        <button type="button" class="btn-icon" aria-label={t("Next")} title={t("Next")} disabled={v().page >= pages()} onClick={() => go(v().page + 1)}><Icon name="chevron_right" /></button>
      </div>
    </nav>
  );
}

function Cards(props: { b: Browse; rows: Row[]; collection: Collection; schema: Schema }) {
  const pk = () => primaryKey(props.schema, props.collection.collection)?.field ?? "id";
  const subtitle = () => props.b.view().options.subtitle as string | undefined;
  const imageOf = (r: Row) => {
    const f = props.b.view().options.imageField as string | undefined;
    const v = f ? r[f] : undefined;
    const id = v && typeof v === "object" ? (v as Row).id : v;
    return typeof id === "string" && id ? id : undefined;
  };
  return (
    <ul class="list-none m-0 p-0 grid gap-4 grid-cols-[repeat(auto-fill,minmax(200px,1fr))]">
      <For each={props.rows}>
        {r => (
          <li class="card overflow-hidden">
            <a class="grid no-underline text-fg-accent" href={contentPath(props.collection.collection, String(r[pk()]))}>
              <Show when={imageOf(r)} fallback={<div class="aspect-square grid place-items-center bg-bg-normal text-fg-subdued"><Icon name={props.collection.meta?.icon ?? "image"} size={48} /></div>}>
                {id => <img class="aspect-square w-full object-cover bg-bg-normal" src={thumbURL(id(), 400)} alt="" loading="lazy" />}
              </Show>
              <div class="p-3 grid gap-1">
                <strong class="truncate">{rowTitle(r, props.collection, undefined)}</strong>
                <Show when={subtitle()}><span class="text-fg-subdued text-xs truncate">{renderTemplate(subtitle()!, r)}</span></Show>
              </div>
            </a>
          </li>
        )}
      </For>
    </ul>
  );
}

function dateFields(schema: Schema, collection: string) {
  return collectionFields(schema, collection).filter(f => ["date", "dateTime", "timestamp"].includes(f.type));
}

function Calendar(props: { b: Browse; rows: Row[]; collection: Collection; schema: Schema }) {
  const name = props.collection.collection;
  const field = () => (props.b.view().options.dateField as string) || dateFields(props.schema, name)[0]?.field;
  const [month, setMonth] = createSignal(new Date(new Date().getFullYear(), new Date().getMonth(), 1));
  const pk = () => primaryKey(props.schema, name)?.field ?? "id";
  const days = createMemo(() => {
    const first = month(), start = new Date(first);
    start.setDate(1 - ((first.getDay() + 6) % 7));
    return Array.from({ length: 42 }, (_, i) => { const d = new Date(start); d.setDate(start.getDate() + i); return d; });
  });
  const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
  const on = (d: Date) => props.rows.filter(r => typeof r[field()!] === "string" && iso(new Date(r[field()!] as string)) === iso(d));
  return (
    <Show when={field()} fallback={<Notice>{t("Add a date field to this collection to use the calendar.")}</Notice>}>
      <div class="grid gap-3">
        <div class="flex items-center gap-2">
          <button type="button" class="btn-icon" aria-label={t("Previous month")} onClick={() => setMonth(m => new Date(m.getFullYear(), m.getMonth() - 1, 1))}><Icon name="chevron_left" /></button>
          <h2 class="text-base font-semibold" aria-live="polite">{month().toLocaleDateString(lang(), { month: "long", year: "numeric" })}</h2>
          <button type="button" class="btn-icon" aria-label={t("Next month")} onClick={() => setMonth(m => new Date(m.getFullYear(), m.getMonth() + 1, 1))}><Icon name="chevron_right" /></button>
          <p class="text-fg-subdued text-xs m-0">{t("Showing items on this page of results.")}</p>
        </div>
        <div class="grid grid-cols-7 gap-px bg-line border border-line" role="grid" aria-label={t("Calendar")}>
          <For each={days()}>
            {d => (
              <div role="gridcell" class={"bg-bg min-h-24 p-1 " + (d.getMonth() !== month().getMonth() ? "text-fg-subdued" : "")}>
                <div class="text-xs">{d.getDate()}</div>
                <For each={on(d)}>{r => <a class="chip block truncate" href={contentPath(name, String(r[pk()]))}>{rowTitle(r, props.collection, undefined)}</a>}</For>
              </div>
            )}
          </For>
        </div>
      </div>
    </Show>
  );
}

function Kanban(props: { b: Browse; rows: Row[]; collection: Collection; schema: Schema }) {
  const name = props.collection.collection;
  const candidates = () => collectionFields(props.schema, name).filter(f => Array.isArray(f.meta?.options?.choices) && f.schema);
  const field = () => candidates().find(f => f.field === props.b.view().options.groupField) ?? candidates()[0];
  const choices = () => ((field()?.meta?.options?.choices ?? []) as Array<{ text: string; value: string }>);
  const pk = () => primaryKey(props.schema, name)?.field ?? "id";
  const [error, setError] = createSignal<string | undefined>();
  const [dragging, setDragging] = createSignal<Row | undefined>();
  const [over, setOver] = createSignal<string | undefined>();
  const writable = () => canWrite(name, "update");
  async function moveTo(r: Row, value: string) {
    try {
      await request(itemsPath(name, String(r[pk()])), { method: "PATCH", body: { [field()!.field]: value || null } });
      props.b.reload();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Show when={field()} fallback={<Notice>{t("Add a dropdown field with choices to group items on a board.")}</Notice>}>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <div class="board">
        <For each={[...choices(), { text: t("None"), value: "" }]}>
          {col => {
            const items = () => props.rows.filter(r => String(r[field()!.field] ?? "") === col.value);
            return (
              <section class="board-column" aria-label={col.text} data-over={over() === col.value && dragging() ? "" : undefined}
                onDragOver={e => { if (!dragging()) return; e.preventDefault(); if (e.dataTransfer) e.dataTransfer.dropEffect = "move"; setOver(col.value); }}
                onDragLeave={e => { if (!e.currentTarget.contains(e.relatedTarget as globalThis.Node | null)) setOver(undefined); }}
                onDrop={e => {
                  e.preventDefault();
                  const r = dragging();
                  setDragging(undefined); setOver(undefined);
                  if (r && String(r[field()!.field] ?? "") !== col.value) void moveTo(r, col.value);
                }}>
                <h3 class="text-sm font-semibold m-0 px-1">{col.text} <span class="text-fg">({items().length})</span></h3>
                {/* Keyed by primary key: a reload keeps each card, and an open select stays open. */}
                <For each={items()} keyed={r => String(r[pk()])}>
                  {r => (
                    <div class="card board-card" draggable={writable() ? "true" : "false"} data-dragging={dragging() === r() ? "" : undefined}
                      onDragStart={e => { setDragging(r()); if (e.dataTransfer) { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", String(r()[pk()])); } }}
                      onDragEnd={() => { setDragging(undefined); setOver(undefined); }}>
                      <a class="font-semibold text-fg-accent" draggable={false} href={contentPath(name, String(r()[pk()]))}>{rowTitle(r(), props.collection, undefined)}</a>
                      <Show when={writable()}>
                        <Select compact aria-label={t("Move {item} to", { item: rowTitle(r(), props.collection, undefined) })}
                          value={col.value} onChange={v => void moveTo(r(), v)} options={[...choices(), { text: t("None"), value: "" }]} />
                      </Show>
                    </div>
                  )}
                </For>
              </section>
            );
          }}
        </For>
      </div>
    </Show>
  );
}

function BatchEdit(props: { fields: Field[]; keys: string[]; collection: string; onClose: () => void; onSaved: () => void }) {
  const [field, setField] = createSignal(props.fields[0]?.field ?? "");
  const [value, setValue] = createSignal("");
  const [error, setError] = createSignal<string | undefined>();
  async function save() {
    const f = props.fields.find(x => x.field === field());
    if (!f) return;
    let v: unknown = value() === "" ? null : value();
    if (f.type === "boolean") v = value() === "true";
    if (f.type === "json" && value()) { try { v = JSON.parse(value()); } catch { setError(t("Not valid JSON yet.")); return; } }
    try {
      await request(itemsPath(props.collection), { method: "PATCH", body: { keys: props.keys, data: { [f.field]: v } } });
      props.onSaved();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("Edit {n} items", { n: props.keys.length })} onConfirm={() => void save()} width="min(560px, 100vw)">
      <div class="grid gap-6">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <SelectField label={t("Field")} value={field()} onChange={setField} options={props.fields.map(f => ({ value: f.field, text: fieldLabel(f) }))} />
        <TextField label={t("New value")} value={value()} onInput={setValue} hint={t("Every selected item gets this value. Leave empty to clear it.")} />
      </div>
    </Drawer>
  );
}

/** Sidebar sections for a collection: layout options, bookmarks, auto refresh, import and export. */
export function browseSidebar(b: Browse, schema: Schema, collection: Collection) {
  const name = collection.collection;
  return [
    { id: "layout", icon: "view_quilt", title: t("Layout options"), open: true, body: <LayoutOptions b={b} schema={schema} collection={collection} /> },
    { id: "bookmarks", icon: "bookmark", title: t("Bookmarks"), body: <Bookmarks b={b} collection={name} /> },
    { id: "refresh", icon: "refresh", title: t("Auto refresh"), body: (
      <SelectField label={t("Refresh every")} value={String(b.interval() ?? "")} onChange={v => b.setInterval(v ? Number(v) : null)}
        options={[{ value: "", text: t("Don't refresh") }, { value: "10", text: t("10 seconds") }, { value: "30", text: t("30 seconds") },
          { value: "60", text: t("1 minute") }, { value: "300", text: t("5 minutes") }]} />
    ) },
    { id: "export", icon: "import_export", title: t("Import and export"), body: <ImportExport b={b} schema={schema} collection={collection} /> },
    { id: "flows", icon: "bolt", title: t("Automations"), body: <ManualFlows collection={name} keys={b.selected} onDone={b.reload} /> },
  ];
}

function LayoutOptions(props: { b: Browse; schema: Schema; collection: Collection }) {
  const name = props.collection.collection;
  const v = () => props.b.view();
  const fields = () => collectionFields(props.schema, name).filter(f => f.type !== "alias" || ["o2m", "m2m", "files", "translations"].some(s => f.meta?.special?.includes(s)));
  const setOpt = (k: string, val: unknown) => props.b.update({ options: { ...v().options, [k]: val }, page: v().page });
  return (
    <div class="grid gap-4">
      <SelectField label={t("Layout")} value={v().layout} onChange={l => props.b.update({ layout: l as Layout })} options={[
        { value: "tabular", text: t("Table") }, { value: "cards", text: t("Cards") }, { value: "calendar", text: t("Calendar") }, { value: "kanban", text: t("Kanban") }]} />
      <Show when={v().layout === "tabular"}>
        <SelectField label={t("Spacing")} value={v().spacing} onChange={s => props.b.update({ spacing: s as View["spacing"], page: v().page })} options={[
          { value: "compact", text: t("Compact") }, { value: "cozy", text: t("Cozy") }, { value: "comfortable", text: t("Comfortable") }]} />
      </Show>
      <Show when={v().layout === "cards"}>
        <SelectField label={t("Image field")} value={(v().options.imageField as string) ?? ""} onChange={x => setOpt("imageField", x)}
          options={[{ value: "", text: t("None") }, ...collectionFields(props.schema, name).filter(f => props.schema.relations.some(r => r.collection === name && r.field === f.field && r.related_collection === "tsuzuri_files"))
            .map(f => ({ value: f.field, text: fieldLabel(f) }))]} />
        <TextField label={t("Subtitle")} mono value={(v().options.subtitle as string) ?? ""} onInput={x => setOpt("subtitle", x)} hint={t("A template, for example {example}.", { example: "{{date_created}}" })} />
      </Show>
      <Show when={v().layout === "calendar"}>
        <SelectField label={t("Date field")} value={(v().options.dateField as string) ?? ""} onChange={x => setOpt("dateField", x)}
          options={dateFields(props.schema, name).map(f => ({ value: f.field, text: fieldLabel(f) }))} />
      </Show>
      <Show when={v().layout === "kanban"}>
        <SelectField label={t("Group by")} value={(v().options.groupField as string) ?? ""} onChange={x => setOpt("groupField", x)}
          options={collectionFields(props.schema, name).filter(f => Array.isArray(f.meta?.options?.choices)).map(f => ({ value: f.field, text: fieldLabel(f) }))} />
      </Show>
    </div>
  );
}

function Bookmarks(props: { b: Browse; collection: string }) {
  const [list, setList] = createSignal<Preset[]>([]);
  const [name, setName] = createSignal("");
  const [error, setError] = createSignal<string | undefined>();
  const load = () => get<Preset[]>("/presets", { filter: JSON.stringify({ collection: { _eq: props.collection }, bookmark: { _nnull: true } }), sort: "bookmark", limit: 200 })
    .then(setList, e => setError(errorText(e)));
  onSettled(() => { void load(); });
  async function save() {
    if (!name().trim()) return;
    try {
      const v = props.b.view();
      await request("/presets", { method: "POST", body: { ...fromView(v, undefined), bookmark: name().trim(), user: me(), collection: props.collection } });
      setName("");
      await load();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <div class="grid gap-3">
      <Show when={error()}>{m => <span class="field-error">{m()}</span>}</Show>
      <ul class="list-none m-0 p-0 grid gap-1">
        <Show when={props.b.bookmarkId()}><li><a href={contentPath(props.collection)}>{t("Back to my view")}</a></li></Show>
        <For each={list()}>
          {p => (
            <li class="flex items-center gap-2">
              <Icon name={p.icon} size={18} />
              <a class="flex-1 truncate" href={`${contentPath(props.collection)}?bookmark=${p.id}`}
                aria-current={props.b.bookmarkId() === String(p.id) ? "page" : undefined}>{p.bookmark}</a>
              <span class="text-xs text-fg">{p.user ? t("Mine") : p.role ? t("Role") : t("Everyone")}</span>
              <Show when={p.user === me()}>
                <button type="button" class="btn-icon" aria-label={t("Delete bookmark {name}", { name: p.bookmark ?? "" })}
                  onClick={() => void request(`/presets/${p.id}`, { method: "DELETE" }).then(load, e => setError(errorText(e)))}><Icon name="delete" /></button>
              </Show>
            </li>
          )}
        </For>
      </ul>
      <form class="flex gap-2 items-end" onSubmit={e => { e.preventDefault(); void save(); }}>
        <TextField label={t("Bookmark this view")} value={name()} onInput={setName} />
        <button type="submit" class="btn btn-secondary" aria-label={t("Save bookmark")}><Icon name="bookmark_add" /></button>
      </form>
    </div>
  );
}

function ImportExport(props: { b: Browse; schema: Schema; collection: Collection }) {
  const name = props.collection.collection;
  const [format, setFormat] = createSignal("csv");
  const [error, setError] = createSignal<string | undefined>();
  const [file, setFile] = createSignal<{ name: string; format: "csv" | "json"; data: string; columns: string[] } | undefined>();
  const [mapping, setMapping] = createSignal<Record<string, string>>({});
  const [result, setResult] = createSignal<string | undefined>();
  const writable = () => collectionFields(props.schema, name).filter(f => f.schema && !f.schema.has_auto_increment);

  async function exportNow() {
    setError(undefined);
    const q = listQuery(props.schema, props.collection, props.b.view());
    const params = new URLSearchParams({ ...Object.fromEntries(Object.entries(q).map(([k, v]) => [k, String(v)])), export: format() });
    params.delete("limit"); params.delete("page"); params.delete("meta");
    try {
      const res = await fetch(`${API}${itemsPath(name)}?${params}`, { credentials: "same-origin" });
      if (!res.ok) throw new Error(t("The export failed ({status}).", { status: res.status }));
      const blob = await res.blob();
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "")?.[1] ?? `${name}.${format()}`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    } catch (e) { setError(errorText(e)); }
  }

  async function pick(f: File) {
    setResult(undefined); setError(undefined);
    const data = await f.text();
    const fmt = f.name.toLowerCase().endsWith(".json") ? "json" : "csv";
    let columns: string[] = [];
    try {
      if (fmt === "json") columns = [...new Set((JSON.parse(data) as Array<Record<string, unknown>>).flatMap(r => Object.keys(r)))];
      else columns = (data.replace(/^﻿/, "").split(/\r?\n/)[0] ?? "").split(",").map(s => s.replace(/^"|"$/g, "").trim());
    } catch { setError(t("The file couldn't be read.")); return; }
    setFile({ name: f.name, format: fmt, data, columns });
    setMapping(Object.fromEntries(columns.map(c => [c, writable().some(w => w.field === c) ? c : ""])));
  }

  async function run(dry: boolean) {
    const f = file();
    if (!f) return;
    setError(undefined);
    try {
      const res = await request<{ rows: number; imported: boolean }>(`/utils/import/${name}`, { method: "POST", body: { format: f.format, data: f.data, mapping: mapping(), dry_run: dry } });
      { const message = dry ? t("{n} rows are valid. Nothing was imported yet.", { n: res.data.rows }) : t("Imported {n} items.", { n: res.data.rows }); setResult(message); toast(message); }
      if (!dry) { setFile(undefined); props.b.reload(); }
    } catch (e) {
      const row = e instanceof ApiError ? e.details?.row : undefined;
      setError(row ? t("Row {row}: {message} Nothing was imported.", { row: String(row), message: errorText(e) }) : errorText(e));
    }
  }

  return (
    <div class="grid gap-4">
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <div class="grid gap-2">
        <SelectField label={t("Export format")} value={format()} onChange={setFormat} options={[
          { value: "csv", text: "CSV" }, { value: "csv_excel", text: t("CSV for Excel") }, { value: "json", text: "JSON" }, { value: "xml", text: "XML" }, { value: "yaml", text: "YAML" }]} />
        <button type="button" class="btn btn-secondary" onClick={() => void exportNow()}><Icon name="download" />{t("Export items")}</button>
        <span class="field-hint">{t("Exports every item matching the current search and filter.")}</span>
      </div>
      <Show when={canWrite(name, "create")}>
        <div class="grid gap-2">
          <label class="field-label" for="import-file">{t("Import a CSV or JSON file")}</label>
          <input id="import-file" type="file" accept=".csv,.json,text/csv,application/json" onChange={e => { const f = e.currentTarget.files?.[0]; if (f) void pick(f); }} />
          <Show when={file()}>
            {f => (
              <div class="grid gap-2">
                <For each={f().columns}>
                  {col => (
                    <SelectField label={t("Column {name}", { name: col })} value={mapping()[col] ?? ""} onChange={v => setMapping(m => ({ ...m, [col]: v }))}
                      options={[{ value: "", text: t("Skip") }, ...writable().map(w => ({ value: w.field, text: fieldLabel(w) }))]} />
                  )}
                </For>
                <div class="flex gap-2">
                  <button type="button" class="btn btn-secondary" onClick={() => void run(true)}>{t("Check")}</button>
                  <button type="button" class="btn btn-primary" onClick={() => void run(false)}>{t("Import")}</button>
                </div>
              </div>
            )}
          </Show>
        </div>
      </Show>
    </div>
  );
}


export function useNavigateToItem(collection: string) {
  return (key: string) => navigate(contentPath(collection, key));
}
