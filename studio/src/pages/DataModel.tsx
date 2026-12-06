import { createMemo, createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Select } from "../components/Select.tsx";
import { Checkbox, JSONField, SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice, Loading } from "../components/Notice.tsx";
import { HeaderActions } from "../components/HeaderActions.tsx";
import { ApiError, request } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { BASE, navigate } from "../lib/router.ts";
import {
  displayName, keyPattern, loadSchema, planCollection, planFolder, run, systemFieldIds,
  type Collection, type CollectionMeta, type PrimaryKey, type Schema, type SystemField,
} from "../lib/schema.ts";
import { load as reloadSession } from "../lib/session.ts";
import { FieldList } from "./Fields.tsx";

const [schema, setSchema] = createSignal<Schema | undefined>();
const [schemaError, setSchemaError] = createSignal<string | undefined>();
export { schema };

export async function refreshSchema() {
  try {
    setSchema(await loadSchema());
    setSchemaError(undefined);
  } catch (e) {
    setSchemaError(e instanceof Error ? e.message : String(e));
  }
}

/** After a schema change: the data model and the content navigation. */
async function changed() {
  await refreshSchema();
  void reloadSession({ quiet: true });
}

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));

function userCollections(s: Schema): Collection[] {
  return s.collections.filter(c => !c.collection.startsWith("tsuzuri_"));
}

type Node = { c: Collection; children: Node[] };

function tree(list: Collection[]): Node[] {
  const nodes = new Map(list.map(c => [c.collection, { c, children: [] as Node[] }]));
  const roots: Node[] = [];
  for (const n of nodes.values()) {
    const parent = n.c.meta?.group ? nodes.get(n.c.meta.group) : undefined;
    (parent ? parent.children : roots).push(n);
  }
  const sort = (l: Node[]) => {
    l.sort((a, b) => (a.c.meta?.sort ?? Infinity) - (b.c.meta?.sort ?? Infinity) || a.c.collection.localeCompare(b.c.collection));
    l.forEach(n => sort(n.children));
    return l;
  };
  return sort(roots);
}

const label = (c: Collection) => displayName(c.collection, c.meta?.translations, lang());

export function DataModel() {
  const [create, setCreate] = createSignal<"collection" | "folder" | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  onSettled(() => { void refreshSchema(); });
  const roots = createMemo(() => (schema() ? tree(userCollections(schema()!)) : []));

  /** Moves a collection among its siblings: renumbers them, then swaps. */
  async function move(node: Node, siblings: Node[], by: -1 | 1) {
    const i = siblings.indexOf(node), j = i + by;
    if (j < 0 || j >= siblings.length) return;
    const order = siblings.map(n => n.c.collection);
    [order[i], order[j]] = [order[j], order[i]];
    try {
      for (const [k, name] of order.entries()) {
        const current = siblings.find(n => n.c.collection === name)!.c.meta?.sort;
        if (current !== k + 1) await request(`/collections/${name}`, { method: "PATCH", body: { meta: { sort: k + 1 } } });
      }
      await changed();
      queueMicrotask(() => document.getElementById(`move-${by < 0 ? "up" : "down"}-${node.c.collection}`)?.focus());
    } catch (e) {
      setError(errorText(e));
    }
  }

  function Row(props: { node: Node; siblings: Node[]; depth: number }) {
    const c = props.node.c;
    const folder = c.schema === null;
    const index = () => props.siblings.indexOf(props.node);
    return (
      <li>
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1 min-h-11 py-1 px-3 border-b border-line-subdued" style={{ "padding-inline-start": `${12 + props.depth * 24}px` }}>
          <Icon name={c.meta?.icon ?? (folder ? "folder" : "database")} class="text-fg-subdued" />
          <Show when={!folder} fallback={<span class="flex-1 min-w-24 truncate font-medium text-fg-accent">{label(c)}</span>}>
            <a class="flex-1 min-w-24 truncate font-medium text-fg-accent no-underline hover:underline" href={`${BASE}/settings/data-model/${c.collection}`}>{label(c)}</a>
          </Show>
          <code class="text-fg-subdued max-[600px]:hidden">{c.collection}</code>
          <Show when={c.meta?.hidden}><span class="text-fg-subdued text-xs">{t("Hidden")}</span></Show>
          <button type="button" class="btn-icon" id={`move-up-${c.collection}`} aria-label={t("Move {name} up", { name: label(c) })}
            disabled={index() === 0} onClick={() => void move(props.node, props.siblings, -1)}><Icon name="arrow_upward" /></button>
          <button type="button" class="btn-icon" id={`move-down-${c.collection}`} aria-label={t("Move {name} down", { name: label(c) })}
            disabled={index() === props.siblings.length - 1} onClick={() => void move(props.node, props.siblings, 1)}><Icon name="arrow_downward" /></button>
          <Show when={folder}>
            <FolderActions c={c} />
          </Show>
        </div>
        <Show when={props.node.children.length}>
          <ul class="list-none m-0 p-0">
            <For each={props.node.children}>{n => <Row node={n} siblings={props.node.children} depth={props.depth + 1} />}</For>
          </ul>
        </Show>
      </li>
    );
  }

  return (
    <div class="settings wide">
      <HeaderActions>
        <button type="button" class="btn btn-secondary btn-round btn-labelled" aria-label={t("Create folder")} onClick={() => setCreate("folder")}><Icon name="create_new_folder" /><span class="btn-label">{t("Create folder")}</span></button>
        <button type="button" class="btn btn-primary btn-round btn-labelled" aria-label={t("Create collection")} onClick={() => setCreate("collection")}><Icon name="add" /><span class="btn-label">{t("Create collection")}</span></button>
      </HeaderActions>
      <Show when={error() ?? schemaError()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={schema()} fallback={<Loading />}>
        <Show when={roots().length} fallback={<EmptyState icon="database" title={t("No collections yet")}>{t("Create a collection to start modeling your content.")}</EmptyState>}>
          <ul class="list-none m-0 p-0 card overflow-hidden" aria-label={t("Collections")}>
            <For each={roots()}>{n => <Row node={n} siblings={roots()} depth={0} />}</For>
          </ul>
        </Show>
      </Show>
      <CreateCollection open={create() === "collection"} onClose={() => setCreate(undefined)} />
      <CreateFolder open={create() === "folder"} onClose={() => setCreate(undefined)} />
    </div>
  );
}

function FolderActions(props: { c: Collection }) {
  const [confirm, setConfirm] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  const name = () => label(props.c);
  return (
    <>
      <Select compact class="w-auto" aria-label={t("Collapse {name}", { name: name() })} value={props.c.meta?.collapse ?? "open"}
        onChange={v => void request(`/collections/${props.c.collection}`, { method: "PATCH", body: { meta: { collapse: v } } }).then(changed, x => setError(errorText(x)))}
        options={[{ value: "open", text: t("Start open") }, { value: "closed", text: t("Start closed") }, { value: "locked", text: t("Always open") }]} />
      <button type="button" class="btn-icon" aria-label={t("Delete folder {name}", { name: name() })} onClick={() => setConfirm(true)}><Icon name="delete" /></button>
      <Show when={error()}>{m => <span class="field-error">{m()}</span>}</Show>
      <Confirm open={confirm()} onOpenChange={setConfirm} title={t("Delete folder {name}?", { name: name() })}
        body={t("Collections inside move to the top level. No data is deleted.")} action={t("Delete folder")}
        onConfirm={() => { setConfirm(false); void request(`/collections/${props.c.collection}`, { method: "DELETE" }).then(changed, x => setError(errorText(x))); }} />
    </>
  );
}

function groupOptions() {
  const folders = (schema()?.collections ?? []).filter(c => c.schema === null);
  return [{ value: "", text: t("Top level") }, ...folders.map(f => ({ value: f.collection, text: label(f) }))];
}

function CreateCollection(props: { open: boolean; onClose: () => void }) {
  const [key, setKey] = createSignal("");
  const [pk, setPK] = createSignal<PrimaryKey>("integer");
  const [group, setGroup] = createSignal("");
  const [system, setSystem] = createSignal<SystemField[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  const keyError = () => (key() && !keyPattern.test(key()) ? t("Use lowercase letters, digits and underscores, starting with a letter.") :
    key().startsWith("tsuzuri_") ? t("The tsuzuri_ prefix is reserved.") : undefined);
  const systemLabels: Record<SystemField, () => string> = {
    status: () => t("Status"), sort: () => t("Sort"), user_created: () => t("Created by"), date_created: () => t("Created on"),
    user_updated: () => t("Updated by"), date_updated: () => t("Updated on"),
  };

  async function save() {
    if (busy() || !key() || keyError()) return;
    setBusy(true);
    setError(undefined);
    try {
      await run(planCollection(key(), pk(), system(), group() || null));
      await changed();
      props.onClose();
      navigate(`${BASE}/settings/data-model/${key()}`);
      setKey(""); setSystem([]);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer open={props.open} onOpenChange={o => { if (!o) props.onClose(); }} title={t("Create collection")} crumb={t("Schema")}
      onConfirm={() => void save()} confirmLabel={t("Create collection")} busy={busy()}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Name")} required mono autofocus value={key()} onInput={v => setKey(v.trim())} error={keyError()}
            hint={t("The table name: lowercase, for example blog_posts. It can't be changed later.")} />
          <SelectField label={t("Primary key")} value={pk()} onChange={v => setPK(v as PrimaryKey)} options={[
            { value: "integer", text: t("Auto-increment integer") }, { value: "bigInteger", text: t("Auto-increment big integer") },
            { value: "uuid", text: t("Generated UUID") }, { value: "string", text: t("Manually entered string") }]} />
          <SelectField label={t("Folder")} value={group()} onChange={setGroup} options={groupOptions()} />
        </div>
        <fieldset class="border-0 p-0 m-0">
          <legend class="field-label mb-2">{t("Optional system fields")}</legend>
          <div class="grid md:grid-cols-2 gap-x-8">
            <For each={[...systemFieldIds]}>
              {f => <Checkbox label={systemLabels[f]()} checked={system().includes(f)}
                onChange={on => setSystem(s => (on ? [...s, f] : s.filter(x => x !== f)))} />}
            </For>
          </div>
        </fieldset>
      </div>
    </Drawer>
  );
}

function CreateFolder(props: { open: boolean; onClose: () => void }) {
  const [key, setKey] = createSignal("");
  const [group, setGroup] = createSignal("");
  const [icon, setIcon] = createSignal("folder");
  const [error, setError] = createSignal<string | undefined>();
  const keyError = () => (key() && !keyPattern.test(key()) ? t("Use lowercase letters, digits and underscores, starting with a letter.") : undefined);
  async function save() {
    if (!key() || keyError()) return;
    try {
      await run(planFolder(key(), group() || null, icon() || "folder"));
      await changed();
      props.onClose();
      setKey("");
    } catch (e) {
      setError(errorText(e));
    }
  }
  return (
    <Drawer open={props.open} onOpenChange={o => { if (!o) props.onClose(); }} title={t("Create folder")} crumb={t("Schema")}
      onConfirm={() => void save()} confirmLabel={t("Create folder")} width="min(560px, 100vw)">
      <div class="grid gap-6">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <TextField label={t("Name")} required mono autofocus value={key()} onInput={v => setKey(v.trim())} error={keyError()}
          hint={t("Folders group collections in the navigation and have no table.")} />
        <TextField label={t("Icon")} mono value={icon()} onInput={setIcon} hint={t("A Material Symbols name, for example storefront.")} />
        <SelectField label={t("Parent folder")} value={group()} onChange={setGroup} options={groupOptions()} />
      </div>
    </Drawer>
  );
}

/** One collection: its settings and fields. */
export function CollectionPage(props: { collection: string }) {
  onSettled(() => { if (!schema()) void refreshSchema(); });
  const c = () => schema()?.collections.find(x => x.collection === props.collection);
  return (
    <Show when={schema()} fallback={<Loading />}>
      <Show when={c()} fallback={<Notice kind="warning">{t("This collection doesn't exist.")}</Notice>}>
        {col => (
          <div class="grid gap-12 max-w-[1000px]">
            <Show when={col().schema !== null} fallback={<Notice>{t("Folders have no fields.")}</Notice>}>
              <section aria-labelledby="fields-title" class="grid gap-4">
                <h2 id="fields-title" class="text-base font-semibold">{t("Fields")}</h2>
                <FieldList collection={props.collection} />
              </section>
            </Show>
            <CollectionSettings c={col()} />
          </div>
        )}
      </Show>
    </Show>
  );
}

export function collectionTitle(name: string): string {
  const c = schema()?.collections.find(x => x.collection === name);
  return c ? label(c) : name;
}

function CollectionSettings(props: { c: Collection }) {
  const [meta, setMeta] = createSignal<Partial<CollectionMeta>>({ ...(props.c.meta ?? {}) });
  const [status, setStatus] = createSignal<"idle" | "saving" | "saved" | string>("idle");
  const [confirm, setConfirm] = createSignal(false);
  const set = <K extends keyof CollectionMeta>(k: K, v: CollectionMeta[K]) => setMeta(m => ({ ...m, [k]: v }));
  const fields = () => (schema()?.fields ?? []).filter(f => f.collection === props.c.collection && f.schema);
  const fieldOptions = () => [{ value: "", text: t("None") }, ...fields().map(f => ({ value: f.field, text: f.field }))];
  const table = props.c.schema !== null;

  async function save() {
    setStatus("saving");
    try {
      const m = meta();
      await request(`/collections/${props.c.collection}`, { method: "PATCH", body: { meta: {
        icon: m.icon || null, note: m.note || null, color: m.color || null, display_template: m.display_template || null, hidden: !!m.hidden,
        singleton: !!m.singleton, translations: m.translations ?? null, archive_field: m.archive_field || null, archive_value: m.archive_value || null,
        unarchive_value: m.unarchive_value || null, archive_app_filter: m.archive_app_filter !== false, sort_field: m.sort_field || null,
        accountability: m.accountability ?? "all", preview_url: m.preview_url || null, versioning: !!m.versioning, collapse: m.collapse ?? "open",
      } } });
      await changed();
      setStatus("saved");
    } catch (e) {
      setStatus(errorText(e));
    }
  }

  return (
    <section aria-labelledby="settings-title" class="grid gap-6">
      <h2 id="settings-title" class="text-base font-semibold">{t("Collection settings")}</h2>
      <Show when={!["idle", "saving", "saved"].includes(status())}><Notice kind="danger" live>{status()}</Notice></Show>
      <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
        <TextField label={t("Icon")} mono value={meta().icon} onInput={v => set("icon", v)} hint={t("A Material Symbols name, for example storefront.")} />
        <TextField label={t("Color")} mono value={meta().color} onInput={v => set("color", v)} hint={t("Hex color, for example #2F5BEA.")} />
        <TextField class="md:col-span-2" label={t("Note")} value={meta().note} onInput={v => set("note", v)} hint={t("Shown to editors. Use $t:key for a translated note.")} />
        <Show when={table}>
          <TextField class="md:col-span-2" mono label={t("Display template")} value={meta().display_template} onInput={v => set("display_template", v)}
            hint={t("How items appear in relations, for example {example}.", { example: "{{name}} · {{cluster.name}}" })} />
          <SelectField label={t("Archive field")} value={meta().archive_field} onChange={v => set("archive_field", v)} options={fieldOptions()} />
          <SelectField label={t("Sort field")} value={meta().sort_field} onChange={v => set("sort_field", v)} options={fieldOptions()} />
          <TextField label={t("Archive value")} mono value={meta().archive_value} onInput={v => set("archive_value", v)} />
          <TextField label={t("Unarchive value")} mono value={meta().unarchive_value} onInput={v => set("unarchive_value", v)} />
          <SelectField label={t("Activity and revisions")} value={meta().accountability ?? "all"} onChange={v => set("accountability", (v || null) as never)} options={[
            { value: "all", text: t("Track activity and revisions") }, { value: "activity", text: t("Track activity only") }, { value: "", text: t("Don't track") }]} />
          <TextField label={t("Preview URL")} mono value={meta().preview_url} onInput={v => set("preview_url", v)} hint={t("Use {{field}} placeholders.")} />
          <div class="md:col-span-2 grid md:grid-cols-2 gap-x-8">
            <Checkbox label={t("Hidden")} hint={t("Leave it out of the content navigation.")} checked={!!meta().hidden} onChange={v => set("hidden", v)} />
            <Checkbox label={t("Singleton")} hint={t("One item, edited directly.")} checked={!!meta().singleton} onChange={v => set("singleton", v)} />
            <Checkbox label={t("Hide archived items by default")} checked={meta().archive_app_filter !== false} onChange={v => set("archive_app_filter", v)} />
            <Checkbox label={t("Content versioning")} checked={!!meta().versioning} onChange={v => set("versioning", v)} />
          </div>
        </Show>
        <JSONField class="md:col-span-2" label={t("Name translations")} value={meta().translations}
          hint={t("A list like {example}.", { example: '[{"language": "id-ID", "translation": "Artikel"}]' })}
          onChange={(v, ok) => { if (ok) set("translations", v as CollectionMeta["translations"]); }} />
      </div>
      <div class="flex flex-wrap items-center gap-4">
        <button type="button" class="btn btn-primary" aria-disabled={status() === "saving" ? "true" : undefined} onClick={() => void save()}>
          {status() === "saving" ? t("Saving…") : t("Save")}</button>
        <div role="status" aria-live="polite"><Show when={status() === "saved"}><span class="text-success flex items-center gap-1"><Icon name="check_circle" />{t("Saved.")}</span></Show></div>
        <span class="flex-1" />
        <button type="button" class="btn btn-danger" onClick={() => setConfirm(true)}><Icon name="delete" />{t("Delete collection")}</button>
      </div>
      <Confirm open={confirm()} onOpenChange={setConfirm} typed={props.c.collection}
        title={t("Delete {name}?", { name: label(props.c) })}
        body={table ? t("This drops the table and every item in it, and removes relations to it. This can't be undone.") : t("Collections inside move to the top level.")}
        action={t("Delete collection")}
        onConfirm={() => { setConfirm(false); void request(`/collections/${props.c.collection}`, { method: "DELETE" }).then(async () => { await changed(); navigate(`${BASE}/settings/data-model`); }, e => setStatus(errorText(e))); }} />
    </section>
  );
}
