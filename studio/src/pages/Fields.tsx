import { createMemo, createSignal, For, Match, Show, Switch } from "solid-js";
import {
  displayById, displaysFor, groups, interfaceById, interfaces, interfacesFor, withDefaults, type InterfaceDef,
} from "../catalogue/catalogue.ts";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Checkbox, JSONField, OptionsForm, SelectField, TextField } from "../components/Inputs.tsx";
import { Notice } from "../components/Notice.tsx";
import { reorder, SortHandle } from "../components/SortHandle.tsx";
import { ApiError, request } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { typeInfo, typeName } from "../lib/types.ts";
import { displayName, keyPattern, planRelational, run, type Field, type FieldMeta, type RelationalInput } from "../lib/schema.ts";
import { load as reloadSession } from "../lib/session.ts";
import { refreshSchema, schema } from "./DataModel.tsx";

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));
const changed = async () => { await refreshSchema(); void reloadSession({ quiet: true }); };

function fieldsOf(collection: string): Field[] {
  return (schema()?.fields ?? []).filter(f => f.collection === collection)
    .sort((a, b) => (a.meta?.sort ?? Infinity) - (b.meta?.sort ?? Infinity) || a.field.localeCompare(b.field));
}

export function FieldList(props: { collection: string }) {
  const [picker, setPicker] = createSignal(false);
  const [editing, setEditing] = createSignal<{ field?: Field; iface?: InterfaceDef } | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [deleting, setDeleting] = createSignal<Field | undefined>();
  const list = createMemo(() => fieldsOf(props.collection));

  async function move(from: number, to: number) {
    const l = list();
    const order = reorder(l.map(x => x.field), from, to);
    try {
      for (const [k, name] of order.entries()) {
        if (l.find(x => x.field === name)!.meta?.sort !== k + 1) {
          await request(`/fields/${props.collection}/${name}`, { method: "PATCH", body: { meta: { sort: k + 1 } } });
        }
      }
      await changed();
    } catch (e) {
      setError(errorText(e));
    }
  }

  return (
    <div class="grid gap-4">
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <ul class="list-none m-0 p-0 grid gap-2" aria-label={t("Fields")}>
        <For each={list()}>
          {(f, i) => {
            const iface = () => interfaceById(f.meta?.interface);
            const name = () => displayName(f.field, f.meta?.translations, lang());
            return (
              <li class="card sort-row flex items-center gap-3 min-h-[52px] px-3" data-sort-item>
                <SortHandle id={`fsort-${f.field}`} index={i()} count={list().length} name={name()} onMove={move} />
                <Icon name={iface()?.icon ?? (f.type === "alias" ? "remove" : "text_fields")} class="text-primary-text" />
                <button type="button" class="flex-1 text-start bg-transparent border-0 p-0 cursor-pointer font-semibold text-fg-accent row-control"
                  onClick={() => setEditing({ field: f })}>
                  {name()}<Show when={f.meta?.required}><span class="text-danger" aria-label={t("required")}> *</span></Show>
                </button>
                <code class="text-fg-subdued max-[600px]:hidden">{f.field}</code>
                <span class="text-fg-subdued text-xs max-[960px]:hidden" title={f.type}>{typeName(f.type)}</span>
                <Show when={f.meta?.hidden}><Icon name="visibility_off" label={t("Hidden on the item page")} size={18} /></Show>
                <Show when={f.schema?.is_primary_key}><Icon name="vpn_key" label={t("Primary key")} size={18} /></Show>
                <Show when={!f.schema?.is_primary_key}>
                  <button type="button" class="btn-icon" aria-label={t("Delete {name}", { name: name() })} onClick={() => setDeleting(f)}><Icon name="delete" /></button>
                </Show>
              </li>
            );
          }}
        </For>
      </ul>
      <div><button type="button" class="btn btn-primary" onClick={() => setPicker(true)}><Icon name="add" />{t("Create field")}</button></div>
      <TypePicker open={picker()} onClose={() => setPicker(false)} onPick={iface => { setPicker(false); setEditing({ iface }); }} />
      <Show when={editing()} keyed>
        {e => <FieldDrawer collection={props.collection} field={e.field} iface={e.iface} onClose={() => setEditing(undefined)} />}
      </Show>
      <Confirm open={deleting() !== undefined} onOpenChange={o => { if (!o) setDeleting(undefined); }}
        title={t("Delete {name}?", { name: deleting()?.field ?? "" })}
        body={t("This drops the column and its values from every item. This can't be undone.")} action={t("Delete field")}
        onConfirm={() => { const f = deleting()!; setDeleting(undefined);
          void request(`/fields/${props.collection}/${f.field}`, { method: "DELETE" }).then(changed, e => setError(errorText(e))); }} />
    </div>
  );
}

/** Interfaces grouped as Text & Numbers, Selection, Relational, Presentation, Groups, Other, with search. */
function TypePicker(props: { open: boolean; onClose: () => void; onPick: (i: InterfaceDef) => void }) {
  const [q, setQ] = createSignal("");
  const visible = (g: string) => interfaces.filter(i => i.group === g && !i.later && (q() === "" || i.name().toLowerCase().includes(q().toLowerCase())));
  return (
    <Drawer open={props.open} onOpenChange={o => { if (!o) props.onClose(); }} title={t("Choose a field type")} crumb={t("Create field")}>
      <div class="grid gap-8">
        <TextField label={t("Search field types")} value={q()} onInput={setQ} autofocus />
        <For each={groups}>
          {g => (
            <Show when={visible(g.id).length}>
              <section class="grid gap-3" aria-label={g.name()}>
                <h3 class="text-sm font-semibold text-fg-subdued m-0">{g.name()}</h3>
                <div class="grid gap-3 grid-cols-[repeat(auto-fill,minmax(150px,1fr))]">
                  <For each={visible(g.id)}>
                    {i => (
                      <button type="button" class="card grid justify-items-center gap-2 p-4 cursor-pointer hover:border-line-accent text-fg-accent font-semibold"
                        onClick={() => props.onPick(i)}>
                        <span class="size-12 grid place-items-center rounded-[var(--theme--border-radius)] bg-bg-normal text-primary-text"><Icon name={i.icon} size={24} /></span>
                        {i.name()}
                      </button>
                    )}
                  </For>
                </div>
              </section>
            </Show>
          )}
        </For>
      </div>
    </Drawer>
  );
}

type Tab = "schema" | "relationship" | "field" | "interface" | "display" | "validation" | "conditions";

function FieldDrawer(props: { collection: string; field?: Field; iface?: InterfaceDef; onClose: () => void }) {
  const isNew = !props.field;
  const initialIface = props.iface ?? interfaceById(props.field?.meta?.interface);
  const [tab, setTab] = createSignal<Tab>("schema");
  const [key, setKey] = createSignal(props.field?.field ?? "");
  const [type, setType] = createSignal(props.field?.type ?? initialIface?.types[0] ?? "string");
  const [schemaOpts, setSchemaOpts] = createSignal<Record<string, unknown>>({ ...(props.field?.schema ?? { is_nullable: true }) });
  const [meta, setMeta] = createSignal<Partial<FieldMeta>>({ width: "full", ...(props.field?.meta ?? {}), interface: initialIface?.id ?? props.field?.meta?.interface ?? null });
  const [related, setRelated] = createSignal("");
  const [relatedField, setRelatedField] = createSignal(`${props.collection}_id`);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  const iface = () => interfaceById(meta().interface);
  const relational = () => (isNew ? iface()?.relational : undefined);
  const setM = <K extends keyof FieldMeta>(k: K, v: FieldMeta[K] | null) => setMeta(m => ({ ...m, [k]: v }));
  const keyError = () => (key() && !keyPattern.test(key()) ? t("Use lowercase letters, digits and underscores, starting with a letter.") :
    isNew && schema()?.fields.some(f => f.collection === props.collection && f.field === key()) ? t("A field with this key already exists.") : undefined);
  const collections = () => (schema()?.collections ?? []).filter(c => c.schema !== null && !c.collection.startsWith("tsuzuri_"));

  const tabs = (): Array<{ id: Tab; label: string }> => [
    { id: "schema", label: t("Schema") },
    ...(relational() && relational() !== "file" && relational() !== "files" && relational() !== "translations" ? [{ id: "relationship" as Tab, label: t("Relationship") }] : []),
    { id: "field", label: t("Field") },
    { id: "interface", label: t("Interface") },
    { id: "display", label: t("Display") },
    ...(type() !== "alias" ? [{ id: "validation" as Tab, label: t("Validation") }] : []),
    { id: "conditions", label: t("Conditions") },
  ];

  function metaBody(): Record<string, unknown> {
    const m = meta();
    const special = new Set([...(m.special ?? []), ...(iface()?.special ?? [])]);
    if (type() === "json" && m.interface !== "input-code") special.add("cast-json");
    if (type() === "csv") special.add("cast-csv");
    if (type() === "boolean") special.add("cast-boolean");
    return {
      interface: m.interface ?? null, options: m.options ?? null, display: m.display ?? null, display_options: m.display_options ?? null,
      readonly: !!m.readonly, hidden: !!m.hidden, required: !!m.required, width: m.width ?? "full", note: m.note || null,
      translations: m.translations ?? null, validation: m.validation ?? null, validation_message: m.validation_message || null,
      conditions: m.conditions ?? null, special: special.size ? [...special] : null,
    };
  }

  async function save() {
    if (busy()) return;
    if (!key() || keyError()) { setTab("schema"); return; }
    setBusy(true);
    setError(undefined);
    try {
      if (!isNew) {
        const body: Record<string, unknown> = { meta: metaBody() };
        if (props.field!.schema) body.schema = pickSchema(schemaOpts());
        if (type() !== props.field!.type) body.type = type();
        await request(`/fields/${props.collection}/${props.field!.field}`, { method: "PATCH", body });
      } else if (relational()) {
        const kind = relational()!;
        if ((kind === "m2o" || kind === "o2m" || kind === "m2m") && !related()) { setTab("relationship"); throw new Error(t("Choose the related collection.")); }
        const input = { kind, collection: props.collection, field: key(), related: related(), relatedField: relatedField(), meta: metaBody() } as RelationalInput;
        await run(planRelational(schema()!, input));
      } else {
        await request(`/fields/${props.collection}`, { method: "POST", body: {
          field: key(), type: type(), meta: metaBody(), schema: type() === "alias" ? undefined : pickSchema(schemaOpts()) } });
      }
      await changed();
      props.onClose();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }

  const title = () => (isNew ? t("New {type} field", { type: iface()?.name() ?? type() }) : displayName(props.field!.field, props.field!.meta?.translations, lang()));

  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={title()} crumb={props.collection} onConfirm={() => void save()} busy={busy()}>
      <div class="grid md:grid-cols-[200px_1fr] gap-8">
        <div role="tablist" aria-orientation="vertical" aria-label={t("Field settings")} class="flex md:flex-col gap-1 overflow-x-auto">
          <For each={tabs()}>
            {tb => (
              <button type="button" role="tab" id={`tab-${tb.id}`} aria-controls="field-panel" aria-selected={tab() === tb.id ? "true" : "false"}
                class={"nav-item " + (tab() === tb.id ? "bg-bg-accent font-semibold" : "")} onClick={() => setTab(tb.id)}>{tb.label}</button>
            )}
          </For>
        </div>
        <div role="tabpanel" id="field-panel" aria-labelledby={`tab-${tab()}`} class="grid gap-6 content-start">
          <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <Switch>
            <Match when={tab() === "schema"}>
              <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
                <TextField label={t("Key")} mono required value={key()} readonly={!isNew} onInput={v => setKey(v.trim())} error={keyError()}
                  hint={isNew ? t("The column name. It can't be changed later.") : undefined} autofocus={isNew} />
                <Show when={type() !== "alias"} fallback={<p class="text-fg-subdued m-0 self-end">{t("This field has no column: it's for layout or relations.")}</p>}>
                  <SelectField label={t("Type")} value={type()} onChange={setType} disabled={!!relational()} hint={typeInfo(type()).about()}
                    options={(iface()?.types ?? [type()]).map(x => ({ value: x, text: typeName(x) }))} />
                  <Show when={type() === "string"}>
                    <TextField label={t("Maximum length")} type="number" value={String(schemaOpts().max_length ?? 255)}
                      onInput={v => setSchemaOpts(s => ({ ...s, max_length: v ? Number(v) : null }))} />
                  </Show>
                  <Show when={type() === "decimal"}>
                    <TextField label={t("Precision")} type="number" value={String(schemaOpts().numeric_precision ?? 10)}
                      onInput={v => setSchemaOpts(s => ({ ...s, numeric_precision: Number(v) }))} />
                    <TextField label={t("Scale")} type="number" value={String(schemaOpts().numeric_scale ?? 5)}
                      onInput={v => setSchemaOpts(s => ({ ...s, numeric_scale: Number(v) }))} />
                  </Show>
                  <Show when={type() === "boolean"} fallback={
                    <TextField class="md:col-span-2" mono label={t("Default value")} type={typeInfo(type()).group === "number" ? "number" : undefined}
                      value={schemaOpts().default_value === null || schemaOpts().default_value === undefined ? "" : String(schemaOpts().default_value)}
                      onInput={v => setSchemaOpts(s => ({ ...s, default_value: v === "" ? null : v }))} />}>
                    <SelectField class="md:col-span-2" label={t("Default value")}
                      value={schemaOpts().default_value === true || schemaOpts().default_value === "true" ? "true" : schemaOpts().default_value === false || schemaOpts().default_value === "false" ? "false" : ""}
                      onChange={v => setSchemaOpts(s => ({ ...s, default_value: v === "" ? null : v === "true" }))}
                      options={[{ value: "", text: t("None") }, { value: "true", text: t("Yes") }, { value: "false", text: t("No") }]} />
                  </Show>
                  <div class="md:col-span-2 grid md:grid-cols-2 gap-x-8">
                    <Checkbox label={t("Nullable")} hint={t("Allow empty (NULL) values.")} checked={schemaOpts().is_nullable !== false}
                      disabled={!!schemaOpts().is_primary_key} onChange={v => setSchemaOpts(s => ({ ...s, is_nullable: v }))} />
                    <Checkbox label={t("Unique")} hint={t("No two items can share a value.")} checked={!!schemaOpts().is_unique}
                      onChange={v => setSchemaOpts(s => ({ ...s, is_unique: v }))} />
                    <Checkbox label={t("Indexed")} hint={t("Faster filtering and sorting on this field.")} checked={!!schemaOpts().is_indexed}
                      onChange={v => setSchemaOpts(s => ({ ...s, is_indexed: v }))} />
                  </div>
                </Show>
              </div>
            </Match>
            <Match when={tab() === "relationship"}>
              <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
                <SelectField label={t("Related collection")} value={related()} onChange={setRelated}
                  options={[{ value: "", text: t("Choose a collection") }, ...collections().map(c => { const name = displayName(c.collection, c.meta?.translations, lang()); return { value: c.collection, text: name === c.collection ? name : name + " (" + c.collection + ")" }; })]}
                  hint={relational() === "m2o" ? t("Each item here points to one item there.") : relational() === "o2m" ? t("Each item here lists many items from there.") : t("Items on both sides can link to many of the other.")} />
                <Show when={relational() === "o2m"}>
                  <TextField label={t("Foreign key field on the related collection")} mono value={relatedField()} onInput={setRelatedField}
                    hint={t("Created if it doesn't exist.")} />
                </Show>
                <Show when={relational() === "m2m"}>
                  <p class="m-0 text-fg-subdued md:col-span-2">{t("A hidden junction collection named {name} links the two.", { name: `${props.collection}_${related() || "…"}` })}</p>
                </Show>
              </div>
            </Match>
            <Match when={tab() === "field"}>
              <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
                <SelectField label={t("Width")} value={meta().width ?? "full"} onChange={v => setM("width", v as FieldMeta["width"])} options={[
                  { value: "half", text: t("Half width") }, { value: "full", text: t("Full width") }, { value: "fill", text: t("Fill") }]} />
                <TextField class="md:col-span-2" label={t("Note")} value={meta().note} onInput={v => setM("note", v)} hint={t("Shown under the field. Use $t:key for a translated note.")} />
                <div class="md:col-span-2 grid md:grid-cols-2 gap-x-8">
                  <Checkbox label={t("Required")} checked={!!meta().required} onChange={v => setM("required", v)} />
                  <Checkbox label={t("Read-only")} checked={!!meta().readonly} onChange={v => setM("readonly", v)} />
                  <Checkbox label={t("Hidden on the item page")} checked={!!meta().hidden} onChange={v => setM("hidden", v)} />
                </div>
                <JSONField class="md:col-span-2" label={t("Name translations")} value={meta().translations}
                  hint={t("A list like {example}.", { example: '[{"language": "id-ID", "translation": "Judul"}]' })}
                  onChange={(v, ok) => { if (ok) setM("translations", v as FieldMeta["translations"]); }} />
              </div>
            </Match>
            <Match when={tab() === "interface"}>
              <SelectField label={t("Interface")} value={meta().interface ?? ""} onChange={v => setM("interface", v || null)} disabled={!!relational()}
                options={[{ value: "", text: t("None") }, ...interfacesFor(type(), meta().special ?? iface()?.special ?? []).map(i => ({ value: i.id, text: i.name() }))]} />
              <OptionsForm defs={iface()?.options ?? []} values={withDefaults(iface()?.options ?? [], meta().options)} onChange={v => setM("options", v)} />
            </Match>
            <Match when={tab() === "display"}>
              <SelectField label={t("Display")} value={meta().display ?? ""} onChange={v => setM("display", v || null)}
                options={[{ value: "", text: t("Default") }, ...displaysFor(type()).map(d => ({ value: d.id, text: d.name() }))]} />
              <OptionsForm defs={displayById(meta().display)?.options ?? []} values={withDefaults(displayById(meta().display)?.options ?? [], meta().display_options)}
                onChange={v => setM("display_options", v)} />
            </Match>
            <Match when={tab() === "validation"}>
              <JSONField label={t("Validation rule")} value={meta().validation}
                hint={t("A filter the value must match, for example {example}.", { example: `{"${key() || "field"}": {"_regex": "^[a-z]+$"}}` })}
                onChange={(v, ok) => { if (ok) setM("validation", v as Record<string, unknown>); }} />
              <TextField label={t("Validation message")} value={meta().validation_message} onInput={v => setM("validation_message", v)}
                hint={t("Shown when the value doesn't match. Use $t:key for a translated message.")} />
            </Match>
            <Match when={tab() === "conditions"}>
              <JSONField label={t("Conditions")} value={meta().conditions}
                hint={t("Ordered rules; when a rule matches the item, it overrides readonly, hidden, required or options. Example: {example}", {
                  example: '[{"name": "Events need a date", "rule": {"kind": {"_eq": "event"}}, "required": true}]' })}
                onChange={(v, ok) => { if (ok) setM("conditions", v as unknown[]); }} />
            </Match>
          </Switch>
        </div>
      </div>
    </Drawer>
  );
}

function pickSchema(s: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const k of ["default_value", "max_length", "numeric_precision", "numeric_scale", "is_nullable", "is_unique", "is_indexed"]) {
    if (k in s) out[k] = s[k];
  }
  return out;
}
