// Form widgets for the catalogue's interfaces (PRD §3.3). Each widget gets
// the field, its value and onChange; relational widgets open drawers.
import { createMemo, createSignal, For, Match, onSettled, Show, Switch } from "solid-js";
import { interfaceById, withDefaults } from "../catalogue/catalogue.ts";
import { Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { FilePreview, Lightbox, type PreviewFile } from "../components/FilePreview.tsx";
import { Select } from "../components/Select.tsx";
import { Notice, Loading } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { aiStatus, markAIAssisted } from "../lib/ai.ts";
import { primaryKey } from "../lib/browse.ts";
import { collectionFields, contentPath, fieldLabel, itemsPath } from "../lib/content.ts";
import { renderTemplate, templateFields } from "../lib/display.ts";
import { relation, type Item } from "../lib/item.ts";
import { lang, t } from "../lib/i18n.ts";
import { isGeometry } from "../lib/types.ts";
import type { Field, Schema } from "../lib/schema.ts";
import { assetURL, fileIcon, formatSize, isImage, thumbURL, uploadFile } from "../lib/files.ts";
import { sanitizeHTML, safeURL } from "../lib/sanitize.ts";
import { renderMarkdown } from "../lib/markdown.ts";
import { project, tx } from "../lib/session.ts";

export type WidgetProps = {
  id: string;
  field: Field;
  value: unknown;
  onChange: (v: unknown) => void;
  options: Record<string, unknown>;
  disabled: boolean;
  invalid: boolean;
  describedBy?: string;
  schema: Schema;
  collection: string;
  item: Item;
};

type Choice = { text: string; value: string | number; color?: string; icon?: string };
const choices = (o: Record<string, unknown>) => ((o.choices as Choice[] | undefined) ?? []).map(c => ({ ...c, text: tx(c.text) }));
const numeric = ["integer", "bigInteger", "float", "decimal"];

function inputType(f: Field) {
  if (numeric.includes(f.type)) return "number";
  return "text";
}

function asNumber(f: Field, v: string): unknown {
  if (v === "") return null;
  // Big integers and decimals stay strings (exact, as the API returns them).
  if (f.type === "bigInteger" || f.type === "decimal") return v;
  const n = Number(v);
  return Number.isNaN(n) ? v : n;
}

// The label element names native inputs; groups, radiogroups and the rich
// text region need aria-labelledby to get the same name.
const aria = (p: WidgetProps) => ({ id: p.id, "aria-labelledby": p.id + "-label", "aria-invalid": p.invalid ? ("true" as const) : undefined, "aria-describedby": p.describedBy });

function Input(p: WidgetProps) {
  return (
    <div class="relative flex items-center">
      <Show when={p.options.iconLeft}><span class="absolute start-4 text-fg-subdued"><Icon name={p.options.iconLeft as string} /></span></Show>
      <input {...aria(p)} class={"input" + (p.options.font === "monospace" ? " mono" : "")} style={p.options.iconLeft ? { "padding-inline-start": "48px" } : undefined}
        type={p.options.masked ? "password" : inputType(p.field)} value={p.value === null || p.value === undefined ? "" : String(p.value)}
        placeholder={tx(p.options.placeholder as string)} disabled={p.disabled}
        min={p.options.min as number} max={p.options.max as number} step={(p.options.step as number) ?? (p.field.type === "float" || p.field.type === "decimal" ? "any" : undefined)}
        maxlength={p.field.schema?.max_length ?? undefined}
        onInput={e => {
          let v: unknown = e.currentTarget.value;
          if (p.options.trim) v = (v as string).trim();
          if (numeric.includes(p.field.type)) v = asNumber(p.field, v as string);
          else if (v === "" && p.options.clear) v = null;
          p.onChange(v);
        }} />
      <Show when={p.options.iconRight}><span class="absolute end-4 text-fg-subdued"><Icon name={p.options.iconRight as string} /></span></Show>
    </div>
  );
}

function Textarea(p: WidgetProps & { mono?: boolean }) {
  return <textarea {...aria(p)} class={"input py-3 min-h-36" + (p.mono || p.options.editorFont === "monospace" ? " mono" : "")}
    placeholder={tx(p.options.placeholder as string)} disabled={p.disabled} spellcheck={!p.mono}
    onInput={e => p.onChange(p.field.type === "json" ? parseJSON(e.currentTarget.value, p.value) : e.currentTarget.value)}>
    {p.field.type === "json" && p.value !== null && p.value !== undefined ? JSON.stringify(p.value, null, 2) : (p.value as string) ?? ""}</textarea>;
}

function parseJSON(text: string, previous: unknown): unknown {
  if (text.trim() === "") return null;
  try { return JSON.parse(text); } catch { return previous; }
}

/** WYSIWYG: a contenteditable region with a small toolbar; stores HTML. */
function RichText(p: WidgetProps) {
  let el!: HTMLDivElement;
  const emit = () => p.onChange(sanitizeHTML(el.innerHTML));
  const cmd = (c: string, arg?: string) => { el.focus(); document.execCommand(c, false, arg); emit(); };
  const tools: Array<[string, string, () => void]> = [
    ["format_bold", t("Bold"), () => cmd("bold")], ["format_italic", t("Italic"), () => cmd("italic")],
    ["format_underlined", t("Underline"), () => cmd("underline")], ["title", t("Heading"), () => cmd("formatBlock", "h2")],
    ["format_list_bulleted", t("Bulleted list"), () => cmd("insertUnorderedList")], ["format_list_numbered", t("Numbered list"), () => cmd("insertOrderedList")],
    ["link", t("Link"), () => { const url = prompt(t("Link address")); if (url && safeURL(url)) cmd("createLink", url); }],
  ];
  return (
    <div class="input editor" aria-disabled={p.disabled ? "true" : undefined}>
      <div class="editor-bar"><div role="toolbar" aria-label={t("Formatting")} class="editor-tools">
        <For each={tools}>{([icon, name, run]) => <button type="button" class="btn-icon" aria-label={name} title={name} disabled={p.disabled} onClick={run}><Icon name={icon} /></button>}</For>
      </div></div>
      <div ref={el} {...aria(p)} class="rich-text prose" role="textbox" aria-multiline="true" contenteditable={p.disabled ? "false" : "true"}
        innerHTML={sanitizeHTML((p.value as string) ?? "")} onInput={emit} />
    </div>
  );
}

/** Markdown: the source in a textarea with a formatting toolbar, and a rendered preview. */
function Markdown(p: WidgetProps) {
  let el!: HTMLTextAreaElement;
  const [preview, setPreview] = createSignal(false);
  const text = () => (p.value as string) ?? "";
  // Wraps the selection (or a placeholder) and keeps it selected.
  const wrap = (before: string, after = before, placeholder = t("text")) => {
    const a = el.selectionStart, b = el.selectionEnd, v = el.value;
    const inner = v.slice(a, b) || placeholder;
    el.value = v.slice(0, a) + before + inner + after + v.slice(b);
    p.onChange(el.value);
    el.focus();
    el.setSelectionRange(a + before.length, a + before.length + inner.length);
  };
  // Prefixes every selected line; numbered lists count up.
  const prefix = (make: (n: number) => string) => {
    const v = el.value, a = v.lastIndexOf("\n", el.selectionStart - 1) + 1;
    let b = v.indexOf("\n", el.selectionEnd);
    if (b < 0) b = v.length;
    const block = v.slice(a, b).split("\n").map((l, n) => make(n) + l).join("\n");
    el.value = v.slice(0, a) + block + v.slice(b);
    p.onChange(el.value);
    el.focus();
    el.setSelectionRange(a, a + block.length);
  };
  const link = () => wrap("[", "](https://)", t("link text"));
  const tools: Array<[string, string, () => void]> = [
    ["format_bold", t("Bold"), () => wrap("**")], ["format_italic", t("Italic"), () => wrap("*")],
    ["format_strikethrough", t("Strikethrough"), () => wrap("~~")],
    ["title", t("Heading"), () => prefix(() => "## ")],
    ["format_list_bulleted", t("Bulleted list"), () => prefix(() => "- ")], ["format_list_numbered", t("Numbered list"), () => prefix(n => `${n + 1}. `)],
    ["checklist", t("Task list"), () => prefix(() => "- [ ] ")], ["format_quote", t("Quote"), () => prefix(() => "> ")],
    ["code", t("Code"), () => wrap("`")],
    ["link", t("Link"), link],
  ];
  const onKey = (e: KeyboardEvent) => {
    if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
    const k = e.key.toLowerCase();
    if (k === "b") { e.preventDefault(); wrap("**"); }
    if (k === "i") { e.preventDefault(); wrap("*"); }
    if (k === "k") { e.preventDefault(); link(); }
  };
  return (
    <div class="input editor" aria-disabled={p.disabled ? "true" : undefined}>
      <div class="editor-bar">
        <div role="toolbar" aria-label={t("Formatting")} class="editor-tools">
          <For each={tools}>{([icon, name, run]) => <button type="button" class="btn-icon" aria-label={name} title={name} disabled={p.disabled || preview()} onClick={run}><Icon name={icon} /></button>}</For>
        </div>
        <div class="editor-modes" role="group" aria-label={t("View")}>
          <button type="button" aria-pressed={preview() ? "false" : "true"} onClick={() => setPreview(false)}>{t("Write")}</button>
          <button type="button" aria-pressed={preview() ? "true" : "false"} onClick={() => setPreview(true)}>{t("Preview")}</button>
        </div>
      </div>
      <textarea ref={el} {...aria(p)} hidden={preview()} class={"editor-source" + (p.options.editorFont === "monospace" ? " mono" : "")}
        placeholder={tx(p.options.placeholder as string)} disabled={p.disabled} onKeyDown={onKey}
        onInput={e => p.onChange(e.currentTarget.value)}>{text()}</textarea>
      <Show when={preview()}>
        <Show when={text().trim()} fallback={<p class="editor-empty">{t("Nothing to preview yet.")}</p>}>
          <div class="prose editor-preview" innerHTML={sanitizeHTML(renderMarkdown(text()))} />
        </Show>
      </Show>
    </div>
  );
}

function Tags(p: WidgetProps) {
  const list = () => (Array.isArray(p.value) ? (p.value as string[]) : typeof p.value === "string" && p.value ? p.value.split(",") : []);
  const add = (raw: string) => {
    let v = raw.trim();
    if (!v) return;
    if (p.options.whitespace) v = v.replace(/\s+/g, p.options.whitespace as string);
    if (p.options.capitalization === "lowercase") v = v.toLowerCase();
    if (p.options.capitalization === "uppercase") v = v.toUpperCase();
    if (list().includes(v)) return;
    const next = [...list(), v];
    p.onChange(p.options.alphabetize ? next.sort() : next);
  };
  return (
    <div class="grid gap-2">
      <div class="flex flex-wrap gap-1">
        <For each={list()}>{v => (
          <span class="chip">{v}<Show when={!p.disabled}><button type="button" class="bg-transparent border-0 p-0 cursor-pointer leading-none" aria-label={t("Remove {tag}", { tag: v })}
            onClick={() => p.onChange(list().filter(x => x !== v))}><Icon name="close" size={16} /></button></Show></span>
        )}</For>
      </div>
      <input {...aria(p)} class="input input-compact" placeholder={tx(p.options.placeholder as string) || t("Add a tag and press Enter")} disabled={p.disabled}
        onKeyDown={e => { if (e.key === "Enter" || e.key === ",") { e.preventDefault(); add(e.currentTarget.value); e.currentTarget.value = ""; } }} />
      <Show when={Array.isArray(p.options.presets) && (p.options.presets as string[]).length}>
        <div class="flex flex-wrap gap-1">
          <For each={p.options.presets as string[]}>{v => <button type="button" class="chip cursor-pointer" disabled={p.disabled} onClick={() => add(v)}>+ {v}</button>}</For>
        </div>
      </Show>
    </div>
  );
}

function Toggle(p: WidgetProps) {
  return (
    <div class="flex items-center gap-3 row-control">
      <button type="button" role="switch" {...aria(p)} class="switch" aria-checked={p.value === true ? "true" : "false"} disabled={p.disabled}
        onClick={() => p.onChange(!(p.value === true))} />
      <span>{tx(p.options.label as string) || (p.value === true ? t("Enabled") : t("Disabled"))}</span>
    </div>
  );
}

function Datetime(p: WidgetProps) {
  const type = p.field.type === "date" ? "date" : p.field.type === "time" ? "time" : "datetime-local";
  const toInput = (v: unknown) => {
    if (typeof v !== "string" || !v) return "";
    if (type === "datetime-local") {
      if (p.field.type === "timestamp") {
        const d = new Date(v);
        if (Number.isNaN(d.getTime())) return "";
        const pad = (n: number) => String(n).padStart(2, "0");
        return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}${p.options.includeSeconds ? ":" + pad(d.getSeconds()) : ""}`;
      }
      return v.slice(0, p.options.includeSeconds ? 19 : 16);
    }
    return type === "time" ? v.slice(0, p.options.includeSeconds ? 8 : 5) : v.slice(0, 10);
  };
  return <input {...aria(p)} class="input" type={type} step={p.options.includeSeconds ? 1 : undefined} value={toInput(p.value)} disabled={p.disabled}
    onInput={e => {
      const v = e.currentTarget.value;
      if (!v) return p.onChange(null);
      // timestamp is an instant: send it with the browser's offset.
      p.onChange(p.field.type === "timestamp" ? new Date(v).toISOString() : type === "datetime-local" && v.length === 16 ? v + ":00" : v);
    }} />;
}

function Dropdown(p: WidgetProps) {
  const list = () => choices(p.options);
  const listId = p.id + "-list";
  return (
    <Show when={!p.options.allowOther} fallback={
      <>
        <input {...aria(p)} class="input" list={listId} value={(p.value as string) ?? ""} disabled={p.disabled} placeholder={tx(p.options.placeholder as string)}
          onInput={e => p.onChange(e.currentTarget.value || null)} />
        <datalist id={listId}><For each={list()}>{c => <option value={String(c.value)}>{c.text}</option>}</For></datalist>
      </>
    }>
      <Select {...aria(p)} disabled={p.disabled} value={p.value === null || p.value === undefined ? "" : String(p.value)}
        onChange={v => { const c = list().find(x => String(x.value) === v); p.onChange(c ? c.value : null); }}
        options={[{ value: "", text: p.options.allowNone === false ? t("Choose an option") : t("None") }, ...list().map(c => ({ value: String(c.value), text: c.text }))]} />
    </Show>
  );
}

function Radios(p: WidgetProps) {
  return (
    <div role="radiogroup" {...aria(p)} class="grid gap-1 sm:grid-cols-2">
      <For each={choices(p.options)}>{c => (
        <label class="flex items-center gap-3 row-control"><input type="radio" class="size-5" name={p.id} checked={String(p.value) === String(c.value)} disabled={p.disabled}
          onChange={() => p.onChange(c.value)} />{c.text}</label>
      )}</For>
    </div>
  );
}

function Checkboxes(p: WidgetProps) {
  const list = () => (Array.isArray(p.value) ? p.value.map(String) : typeof p.value === "string" && p.value ? p.value.split(",") : []);
  return (
    <div role="group" {...aria(p)} class="grid gap-1 sm:grid-cols-2">
      <For each={choices(p.options)}>{c => (
        <label class="flex items-center gap-3 row-control"><input type="checkbox" class="size-5" checked={list().includes(String(c.value))} disabled={p.disabled}
          onChange={e => p.onChange(e.currentTarget.checked ? [...list(), String(c.value)] : list().filter(x => x !== String(c.value)))} />{c.text}</label>
      )}</For>
    </div>
  );
}

function Color(p: WidgetProps) {
  return (
    <div class="flex gap-3">
      <input type="color" class="h-10 w-10 shrink-0 rounded-[var(--theme--border-radius)] border border-line-accent p-1 bg-bg cursor-pointer" aria-label={t("Pick a color")}
        value={typeof p.value === "string" && /^#[0-9a-f]{6}$/i.test(p.value) ? p.value : "#000000"} disabled={p.disabled} onInput={e => p.onChange(e.currentTarget.value.toUpperCase())} />
      <input {...aria(p)} class="input mono" value={(p.value as string) ?? ""} disabled={p.disabled} onInput={e => p.onChange(e.currentTarget.value || null)} />
    </div>
  );
}

function IconPicker(p: WidgetProps) {
  return (
    <div class="flex items-center gap-3">
      <span class="size-11 grid place-items-center bg-bg-normal rounded-[var(--theme--border-radius)]"><Icon name={(p.value as string) || "help"} /></span>
      <input {...aria(p)} class="input mono" value={(p.value as string) ?? ""} disabled={p.disabled} placeholder="storefront" onInput={e => p.onChange(e.currentTarget.value || null)} />
    </div>
  );
}

function Slider(p: WidgetProps) {
  return (
    <div class="flex items-center gap-4 row-control">
      <input {...aria(p)} type="range" class="flex-1" min={(p.options.minValue as number) ?? 0} max={(p.options.maxValue as number) ?? 100}
        step={(p.options.stepInterval as number) ?? 1} value={Number(p.value ?? p.options.minValue ?? 0)} disabled={p.disabled}
        onInput={e => p.onChange(asNumber(p.field, e.currentTarget.value))} />
      <output for={p.id} class="min-w-12 text-end font-semibold">{p.value === null || p.value === undefined ? "—" : String(p.value)}</output>
    </div>
  );
}

/** Repeater: a JSON list of objects with simple sub-fields. */
function Repeater(p: WidgetProps) {
  const subs = () => ((p.options.fields as Array<{ field: string; name?: string; type?: string }>) ?? [{ field: "value", name: t("Value") }]);
  const rows = () => (Array.isArray(p.value) ? (p.value as Item[]) : []);
  const set = (i: number, k: string, v: unknown) => p.onChange(rows().map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  return (
    <div class="grid gap-2" role="group" {...aria(p)}>
      <For each={rows()}>{(r, i) => (
        <div class="relation-row flex-wrap py-2">
          <For each={subs()}>{s => (
            <label class="grid gap-1 flex-1 min-w-32"><span class="text-xs font-semibold">{tx(s.name) || s.field}</span>
              <input class="input input-compact" value={(r[s.field] as string) ?? ""} disabled={p.disabled}
                onInput={e => set(i(), s.field, s.type && numeric.includes(s.type) ? asNumber({ type: s.type } as Field, e.currentTarget.value) : e.currentTarget.value)} /></label>
          )}</For>
          <button type="button" class="btn-icon" aria-label={t("Remove row {n}", { n: i() + 1 })} disabled={p.disabled}
            onClick={() => p.onChange(rows().filter((_, j) => j !== i()))}><Icon name="delete" /></button>
        </div>
      )}</For>
      <div><button type="button" class="btn btn-outline" disabled={p.disabled || (!!p.options.limit && rows().length >= (p.options.limit as number))}
        onClick={() => p.onChange([...rows(), {}])}><Icon name="add" />{tx(p.options.addLabel as string) || t("Add a row")}</button></div>
    </div>
  );
}

// ---------------------------------------------------------------- relations

/** One file in the picker: its thumbnail (or a type icon), title and what it is. */
function FileTile(props: { file: Item; picked: boolean; multiple: boolean; onPick: () => void }) {
  const f = props.file as { id: string; title?: string | null; filename_download?: string | null; type?: string | null; filesize?: number | string | null; width?: number | null; height?: number | null };
  const [broken, setBroken] = createSignal(false);
  const name = () => f.title || f.filename_download || f.id;
  const ext = () => (f.filename_download?.split(".").pop() ?? f.type?.split("/").pop() ?? "").toUpperCase().slice(0, 5);
  const meta = () => [ext(), f.width && f.height ? `${f.width}×${f.height}` : "", formatSize(f.filesize, lang())].filter(x => x && x !== "—").join(" · ");
  return (
    <button type="button" class="file-tile" aria-pressed={props.multiple ? (props.picked ? "true" : "false") : undefined} title={name()} onClick={props.onPick}>
      <span class="file-thumb">
        <Show when={isImage(f.type) && !broken()} fallback={<Icon name={fileIcon(f.type)} />}>
          <img src={thumbURL(f.id, 240)} alt="" loading="lazy" decoding="async" onError={() => setBroken(true)} />
        </Show>
        <Show when={props.multiple}><span class="file-check" aria-hidden="true"><Show when={props.picked}><Icon name="check" /></Show></span></Show>
      </span>
      <span class="file-name">{name()}</span>
      <span class="file-meta">{meta()}</span>
    </button>
  );
}

/** The "Select Item" drawer (PRD EDT-3): search, a table with radios or checkboxes, confirm. */
export function SelectItems(props: { schema: Schema; collection: string; multiple: boolean; template: string; exclude?: unknown[];
  filter?: Record<string, unknown> | null; onSelect: (rows: Item[]) => void; onClose: () => void }) {
  const pk = primaryKey(props.schema, props.collection)?.field ?? "id";
  const [q, setQ] = createSignal("");
  const [rows, setRows] = createSignal<Item[] | undefined>();
  const [picked, setPicked] = createSignal<Item[]>([]);
  const [error, setError] = createSignal<string | undefined>();
  const gallery = props.collection === "tsuzuri_files";
  const [kind, setKind] = createSignal<"" | "image" | "video" | "audio" | "document">("");
  const kindFilter = (): Record<string, unknown> | undefined => {
    const k = kind();
    if (!k) return undefined;
    if (k === "document") return { _and: [{ type: { _nstarts_with: "image/" } }, { type: { _nstarts_with: "video/" } }, { type: { _nstarts_with: "audio/" } }] };
    return { type: { _starts_with: k + "/" } };
  };
  const filter = () => {
    const parts = [props.filter, kindFilter()].filter(Boolean) as Record<string, unknown>[];
    return parts.length === 0 ? undefined : parts.length === 1 ? parts[0] : { _and: parts };
  };
  const fields = () => [...new Set([pk, ...templateFields(props.template), ...(gallery ? ["title", "filename_download", "type", "filesize", "width", "height"] : [])])].join(",");
  let timer: number | undefined;
  const load = () => get<Item[]>(itemsPath(props.collection), { fields: fields(), limit: 100, search: q() || undefined, sort: gallery ? "-uploaded_on" : undefined,
    filter: filter() ? JSON.stringify(filter()) : undefined }).then(setRows, e => setError(e instanceof ApiError ? e.message : String(e)));
  onSettled(() => { void load(); });
  const label = (r: Item) => renderTemplate(props.template, r) || String(r[pk]);
  const isPicked = (r: Item) => picked().some(x => x[pk] === r[pk]);
  const shown = createMemo(() => (rows() ?? []).filter(r => !(props.exclude ?? []).includes(r[pk])));
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={t("Select item")} crumb={tx(props.collection)}
      onConfirm={props.multiple ? () => props.onSelect(picked()) : undefined}
      confirmLabel={picked().length ? t("Add {n} selected", { n: picked().length }) : t("Select")}>
      <div class="grid gap-4">
        <label class="sr-only" for="select-search">{t("Search items")}</label>
        <div class="picker-bar">
          <div class="search-field">
            <Icon name="search" />
            <input id="select-search" type="search" class="input" placeholder={t("Search…")} autofocus
              onInput={e => { setQ(e.currentTarget.value); window.clearTimeout(timer); timer = window.setTimeout(load, 300); }} />
          </div>
          <Show when={gallery && !props.filter}>
            <div class="segmented" role="group" aria-label={t("File type")}>
              <For each={[{ v: "", l: t("All") }, { v: "image", l: t("Images") }, { v: "video", l: t("Videos") }, { v: "audio", l: t("Audio") }, { v: "document", l: t("Documents") }] as const}>
                {k => <button type="button" aria-pressed={kind() === k.v ? "true" : "false"} onClick={() => { setKind(k.v); void load(); }}>{k.l}</button>}
              </For>
            </div>
          </Show>
        </div>
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <Show when={rows()} fallback={<Loading />}>
          <Show when={shown().length} fallback={<p class="m-0 text-fg-subdued">{q() ? t("Nothing matches your search.") : t("No items")}</p>}>
            <fieldset class={"border-0 p-0 m-0 min-w-0 " + (gallery ? "file-grid" : "grid gap-1")}>
              <legend class="sr-only">{props.multiple ? t("Choose items") : t("Choose an item")}</legend>
              <For each={shown()}>{r => (
                <Show when={gallery} fallback={
                <Show when={props.multiple} fallback={
                  <button type="button" class="relation-row relation-option" onClick={() => props.onSelect([r])}>
                    <span class="flex-1 truncate">{label(r)}</span><Icon name="chevron_right" />
                  </button>}>
                  <label class="relation-row relation-option" data-picked={isPicked(r) ? "" : undefined}>
                    <input type="checkbox" checked={isPicked(r)}
                      onChange={e => setPicked(p => e.currentTarget.checked ? [...p, r] : p.filter(x => x[pk] !== r[pk]))} />
                    <span class="flex-1 truncate">{label(r)}</span>
                  </label>
                </Show>}>
                  <FileTile file={r} picked={isPicked(r)} multiple={props.multiple}
                    onPick={() => props.multiple ? setPicked(p => isPicked(r) ? p.filter(x => x[pk] !== r[pk]) : [...p, r]) : props.onSelect([r])} />
                </Show>
              )}</For>
            </fieldset>
            <Show when={(rows()?.length ?? 0) >= 100}><p class="m-0 text-sm text-fg-subdued">{t("Showing the first 100. Search to narrow it down.")}</p></Show>
          </Show>
        </Show>
      </div>
    </Drawer>
  );
}

function ManyToOne(p: WidgetProps) {
  const rel = () => relation(p.schema, p.collection, p.field);
  const [open, setOpen] = createSignal(false);
  const [creating, setCreating] = createSignal(false);
  const template = () => (p.options.template as string) || (rel() as { template: string })?.template || "{{id}}";
  const relPk = () => (rel() as { pk: string })?.pk ?? "id";
  const text = () => {
    const v = p.value;
    if (v === null || v === undefined) return undefined;
    if (typeof v === "object") return renderTemplate(template(), v) || String((v as Item)[relPk()] ?? t("New item"));
    return String(v);
  };
  return (
    <Show when={rel()?.kind === "m2o"} fallback={<Notice kind="warning">{t("This field has no relation set up.")}</Notice>}>
      <div class="grid gap-2" role="group" {...aria(p)}>
        <div class="relation-row">
          <Show when={!p.disabled && p.options.enableSelect !== false}
            fallback={<span class={"flex-1 truncate" + (text() ? "" : " text-fg-subdued")}>{text() ?? t("No item selected")}</span>}>
            <button type="button" class="relation-pick" aria-haspopup="dialog" aria-label={text() ? t("Change item: {item}", { item: text()! }) : t("Select item")} onClick={() => setOpen(true)}>
              <span class={"flex-1 truncate" + (text() ? "" : " text-fg-subdued")}>{text() ?? t("Choose an item…")}</span>
              <Icon name="unfold_more" />
            </button>
          </Show>
          <Show when={text()}>
            <Show when={p.options.enableLink && typeof p.value === "object" && (p.value as Item)?.[relPk()] !== undefined}>
              <a class="btn-icon" href={contentPath((rel() as { related: string }).related, String((p.value as Item)[relPk()]))} aria-label={t("Open the related item")}><Icon name="open_in_new" /></a>
            </Show>
            <Show when={!p.disabled}><button type="button" class="btn-icon" aria-label={t("Deselect")} title={t("Deselect")} onClick={() => p.onChange(null)}><Icon name="close" /></button></Show>
          </Show>
        </div>
        <Show when={!p.disabled && p.options.enableCreate !== false}>
          <div class="flex gap-2">
            <button type="button" class="btn btn-secondary" onClick={() => setCreating(true)}><Icon name="add" />{t("Create new")}</button>
          </div>
        </Show>
      </div>
      <Show when={open()}>
        <SelectItems schema={p.schema} collection={(rel() as { related: string }).related} multiple={false} template={template()} filter={p.options.filter as Record<string, unknown>}
          onClose={() => setOpen(false)} onSelect={rows => { setOpen(false); if (rows[0]) p.onChange(rows[0]); }} />
      </Show>
      <Show when={creating()}>
        <NestedForm schema={p.schema} collection={(rel() as { related: string }).related} value={{}} title={t("Create new")}
          onClose={() => setCreating(false)} onDone={v => { setCreating(false); p.onChange(v); }} />
      </Show>
    </Show>
  );
}

/** O2M and M2M lists (EDT-3): rows from the template, Create new and Add existing. */
function RelatedList(p: WidgetProps) {
  const rel = () => relation(p.schema, p.collection, p.field);
  const rows = () => (Array.isArray(p.value) ? (p.value as Item[]) : []);
  const [open, setOpen] = createSignal(false);
  const [editing, setEditing] = createSignal<{ index: number; value: Item } | undefined>();
  const target = () => {
    const r = rel();
    if (r?.kind === "o2m") return { collection: r.related, pk: r.pk, template: (p.options.template as string) || r.template };
    if (r?.kind === "m2m") return { collection: r.related, pk: r.pk, template: (p.options.template as string) || r.template };
    return undefined;
  };
  const view = (row: Item): Item => {
    const r = rel();
    return r?.kind === "m2m" ? ((row[r.junctionField] as Item) ?? {}) : row;
  };
  const wrap = (item: Item): Item => {
    const r = rel();
    return r?.kind === "m2m" ? { [r.junctionField]: item } : item;
  };
  const linked = () => rows().map(r => view(r)[target()?.pk ?? "id"]).filter(v => v !== undefined);
  return (
    <Show when={target()} fallback={<Notice kind="warning">{t("This field has no relation set up.")}</Notice>}>
      {tg => (
        <div class="grid gap-2" role="group" {...aria(p)}>
          <Show when={rows().length} fallback={<div class="relation-row text-fg-subdued">{t("No items")}</div>}>
            <ul class="list-none m-0 p-0 grid gap-2">
              <For each={rows()}>{(row, i) => (
                <li class="relation-row">
                  <span class="flex-1 truncate">{renderTemplate(tg().template, view(row)) || String(view(row)[tg().pk] ?? t("New item"))}</span>
                  <Show when={!p.disabled}>
                    <button type="button" class="btn-icon" aria-label={t("Edit item {n}", { n: i() + 1 })} onClick={() => setEditing({ index: i(), value: view(row) })}><Icon name="edit" /></button>
                    <button type="button" class="btn-icon" aria-label={t("Remove item {n}", { n: i() + 1 })} onClick={() => p.onChange(rows().filter((_, j) => j !== i()))}><Icon name="close" /></button>
                  </Show>
                </li>
              )}</For>
            </ul>
          </Show>
          <Show when={!p.disabled}>
            <div class="flex gap-2">
              <Show when={p.options.enableCreate !== false}><button type="button" class="btn btn-secondary" onClick={() => setEditing({ index: -1, value: {} })}><Icon name="add" />{t("Create new")}</button></Show>
              <Show when={p.options.enableSelect !== false}><button type="button" class="btn btn-secondary" onClick={() => setOpen(true)}><Icon name="playlist_add" />{t("Add existing")}</button></Show>
            </div>
          </Show>
          <Show when={open()}>
            <SelectItems schema={p.schema} collection={tg().collection} multiple template={tg().template} exclude={linked()} filter={p.options.filter as Record<string, unknown>}
              onClose={() => setOpen(false)} onSelect={picked => { setOpen(false); p.onChange([...rows(), ...picked.map(wrap)]); }} />
          </Show>
          <Show when={editing()} keyed>{e => (
            <NestedForm schema={p.schema} collection={tg().collection} value={e.value} title={e.index < 0 ? t("Create new") : t("Edit item")}
              hide={rel()?.kind === "o2m" ? [(rel() as { on: string }).on] : []}
              onClose={() => setEditing(undefined)}
              onDone={v => {
                setEditing(undefined);
                if (e.index < 0) p.onChange([...rows(), wrap(v)]);
                else p.onChange(rows().map((r, j) => (j === e.index ? (rel()?.kind === "m2m" ? { ...r, [(rel() as { junctionField: string }).junctionField]: v } : v) : r)));
              }} />
          )}</Show>
        </div>
      )}
    </Show>
  );
}

/** Translations (EDT-4): one row per language with its state; edit in a drawer, side by side with another language. */
function Translations(p: WidgetProps) {
  const rel = () => relation(p.schema, p.collection, p.field);
  const rows = () => (Array.isArray(p.value) ? (p.value as Item[]) : []);
  const [languages, setLanguages] = createSignal<Item[]>([]);
  const [editing, setEditing] = createSignal<string | undefined>();
  const [compare, setCompare] = createSignal<string | undefined>(p.options.defaultOpenSplitView ? (p.options.defaultLanguage as string) : undefined);
  const langField = () => (rel() as { languageField: string } | undefined)?.languageField ?? "languages_code";
  onSettled(() => { get<Item[]>(itemsPath("languages"), { limit: 200 }).then(setLanguages, () => undefined); });
  const codeOf = (l: Item) => String(l.code ?? l.id);
  const rowFor = (code: string) => rows().find(r => String(r[langField()]) === code);
  const fields = () => {
    const r = rel();
    return r?.kind === "translations" ? collectionFields(p.schema, r.junction).filter(f => !f.schema?.is_primary_key && f.field !== r.on && f.field !== r.languageField && !f.meta?.hidden) : [];
  };
  const complete = (code: string) => {
    const row = rowFor(code);
    if (!row) return 0;
    const fs = fields();
    return fs.length ? fs.filter(f => row[f.field] !== null && row[f.field] !== undefined && row[f.field] !== "").length / fs.length : 1;
  };
  // AI-3: fill empty languages from a written one; the editor reviews and saves.
  const [aiState, setAIState] = createSignal<{ busy?: boolean; message?: string; error?: boolean }>({});
  const itemKey = () => { const k = p.item[primaryKey(p.schema, p.collection)?.field ?? "id"]; return k === undefined || k === null ? undefined : String(k); };
  const sourceLang = () => {
    const preferred = project()?.default_language;
    if (preferred && complete(preferred) > 0) return preferred;
    return languages().map(codeOf).find(c => complete(c) > 0);
  };
  async function translate() {
    const key = itemKey(), from = sourceLang();
    if (!key || !from) return;
    setAIState({ busy: true });
    try {
      const r = await request<{ drafts: Record<string, Item> }>("/ai/translate", { method: "POST", body: { collection: p.collection, item: key, field: p.field.field, from } });
      const drafts = r.data.drafts;
      const langs = Object.keys(drafts);
      if (!langs.length) { setAIState({ message: t("Every language already has text.") }); return; }
      let next = rows().slice();
      for (const code of langs) {
        const existing = next.find(row => String(row[langField()]) === code);
        next = existing ? next.map(row => (row === existing ? { ...row, ...drafts[code] } : row)) : [...next, { [langField()]: code, ...drafts[code] }];
      }
      p.onChange(next);
      markAIAssisted(p.collection, key);
      setAIState({ message: t("Machine translations added for {languages}. Review them, then save.", { languages: langs.join(", ") }) });
    } catch (e) { setAIState({ message: e instanceof ApiError ? e.message : String(e), error: true }); }
  }
  return (
    <Show when={rel()?.kind === "translations"} fallback={<Notice kind="warning">{t("This field has no relation set up.")}</Notice>}>
      <Show when={aiStatus()?.translation.enabled && !p.disabled && itemKey() && sourceLang()}>
        <div class="flex flex-wrap items-center gap-3 mb-2">
          <button type="button" class="btn btn-outline" aria-disabled={aiState().busy ? "true" : undefined} onClick={() => !aiState().busy && void translate()}>
            <Icon name={aiState().busy ? "hourglass_empty" : "translate"} />{t("Translate empty languages from {language}", { language: sourceLang()! })}</button>
          <span class="text-sm text-fg-subdued">{t("Uses {provider}.", { provider: aiStatus()?.translation.provider ?? "—" })}</span>
        </div>
      </Show>
      <div role="status" aria-live="polite"><Show when={aiState().message}>
        <p class={"m-0 mb-2 text-sm " + (aiState().error ? "text-danger" : "text-success")}>{aiState().message}</p></Show></div>
      <ul class="list-none m-0 p-0 grid gap-2" role="group" {...aria(p)}>
        <For each={languages()}>{l => (
          <li class="relation-row">
            <span class="chip mono">{codeOf(l)}</span>
            <span class="flex-1">{String(l.name ?? codeOf(l))}</span>
            <span class="text-xs">{rowFor(codeOf(l)) ? t("{n}% complete", { n: Math.round(complete(codeOf(l)) * 100) }) : t("Not translated")}</span>
            <button type="button" class="btn-icon" aria-label={t("Edit the {language} translation", { language: String(l.name ?? codeOf(l)) })} disabled={p.disabled}
              onClick={() => setEditing(codeOf(l))}><Icon name="edit" /></button>
            <Show when={rowFor(codeOf(l)) && !p.disabled}>
              <button type="button" class="btn-icon" aria-label={t("Delete the {language} translation", { language: String(l.name ?? codeOf(l)) })}
                onClick={() => p.onChange(rows().filter(r => String(r[langField()]) !== codeOf(l)))}><Icon name="delete" /></button>
            </Show>
          </li>
        )}</For>
      </ul>
      <Show when={editing()} keyed>{code => {
        const [draft, setDraft] = createSignal<Item>({ ...(rowFor(code) ?? { [langField()]: code }) });
        const other = () => (compare() && compare() !== code ? rowFor(compare()!) : undefined);
        return (
          <Drawer open onOpenChange={o => { if (!o) setEditing(undefined); }} title={t("Translation")} crumb={code}
            onConfirm={() => { const d = draft(); setEditing(undefined); p.onChange(rowFor(code) ? rows().map(r => (String(r[langField()]) === code ? d : r)) : [...rows(), d]); }}>
            <div class="grid gap-6">
              <label class="flex items-center gap-2">{t("Compare with")}
                <Select compact class="w-auto" value={compare() ?? ""} onChange={v => setCompare(v || undefined)}
                  options={[{ value: "", text: t("Nothing") }, ...languages().filter(l => codeOf(l) !== code).map(l => ({ value: codeOf(l), text: codeOf(l) }))]} />
              </label>
              <div class={other() ? "grid md:grid-cols-2 gap-8" : "grid gap-8"}>
                <div class="grid gap-6">
                  <For each={fields()}>{f => (
                    <FieldControl field={f} value={draft()[f.field]} onChange={v => setDraft(d => ({ ...d, [f.field]: v }))} schema={p.schema}
                      collection={(rel() as { junction: string }).junction} item={draft()} chip={code} />
                  )}</For>
                </div>
                <Show when={other()}>{o => (
                  <div class="grid gap-6 border-s-2 border-dashed border-line ps-8 content-start" aria-label={t("Reference translation")}>
                    <For each={fields()}>{f => (
                      <div class="grid gap-2">
                        <span class="field-label">{fieldLabel(f)} <span class="chip mono">{compare()}</span></span>
                        <div class="text-fg whitespace-pre-wrap">{String(o()[f.field] ?? "—")}</div>
                      </div>
                    )}</For>
                  </div>
                )}</Show>
              </div>
            </div>
          </Drawer>
        );
      }}</Show>
    </Show>
  );
}

/** A drawer with the related collection's form, for create and edit in relations. */
export function NestedForm(props: { schema: Schema; collection: string; value: Item; title: string; hide?: string[]; onClose: () => void; onDone: (v: Item) => void }) {
  const [draft, setDraft] = createSignal<Item>({ ...props.value });
  const fields = () => collectionFields(props.schema, props.collection).filter(f => !f.meta?.hidden && !f.schema?.is_primary_key && !(props.hide ?? []).includes(f.field)
    && !f.meta?.special?.some(s => ["user-created", "user-updated", "date-created", "date-updated"].includes(s)));
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={props.title} crumb={tx(props.collection)} onConfirm={() => props.onDone(draft())}>
      <div class="form-grid">
        <For each={fields()}>{f => (
          <div data-width={f.meta?.width === "half" ? "half" : "full"}>
            <FieldControl field={f} value={draft()[f.field]} onChange={v => setDraft(d => ({ ...d, [f.field]: v }))} schema={props.schema} collection={props.collection} item={draft()} />
          </div>
        )}</For>
      </div>
    </Drawer>
  );
}

/** File and Image (AST): preview, upload a new file, or choose one from the library. */
function FileField(p: WidgetProps) {
  const [open, setOpen] = createSignal(false);
  const [progress, setProgress] = createSignal<number | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [viewing, setViewing] = createSignal(false);
  const file = () => (p.value && typeof p.value === "object" ? (p.value as Item) : p.value ? { id: p.value } : undefined);
  const image = () => p.field.meta?.interface === "file-image";
  // A file read without its type (only the key) is still an image when the field is an image field.
  const preview = (): PreviewFile | undefined => { const f = file(); return f ? { ...(f as PreviewFile), id: String(f.id), type: (f.type as string | undefined) ?? (image() ? "image/jpeg" : undefined) } : undefined; };
  async function upload(f: File) {
    setError(undefined);
    try {
      const row = await uploadFile(f, { folder: (p.options.folder as string) ?? "" }, setProgress);
      p.onChange(row);
    } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); }
    setProgress(undefined);
  }
  return (
    <div class="grid gap-2" role="group" {...aria(p)}>
      <Show when={file()} fallback={<p class="m-0 text-fg-subdued">{t("No file selected")}</p>}>
        {f => (
          <div class="relation-row py-2">
            <Show when={isImage(preview()?.type)} fallback={<span class="file-field-icon"><Icon name={fileIcon(f().type as string)} size={24} /></span>}>
              <button type="button" class={"file-field-thumb" + (image() ? " large" : "")} aria-label={t("View {name}", { name: String(f().title ?? f().filename_download ?? f().id) })}
                title={t("View")} onClick={() => setViewing(true)}>
                <FilePreview file={preview()!} size={image() ? 96 : 40} />
                <span class="thumb-zoom" aria-hidden="true"><Icon name="open_in_full" /></span>
              </button>
            </Show>
            <span class="grid flex-1 min-w-0">
              <span class="truncate text-fg-accent">{String(f().title ?? f().filename_download ?? f().id)}</span>
              <Show when={f().filesize || f().width}><span class="file-meta">{[f().width && f().height ? `${f().width}×${f().height}` : "", formatSize(f().filesize as number, lang())].filter(x => x && x !== "—").join(" · ")}</span></Show>
            </span>
            <a class="btn-icon" href={assetURL(String(f().id), { download: "true" })} aria-label={t("Download")} download><Icon name="download" /></a>
            <Show when={!p.disabled}><button type="button" class="btn-icon" aria-label={t("Deselect")} onClick={() => p.onChange(null)}><Icon name="close" /></button></Show>
          </div>
        )}
      </Show>
      <Show when={viewing() && preview()}>{v => <Lightbox files={[v()]} index={0} onClose={() => setViewing(false)} />}</Show>
      <Show when={progress() !== undefined}><progress class="w-full" max="1" value={progress()} aria-label={t("Uploading")} /></Show>
      <Show when={error()}>{m => <span class="field-error" role="alert"><Icon name="error" size={18} />{m()}</span>}</Show>
      <Show when={!p.disabled}>
        <div class="flex flex-wrap gap-2">
          <label class="btn btn-outline cursor-pointer"><Icon name="upload" />{t("Upload a file")}
            <input type="file" class="sr-only" accept={image() ? "image/*" : undefined} onChange={e => { const f = e.currentTarget.files?.[0]; if (f) void upload(f); e.currentTarget.value = ""; }} /></label>
          <button type="button" class="btn btn-outline" onClick={() => setOpen(true)}><Icon name="folder_open" />{t("Choose from library")}</button>
        </div>
      </Show>
      <Show when={open()}>
        <SelectItems schema={p.schema} collection="tsuzuri_files" multiple={false} template="{{title}}"
          filter={image() ? { type: { _starts_with: "image/" } } : (p.options.folder ? { folder: { _eq: p.options.folder } } : null)}
          onClose={() => setOpen(false)} onSelect={rows => { setOpen(false); if (rows[0]) p.onChange(rows[0]); }} />
      </Show>
    </div>
  );
}

/** Collection item dropdown: a collection and a key, stored as {collection, key}. */
function CollectionItem(p: WidgetProps) {
  const value = () => (p.value as { key?: unknown; collection?: string } | null) ?? {};
  const [open, setOpen] = createSignal(false);
  const collection = () => (p.options.selectedCollection as string) || value().collection || "";
  return (
    <div class="grid gap-2" role="group" {...aria(p)}>
      <Show when={value().key !== undefined && value().key !== null} fallback={<p class="m-0 text-fg-subdued">{t("No item selected")}</p>}>
        <div class="relation-row"><span class="flex-1">{collection()} #{String(value().key)}</span>
          <button type="button" class="btn-icon" aria-label={t("Deselect")} disabled={p.disabled} onClick={() => p.onChange(null)}><Icon name="close" /></button></div>
      </Show>
      <Show when={collection() && !p.disabled}><div><button type="button" class="btn btn-outline" onClick={() => setOpen(true)}><Icon name="list" />{t("Select item")}</button></div></Show>
      <Show when={open()}>
        <SelectItems schema={p.schema} collection={collection()} multiple={false} template={(p.options.template as string) || `{{${primaryKey(p.schema, collection())?.field ?? "id"}}}`}
          onClose={() => setOpen(false)} onSelect={rows => { setOpen(false); const pk = primaryKey(p.schema, collection())?.field ?? "id"; if (rows[0]) p.onChange({ collection: collection(), key: rows[0][pk] }); }} />
      </Show>
    </div>
  );
}

/** A geometry as GeoJSON. A point is edited as latitude and longitude; other shapes as GeoJSON text. */
function Location(p: WidgetProps) {
  const point = () => p.field.type === "geometry.Point";
  const value = () => (p.value && typeof p.value === "object" ? (p.value as { type?: string; coordinates?: unknown }) : undefined);
  const coords = () => { const c = value()?.coordinates; return Array.isArray(c) && value()?.type === "Point" ? c as number[] : undefined; };
  const [text, setText] = createSignal(p.value ? JSON.stringify(p.value, null, 2) : "");
  const [error, setError] = createSignal<string | undefined>();
  const setPoint = (lng: string, lat: string) => {
    if (lng === "" && lat === "") { setError(undefined); p.onChange(null); return; }
    const x = Number(lng), y = Number(lat);
    if (lng === "" || lat === "" || !Number.isFinite(x) || !Number.isFinite(y) || Math.abs(y) > 90 || Math.abs(x) > 180) {
      setError(t("Latitude is −90 to 90 and longitude −180 to 180.")); return;
    }
    setError(undefined);
    p.onChange({ type: "Point", coordinates: [x, y] });
  };
  let lat!: HTMLInputElement, lng!: HTMLInputElement;
  return (
    <div class="grid gap-2 min-w-0" role="group" {...aria(p)}>
      <Show when={point()} fallback={
        <textarea class="input mono py-3 min-h-36" value={text()} disabled={p.disabled} spellcheck={false}
          placeholder={'{ "type": "Polygon", "coordinates": [...] }'} aria-invalid={error() ? "true" : undefined}
          onInput={e => {
            const v = e.currentTarget.value; setText(v);
            if (!v.trim()) { setError(undefined); p.onChange(null); return; }
            try {
              const g = JSON.parse(v);
              if (!g || typeof g !== "object" || typeof g.type !== "string") throw new Error();
              setError(undefined); p.onChange(g);
            } catch { setError(t("Enter a GeoJSON geometry, for example {example}.", { example: '{"type":"Point","coordinates":[106.8,-6.2]}' })); }
          }} />
      }>
        <div class="grid grid-cols-2 gap-3">
          <label class="field min-w-0"><span class="field-label">{t("Latitude")}</span>
            <input ref={lat} class="input mono" inputmode="decimal" value={coords()?.[1] ?? ""} disabled={p.disabled} placeholder="-6.2" onInput={() => setPoint(lng.value.trim(), lat.value.trim())} /></label>
          <label class="field min-w-0"><span class="field-label">{t("Longitude")}</span>
            <input ref={lng} class="input mono" inputmode="decimal" value={coords()?.[0] ?? ""} disabled={p.disabled} placeholder="106.8" onInput={() => setPoint(lng.value.trim(), lat.value.trim())} /></label>
        </div>
      </Show>
      <Show when={error()} fallback={<span class="field-hint">{point() ? t("Coordinates in WGS 84, as on most maps.") : t("GeoJSON geometry in WGS 84 (longitude, latitude).")}</span>}>
        {m => <span class="field-error" role="alert">{m()}</span>}
      </Show>
    </div>
  );
}

export function Widget(p: WidgetProps) {
  const id = () => p.field.meta?.interface ?? "";
  return (
    <Switch fallback={<Input {...p} />}>
      <Match when={id() === "input-multiline"}><Textarea {...p} /></Match>
      <Match when={id() === "input-rich-text-md"}><Markdown {...p} /></Match>
      <Match when={id() === "map" || (isGeometry(p.field.type) && id() !== "input-code")}><Location {...p} /></Match>
      <Match when={id() === "input-code" || (p.field.type === "json" && !["tags", "list", "select-multiple-dropdown", "select-multiple-checkbox", "collection-item-dropdown"].includes(id()))}><Textarea {...p} mono /></Match>
      <Match when={id() === "input-rich-text-html"}><RichText {...p} /></Match>
      <Match when={id() === "tags"}><Tags {...p} /></Match>
      <Match when={id() === "boolean" || (p.field.type === "boolean" && !id())}><Toggle {...p} /></Match>
      <Match when={id() === "datetime" || (["date", "time", "dateTime", "timestamp"].includes(p.field.type) && !id())}><Datetime {...p} /></Match>
      <Match when={id() === "select-dropdown"}><Dropdown {...p} /></Match>
      <Match when={id() === "select-radio"}><Radios {...p} /></Match>
      <Match when={id() === "select-multiple-dropdown" || id() === "select-multiple-checkbox"}><Checkboxes {...p} /></Match>
      <Match when={id() === "select-color"}><Color {...p} /></Match>
      <Match when={id() === "select-icon"}><IconPicker {...p} /></Match>
      <Match when={id() === "slider"}><Slider {...p} /></Match>
      <Match when={id() === "list"}><Repeater {...p} /></Match>
      <Match when={id() === "input-hash" || p.field.type === "hash"}><Input {...p} options={{ ...p.options, masked: true }} /></Match>
      <Match when={id() === "select-dropdown-m2o" || id() === "select-dropdown-user" || (relation(p.schema, p.collection, p.field)?.kind === "m2o" && !["file", "file-image"].includes(id()))}><ManyToOne {...p} /></Match>
      <Match when={id() === "file" || id() === "file-image"}><FileField {...p} /></Match>
      <Match when={id() === "translations" || p.field.meta?.special?.includes("translations")}><Translations {...p} /></Match>
      <Match when={["list-o2m", "list-m2m", "list-o2m-tree-view", "files"].includes(id()) || ["o2m", "m2m"].includes(relation(p.schema, p.collection, p.field)?.kind ?? "")}><RelatedList {...p} /></Match>
      <Match when={id() === "collection-item-dropdown"}><CollectionItem {...p} /></Match>
    </Switch>
  );
}

let seq = 0;

/** A labelled field: label, widget, note and error, linked for assistive tech. */
export function FieldControl(props: { field: Field; value: unknown; onChange: (v: unknown) => void; schema: Schema; collection: string; item: Item;
  readonly?: boolean; required?: boolean; options?: Record<string, unknown>; error?: string; chip?: string }) {
  const id = `field-${props.field.field}-${++seq}`;
  const iface = () => interfaceById(props.field.meta?.interface);
  const options = () => withDefaults(iface()?.options ?? [], { ...(props.field.meta?.options ?? {}), ...(props.options ?? {}) });
  const note = () => tx(props.field.meta?.note);
  const describedBy = () => [props.error ? id + "-error" : "", note() ? id + "-note" : ""].filter(Boolean).join(" ") || undefined;
  const label = () => fieldLabel(props.field);
  const presentation = () => props.field.meta?.special?.includes("no-data");
  return (
    <Show when={!presentation()} fallback={<Presentation field={props.field} options={options()} />}>
      <div class="field">
        <label class="field-label" for={id} id={id + "-label"}>
          {label()}<Show when={props.required ?? props.field.meta?.required}><span class="required" aria-hidden="true">*</span><span class="sr-only">{t("required")}</span></Show>
          <Show when={props.chip}><span class="chip mono ms-2">{props.chip}</span></Show>
          <Show when={props.readonly ?? props.field.meta?.readonly}><Icon name="lock" size={16} label={t("Read-only")} class="ms-1 text-fg-subdued" /></Show>
        </label>
        <Widget id={id} field={props.field} value={props.value} onChange={props.onChange} options={options()} disabled={!!(props.readonly ?? props.field.meta?.readonly)}
          invalid={!!props.error} describedBy={describedBy()} schema={props.schema} collection={props.collection} item={props.item} />
        <Show when={props.error}><span id={id + "-error"} class="field-error"><Icon name="error" size={18} />{props.error}</span></Show>
        <Show when={note()}><span id={id + "-note"} class="field-hint">{note()}</span></Show>
      </div>
    </Show>
  );
}

/** Header, divider and notice: layout only, no data. */
function Presentation(props: { field: Field; options: Record<string, unknown> }) {
  const o = props.options;
  const id = () => props.field.meta?.interface;
  return (
    <Switch fallback={null}>
      <Match when={id() === "presentation-divider"}>
        <div class="grid gap-2 pt-4" role="separator" aria-label={tx(o.title as string) || undefined}>
          <Show when={o.title}><h3 class="text-base font-semibold flex items-center gap-2 m-0" style={o.color ? { color: o.color as string } : undefined}>
            <Show when={o.icon}><Icon name={o.icon as string} /></Show>{tx(o.title as string)}</h3></Show>
          <hr class="m-0 border-0 h-0.5" style={{ background: `color-mix(in srgb, transparent, ${(o.color as string) || "var(--theme--border-color-accent)"} 40%)` }} />
        </div>
      </Match>
      <Match when={id() === "presentation-header"}>
        <div class="grid gap-1"><h3 class="text-lg font-semibold m-0">{tx(o.title as string)}</h3><Show when={o.subtitle}><p class="m-0 text-fg-subdued">{tx(o.subtitle as string)}</p></Show></div>
      </Match>
      <Match when={id() === "presentation-notice"}>
        <Notice kind={(o.type as "info" | "success" | "warning" | "danger") ?? "info"}>{tx(o.text as string)}</Notice>
      </Match>
    </Switch>
  );
}

export { lang };
