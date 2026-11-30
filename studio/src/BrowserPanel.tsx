import { Button } from "@kobalte/core/button";
import { createEffect, createMemo, createSignal, flush, For, onSettled, Show } from "solid-js";
import { sessionKey, type Auth, type Session } from "./auth";
import {
  display, emptyQuery, failure, itemId, itemURL, listURL, parseItem, parsePage, queryKey, request, sortable, titleField,
  type Item, type Query, type SavedView,
} from "./content";
import { SavedViews } from "./SavedViews";
import { DraftEditor } from "./DraftEditor";
import { parseCollections, type Collection, type Field } from "./schema";
import { apiRoutes } from "./routes";

// Every state records the identity (and collection) it was loaded for. Views compare it with the current
// identity in the same flush, so another principal's rows, preview or views are never rendered.
type SchemaState = { owner: Session | undefined } & (
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "ready"; collections: Collection[] });
type QueryState = { owner: Session; collection: string; query: Query };
type ListRequest = { owner: Session; collection: Collection; query: Query; key: string; attempt: number };
type RowsState = { owner: Session; collection: string; key: string; attempt: number } & (
  | { kind: "ready"; items: Item[]; next: string | null; total?: number }
  | { kind: "forbidden" | "error"; message: string });
type RowsView = { kind: "idle" | "loading" } | (RowsState & { pending: boolean });
type MoreState = { base: RowsState; kind: "loading" | "error"; message?: string };
type PreviewState = { owner: Session; collection: Collection; id: string; title: string } & (
  | { kind: "loading" }
  | { kind: "ready"; item: Item }
  | { kind: "missing" | "forbidden" | "error"; message: string });

const searchDelay = 300;
const skeletonRows = [0, 1, 2, 3, 4, 5];

function count(n: number): string {
  return `${n} ${n === 1 ? "item" : "items"}`;
}

export function BrowserPanel(props: { auth: Auth }) {
  const identity = createMemo(() => props.auth.session(), { equals: (a, b) => sessionKey(a) === sessionKey(b) });
  const [schema, setSchema] = createSignal<SchemaState>({ owner: undefined, kind: "loading" });
  const [schemaAttempt, setSchemaAttempt] = createSignal(0);
  const [selected, setSelected] = createSignal<string | undefined>(undefined);
  const [queryState, setQueryState] = createSignal<QueryState | undefined>(undefined);
  const [attempt, setAttempt] = createSignal(0);
  const [rows, setRows] = createSignal<RowsState | undefined>(undefined);
  const [more, setMore] = createSignal<MoreState | undefined>(undefined);
  const [preview, setPreview] = createSignal<PreviewState | undefined>(undefined);
  const [editing, setEditing] = createSignal(false);
  let schemaRequest: AbortController | undefined;
  let rowsRequest: AbortController | undefined;
  let moreRequest: AbortController | undefined;
  let previewRequest: AbortController | undefined;
  let searchTimer: number | undefined;
  let searchInput: HTMLInputElement | undefined;
  let table: HTMLTableElement | undefined;
  let opener: HTMLElement | undefined;

  // ---- Collections ----------------------------------------------------------------------------------------

  async function loadSchema(owner: Session) {
    schemaRequest?.abort();
    const controller = new AbortController();
    schemaRequest = controller;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]);
    let next: SchemaState;
    let expired = false;
    try {
      const response = await request(owner, apiRoutes.schema, signal);
      if (owner.kind === "signed-in" && response.status === 401) {
        expired = true;
        next = { owner, kind: "error", message: "Your session ended. Sign in again to browse your content." };
      } else if (!response.ok) {
        next = { owner, kind: "error", message: `Could not load collections (HTTP ${response.status}).` };
      } else {
        const collections = parseCollections(await response.json());
        next = collections ? { owner, kind: "ready", collections } : { owner, kind: "error", message: "The API returned invalid collections." };
      }
    } catch {
      if (controller.signal.aborted) return;
      next = { owner, kind: "error", message: signal.aborted ? "Loading collections timed out." : "Could not load collections. Check your connection, then retry." };
    }
    if (schemaRequest !== controller) return;
    schemaRequest = undefined;
    setSchema(next);
    if (expired) props.auth.expired();
  }

  createEffect(() => ({ owner: identity(), attempt: schemaAttempt() }), ({ owner }) => {
    if (owner.kind !== "checking") void loadSchema(owner);
    return () => { schemaRequest?.abort(); schemaRequest = undefined; };
  });

  const schemaView = createMemo((): SchemaState => {
    const value = schema();
    return value.owner === identity() ? value : { owner: identity(), kind: "loading" };
  });
  const collections = createMemo(() => { const value = schemaView(); return value.kind === "ready" ? value.collections : []; });
  const active = createMemo(() => collections().find(c => c.name === selected()) ?? collections()[0]);

  // ---- Query --------------------------------------------------------------------------------------------------

  // A query belongs to one identity and collection; anything else starts from the default query.
  const query = createMemo((): Query => {
    const value = queryState();
    return value && value.owner === identity() && value.collection === active()?.name ? value.query : emptyQuery;
  });
  const columns = createMemo((): Field[] => {
    const collection = active();
    if (!collection) return [];
    const fields = query().fields;
    return fields ? collection.fields.filter(field => fields.includes(field.name)) : collection.fields;
  });
  const title = createMemo(() => titleField(columns()));

  function setQuery(next: Query) {
    const collection = active();
    if (collection) setQueryState({ owner: identity(), collection: collection.name, query: next });
  }

  function cancelSearch() {
    window.clearTimeout(searchTimer);
    searchTimer = undefined;
  }

  function commitSearch(value: string) {
    cancelSearch();
    const search = value.trim();
    if (search !== query().search) setQuery({ ...query(), search });
  }

  function onSearchInput(event: InputEvent & { currentTarget: HTMLInputElement }) {
    const value = event.currentTarget.value;
    cancelSearch();
    searchTimer = window.setTimeout(() => commitSearch(value), searchDelay);
  }

  /** The sort direction a header shows; the default order is the primary key ascending. */
  function direction(field: Field): "ascending" | "descending" | undefined {
    const first = query().sort[0] ?? active()?.primaryKey;
    if (first === field.name) return "ascending";
    if (first === `-${field.name}`) return "descending";
    return undefined;
  }

  function toggleSort(field: Field) {
    setQuery({ ...query(), sort: [direction(field) === "ascending" ? `-${field.name}` : field.name] });
  }

  function closePreview(restoreFocus: boolean) {
    previewRequest?.abort();
    previewRequest = undefined;
    setPreview(undefined);
    setEditing(false);
    if (!restoreFocus) return;
    flush();
    if (opener?.isConnected) opener.focus();
    else table?.focus();
  }

  function selectCollection(collection: Collection) {
    if (collection.name === active()?.name) return;
    cancelSearch();
    if (searchInput) searchInput.value = "";
    closePreview(false);
    setQueryState(undefined);
    setSelected(collection.name);
  }

  function applyView(view: SavedView) {
    const collection = active();
    if (!collection || view.collection !== collection.name) return;
    cancelSearch();
    if (searchInput) searchInput.value = view.query.search;
    setQuery(view.query);
  }

  // An identity change drops typed search text, the query, rows and the preview, not only hides them.
  createEffect(() => identity(), () => {
    cancelSearch();
    if (searchInput) searchInput.value = "";
    setQueryState(undefined);
    setRows(undefined);
    setMore(undefined);
    setPreview(undefined);
    setEditing(false);
    return () => { previewRequest?.abort(); previewRequest = undefined; };
  });

  // ---- Rows -----------------------------------------------------------------------------------------------

  const listRequest = createMemo((): ListRequest | undefined => {
    const collection = active();
    const owner = identity();
    if (!collection || owner.kind === "checking") return undefined;
    return { owner, collection, query: query(), key: queryKey(collection.name, query()), attempt: attempt() };
  }, { equals: (a, b) => a?.owner === b?.owner && a?.collection === b?.collection && a?.key === b?.key && a?.attempt === b?.attempt });

  async function loadRows(r: ListRequest) {
    rowsRequest?.abort();
    moreRequest?.abort();
    moreRequest = undefined;
    const controller = new AbortController();
    rowsRequest = controller;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    const base = { owner: r.owner, collection: r.collection.name, key: r.key, attempt: r.attempt };
    let next: RowsState;
    let expired = false;
    try {
      const response = await request(r.owner, listURL(r.collection, r.query, null), signal);
      if (response.ok) {
        const page = parsePage(await response.json());
        next = page ? { ...base, kind: "ready", ...page } : { ...base, kind: "error", message: "The API returned an invalid page of results." };
      } else {
        const failed = await failure(response, r.owner, r.collection.label);
        expired = failed.kind === "expired";
        next = { ...base, kind: failed.kind === "forbidden" || failed.kind === "missing" ? "forbidden" : "error", message: failed.message };
      }
    } catch {
      if (controller.signal.aborted) return;
      next = { ...base, kind: "error", message: signal.aborted ? `Loading ${r.collection.label} timed out.` : `Could not load ${r.collection.label}. Check your connection, then retry.` };
    }
    if (rowsRequest !== controller) return;
    rowsRequest = undefined;
    setRows(next);
    if (expired) props.auth.expired();
  }

  // Every change of identity, collection, query or retry supersedes (aborts) the previous list request.
  createEffect(() => listRequest(), r => {
    if (r) void loadRows(r);
    return () => {
      rowsRequest?.abort();
      rowsRequest = undefined;
      moreRequest?.abort();
      moreRequest = undefined;
    };
  });

  onSettled(() => () => { cancelSearch(); previewRequest?.abort(); });

  const view = createMemo((): RowsView => {
    const r = listRequest();
    const value = rows();
    if (!r) return { kind: schemaView().kind === "ready" ? "idle" : "loading" };
    // A new identity or collection never shows the old rows: back to the skeleton.
    if (!value || value.owner !== r.owner || value.collection !== r.collection.name) return { kind: "loading" };
    if (value.key === r.key && value.attempt === r.attempt) return { ...value, pending: false };
    // Same collection, new query: keep the settled rows on screen while the new page loads.
    return value.kind === "ready" ? { ...value, pending: true } : { kind: "loading" };
  });
  const ready = () => { const value = view(); return value.kind === "ready" ? value : undefined; };
  const shownMore = () => {
    const value = more();
    const current = ready();
    return value && current && !current.pending && value.base === rows() ? value : undefined;
  };

  async function loadMore() {
    const base = rows();
    const current = ready();
    const r = listRequest();
    if (!base || base.kind !== "ready" || base.next === null || !current || current.pending || !r || moreRequest) return;
    const controller = new AbortController();
    moreRequest = controller;
    setMore({ base, kind: "loading" });
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    let message: string;
    try {
      const response = await request(r.owner, listURL(r.collection, r.query, base.next), signal);
      if (response.ok) {
        const page = parsePage(await response.json());
        if (moreRequest !== controller) return;
        moreRequest = undefined;
        if (!page) {
          setMore({ base, kind: "error", message: "The API returned an invalid page of results." });
          return;
        }
        setRows({ ...base, items: [...base.items, ...page.items], next: page.next });
        setMore(undefined);
        if (page.next === null) {
          // The button disappears with the last page; continue from the first new row.
          flush();
          const row = table?.tBodies[0]?.rows[base.items.length];
          (row?.querySelector<HTMLElement>("button") ?? table)?.focus();
        }
        return;
      }
      const failed = await failure(response, r.owner, `more ${r.collection.label}`);
      if (failed.kind === "expired") {
        if (moreRequest === controller) moreRequest = undefined;
        props.auth.expired();
        return;
      }
      message = failed.message;
    } catch {
      if (controller.signal.aborted && moreRequest !== controller) return;
      message = signal.aborted ? "Loading more items timed out." : "Could not load more items. Check your connection, then retry.";
    }
    if (moreRequest !== controller) return;
    moreRequest = undefined;
    setMore({ base, kind: "error", message });
  }

  function status(): string {
    const value = view();
    const label = active()?.label ?? "content";
    if (value.kind === "idle") return "No collections are available to browse.";
    if (value.kind === "forbidden" || value.kind === "error") return value.message;
    if (value.kind !== "ready") return `Loading ${label}…`;
    if (value.pending) return `Updating ${label}…`;
    const loaded = value.items.length;
    if (loaded === 0) {
      const q = query();
      return q.search !== "" || q.filters.length > 0 ? "No items match the current search." : `${label} has no items you can read.`;
    }
    if (value.total === undefined) return `Showing ${count(loaded)}.`;
    return loaded >= value.total ? `${count(value.total)}.` : `Showing ${loaded} of ${count(value.total)}.`;
  }

  // ---- Preview --------------------------------------------------------------------------------------------

  async function openPreview(collection: Collection, id: string, name: string, from?: HTMLElement) {
    if (from) opener = from;
    previewRequest?.abort();
    const controller = new AbortController();
    previewRequest = controller;
    const owner = identity();
    const base = { owner, collection, id, title: name };
    setPreview({ ...base, kind: "loading" });
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    let next: PreviewState;
    let expired = false;
    try {
      const response = await request(owner, itemURL(collection, id), signal);
      if (response.ok) {
        const item = parseItem(await response.json());
        next = item ? { ...base, kind: "ready", item } : { ...base, kind: "error", message: "The API returned an invalid item." };
      } else {
        const failed = await failure(response, owner, "this item");
        expired = failed.kind === "expired";
        next = failed.kind === "missing"
          ? { ...base, kind: "missing", message: "This item is not available. It may have been removed or hidden from you." }
          : { ...base, kind: failed.kind === "forbidden" ? "forbidden" : "error", message: failed.message };
      }
    } catch {
      if (controller.signal.aborted && previewRequest !== controller) return;
      next = { ...base, kind: "error", message: signal.aborted ? "Loading the preview timed out." : "Could not load the preview. Check your connection, then retry." };
    }
    if (previewRequest !== controller) return;
    previewRequest = undefined;
    setPreview(next);
    if (expired) props.auth.expired();
  }

  const shownPreview = createMemo(() => {
    const value = preview();
    return value && value.owner === identity() && value.collection.name === active()?.name ? value : undefined;
  });

  function previewStatus(value: PreviewState): string {
    switch (value.kind) {
      case "loading": return `Loading “${value.title}”…`;
      case "ready": return `Showing “${value.title}”.`;
      default: return value.message;
    }
  }

  function titleCell(item: Item, field: Field) {
    const collection = active();
    const id = collection && itemId(collection, item);
    const text = display(item[field.name]);
    if (!collection || id === undefined) return text === "" ? <span class="empty">Untitled</span> : text;
    const name = text === "" ? "Untitled" : text;
    return (
      <Button type="button" class="link" aria-current={shownPreview()?.id === id ? "true" : undefined}
        onClick={(event: MouseEvent) => void openPreview(collection, id, name, event.currentTarget as HTMLElement)}>
        {name}
      </Button>
    );
  }

  return (
    <section class="browser content-panel" aria-labelledby="browser-title">
      <h2 id="browser-title">Browse content</h2>
      <nav aria-label="Collections">
        <Show when={schemaView().kind === "ready"} fallback={
          <>
            <p class="result" role="status" aria-atomic="true" data-state={schemaView().kind}>
              {(() => { const value = schemaView(); return value.kind === "error" ? value.message : "Loading collections…"; })()}
            </p>
            <Show when={schemaView().kind === "error"}>
              <Button type="button" onClick={() => setSchemaAttempt(n => n + 1)}>Retry collections</Button>
            </Show>
          </>
        }>
          <ul class="collections">
            <For each={collections()}>{collection => (
              <li>
                <Button type="button" class="tab" aria-current={active()?.name === collection.name ? "true" : undefined}
                  onClick={() => selectCollection(collection)}>{collection.label}</Button>
              </li>
            )}</For>
          </ul>
        </Show>
      </nav>

      {/* Search stays mounted across loading and errors so typing never loses focus. */}
      <form class="search" role="search" onSubmit={event => { event.preventDefault(); commitSearch(searchInput?.value ?? ""); }}>
        <label for="browser-search">Search {active()?.label ?? "content"}</label>
        <input id="browser-search" ref={el => (searchInput = el)} type="search" maxlength={200} autocomplete="off"
          spellcheck={false} disabled={!active()} aria-describedby="results-status" onInput={onSearchInput} />
      </form>

      <Show when={identity().kind === "signed-in" ? active() : undefined}>{collection => (
        <SavedViews auth={props.auth} owner={identity()} collection={collection()} query={query()} onApply={applyView} />
      )}</Show>

      <div class="browser-layout">
        <section class="results" aria-labelledby="results-title"
          aria-busy={view().kind === "loading" || ready()?.pending || shownMore()?.kind === "loading" ? "true" : "false"}>
          <h3 id="results-title">{active()?.label ?? "Results"}</h3>
          <p class="result" id="results-status" role="status" aria-atomic="true"
            data-state={ready()?.pending ? "updating" : ready()?.items.length === 0 ? "empty" : view().kind}>{status()}</p>
          <Show when={view().kind === "loading"}>
            <div class="skeleton" aria-hidden="true">
              <For each={skeletonRows}>{() => <div class="skeleton-row" />}</For>
            </div>
          </Show>
          <Show when={view().kind === "error"}>
            <Button type="button" onClick={() => setAttempt(n => n + 1)}>Retry {active()?.label ?? "results"}</Button>
          </Show>
          <Show when={(ready()?.items.length ?? 0) > 0}>
            <div class="table-scroll" role="group" aria-labelledby="results-title" tabindex="0">
              <table ref={el => (table = el)} tabindex="-1" aria-labelledby="results-title" aria-describedby="results-status">
                <thead>
                  <tr>
                    <For each={columns()}>{field => (
                      <th scope="col" aria-sort={direction(field)}>
                        {sortable(field) ? (
                          <Button type="button" class="sort" onClick={() => toggleSort(field)}>
                            {field.label}
                            <span aria-hidden="true">{direction(field) === "ascending" ? " ▲" : direction(field) === "descending" ? " ▼" : ""}</span>
                          </Button>
                        ) : field.label}
                      </th>
                    )}</For>
                  </tr>
                </thead>
                <tbody>
                  <For each={ready()?.items ?? []}>{item => (
                    <tr>
                      <For each={columns()}>{field => (
                        <td>{field === title() ? titleCell(item, field) : display(item[field.name]) || <span class="empty">Empty</span>}</td>
                      )}</For>
                    </tr>
                  )}</For>
                </tbody>
              </table>
            </div>
          </Show>
          <Show when={shownMore()?.kind === "error"}>
            <p class="result" data-state="error">{shownMore()?.message}</p>
          </Show>
          <Show when={ready()?.next && !ready()?.pending}>
            <Button type="button" aria-disabled={shownMore()?.kind === "loading" ? "true" : "false"} onClick={() => void loadMore()}>
              {shownMore()?.kind === "loading" ? "Loading more…" : shownMore()?.kind === "error" ? "Retry loading more" : "Load more"}
            </Button>
          </Show>
        </section>

        <Show when={shownPreview()}>{value => (
          <aside class="preview" aria-labelledby="preview-title" aria-busy={value().kind === "loading" ? "true" : "false"}>
            <h3 id="preview-title">Preview</h3>
            <p class="result" role="status" aria-atomic="true" data-state={value().kind}>{previewStatus(value())}</p>
            <Show when={value().kind === "loading"}>
              <div class="skeleton" aria-hidden="true"><div class="skeleton-row" /><div class="skeleton-row" /></div>
            </Show>
            <Show when={(() => { const v = value(); return v.kind === "ready" ? v.item : undefined; })()}>{item => (<>
              <dl class="preview-fields">
                <For each={value().collection.fields}>{field => (
                  <div>
                    <dt>{field.label}</dt>
                    <dd>{display(item()[field.name]) || <span class="empty">Empty</span>}</dd>
                  </div>
                )}</For>
              </dl>
              <Show when={identity().kind === "signed-in" && value().collection.editorial && value().collection.fields.some(field => field.writable)}>
                <Show when={!editing()} fallback={
                  <DraftEditor auth={props.auth} owner={identity()} collection={value().collection} sourceId={value().id} onClose={() => setEditing(false)} />
                }>
                  <Button type="button" onClick={() => setEditing(true)}>Edit private draft</Button>
                </Show>
              </Show>
            </>)}</Show>
            <div class="inline">
              <Show when={value().kind === "error"}>
                <Button type="button" onClick={() => { const v = value(); void openPreview(v.collection, v.id, v.title); }}>Retry preview</Button>
              </Show>
              <Button type="button" class="secondary" onClick={() => closePreview(true)}>Close preview</Button>
            </div>
          </aside>
        )}</Show>
      </div>
    </section>
  );
}
