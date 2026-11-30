import { Button } from "@kobalte/core/button";
import { Combobox } from "@kobalte/core/combobox";
import { Dialog } from "@kobalte/core/dialog";
import { createSignal, For, onCleanup, onSettled, Show } from "solid-js";
import { object, type Auth, type Session } from "./auth";
import { display, itemId, listURL, parsePage, request } from "./content";
import type { Collection, Field } from "./schema";

import { apiRoutes } from "./routes";
type Values = Record<string, unknown>;
type Draft = { id: string; collection: string; businessId: string | null; revision: number; publishedRevision: number | null; values: Values; publishedValues: Values; updatedAt: string };
type RelationOption = { value: string; label: string };
type State = { kind: "loading" } | { kind: "error"; message: string } | { kind: "ready"; draft: Draft };

function parseDraft(body: unknown): Draft | undefined {
  if (!object(body) || body.error !== null || !object(body.data)) return undefined;
  const d = body.data;
  if (typeof d.id !== "string" || typeof d.collection !== "string" || !(d.businessId === null || typeof d.businessId === "string")
    || typeof d.revision !== "number" || !(d.publishedRevision === null || typeof d.publishedRevision === "number")
    || !object(d.values) || !object(d.publishedValues) || typeof d.updatedAt !== "string") return undefined;
  return d as Draft;
}

async function problem(response: Response): Promise<{ message: string; fields: Record<string, string>; current?: Draft }> {
  try {
    const body: unknown = await response.json();
    if (object(body) && object(body.error)) {
      const details = object(body.error.details) ? body.error.details : undefined;
      const fields = details && object(details.fields) ? Object.fromEntries(Object.entries(details.fields).filter((v): v is [string, string] => typeof v[1] === "string")) : {};
      const current = details && object(details.current) ? parseDraft({ error: null, data: details.current }) : undefined;
      return { message: typeof body.error.message === "string" ? body.error.message : `Request failed (HTTP ${response.status}).`, fields, current };
    }
  } catch { /* generic below */ }
  return { message: `Request failed (HTTP ${response.status}).`, fields: {} };
}

function inputValue(value: unknown): string { return value === null || value === undefined ? "" : typeof value === "string" ? value : String(value); }
function equal(a: unknown, b: unknown): boolean { return JSON.stringify(a ?? null) === JSON.stringify(b ?? null); }

export function DraftEditor(props: { auth: Auth; owner: Session; collection: Collection; sourceId: string; onClose(): void }) {
  const [state, setState] = createSignal<State>({ kind: "loading" });
  const [values, setValues] = createSignal<Values>({});
  const [dirty, setDirty] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [status, setStatus] = createSignal("Creating a private draft…");
  const [errors, setErrors] = createSignal<Record<string, string>>({});
  const [confirm, setConfirm] = createSignal<"publish" | "unpublish" | undefined>();
  const [relations, setRelations] = createSignal<Record<string, RelationOption[]>>({});
  let controller = new AbortController();

  const writable = () => props.collection.fields.filter(field => field.writable && field.type !== "relation-list");
  const csrf = () => props.owner.kind === "signed-in" ? props.owner.csrfToken : "";
  const endpoint = (id?: string, action?: "publish" | "unpublish") => id === undefined
    ? apiRoutes.drafts(props.collection.name)
    : action === "publish" ? apiRoutes.publishDraft(props.collection.name, id)
    : action === "unpublish" ? apiRoutes.unpublishDraft(props.collection.name, id)
    : apiRoutes.draft(props.collection.name, id);
  const mutation = (body: unknown): RequestInit => ({ method: "POST", headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf() }, body: JSON.stringify(body) });

  async function create() {
    try {
      const response = await request(props.owner, endpoint(), controller.signal, mutation({ sourceId: props.sourceId }));
      if (!response.ok) { const p = await problem(response); setState({ kind: "error", message: p.message }); setStatus(p.message); return; }
      const draft = parseDraft(await response.json());
      if (!draft) throw new Error("invalid draft");
      setValues({ ...draft.values }); setState({ kind: "ready", draft }); setStatus(`Private draft revision ${draft.revision} ready.`);
    } catch {
      if (!controller.signal.aborted) { setState({ kind: "error", message: "Could not create the draft. Check your connection, then retry." }); setStatus("Could not create the draft."); }
    }
  }

  onSettled(() => {
    const warn = (event: BeforeUnloadEvent) => { if (dirty()) event.preventDefault(); };
    window.addEventListener("beforeunload", warn);
    void create();
    return () => { window.removeEventListener("beforeunload", warn); controller.abort(); };
  });
  onCleanup(() => controller.abort());

  function change(field: Field, value: unknown) {
    setValues(current => ({ ...current, [field.name]: value })); setDirty(true); setErrors(current => { const next = { ...current }; delete next[`values.${field.name}`]; return next; });
  }

  async function save() {
    const current = state(); if (current.kind !== "ready" || busy()) return;
    setBusy(true); setStatus("Saving draft…"); setErrors({});
    try {
      const response = await request(props.owner, endpoint(current.draft.id), controller.signal, {
        method: "PUT", headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf() },
        body: JSON.stringify({ expectedRevision: current.draft.revision, values: Object.fromEntries(writable().map(field => [field.name, values()[field.name]])) }),
      });
      if (!response.ok) {
        const p = await problem(response); setErrors(p.fields);
        if (response.status === 409 && p.current) setState({ kind: "ready", draft: p.current });
        setStatus(response.status === 409 ? "Conflict: your input is preserved. Compare it with the latest revision, then save again." : p.message); return;
      }
      const draft = parseDraft(await response.json()); if (!draft) throw new Error("invalid draft");
      setValues({ ...draft.values }); setState({ kind: "ready", draft }); setDirty(false); setStatus(`Draft revision ${draft.revision} saved.`);
    } catch { if (!controller.signal.aborted) setStatus("Could not save the draft. Your input is preserved."); }
    finally { setBusy(false); }
  }

  async function act(action: "publish" | "unpublish") {
    const current = state(); if (current.kind !== "ready" || busy()) return;
    setBusy(true); setConfirm(undefined); setStatus(action === "publish" ? "Publishing…" : "Unpublishing…");
    try {
      const response = await request(props.owner, endpoint(current.draft.id, action), controller.signal, mutation({ expectedRevision: current.draft.revision }));
      if (!response.ok) { const p = await problem(response); if (response.status === 409 && p.current) setState({ kind: "ready", draft: p.current }); setStatus(p.message); return; }
      const draft = parseDraft(await response.json()); if (!draft) throw new Error("invalid draft");
      setState({ kind: "ready", draft }); setValues({ ...draft.values }); setDirty(false);
      setStatus(action === "publish" ? `Revision ${draft.revision} is live.` : "The item is no longer publicly visible.");
    } catch { if (!controller.signal.aborted) setStatus(`Could not ${action}. No publication state changed.`); }
    finally { setBusy(false); }
  }

  async function relationOptions(field: Field) {
    if (!field.targetCollection || relations()[field.name]) return;
    const target: Collection = { name: field.targetCollection, label: field.targetCollection, editorial: false, publish: false, fields: [], primaryKey: "id" };
    try {
      const response = await request(props.owner, listURL(target, { sort: [], filters: [], search: "" }, null), controller.signal);
      const page = response.ok ? parsePage(await response.json()) : undefined;
      if (!page) return;
      setRelations(current => ({ ...current, [field.name]: page.items.flatMap(item => {
        const id = itemId(target, item); if (!id) return [];
        const label = Object.values(item).find(value => typeof value === "string" && value !== id);
        return [{ value: id, label: typeof label === "string" ? label : id }];
      }) }));
    } catch { /* field remains usable with its current value */ }
  }

  const fieldID = (field: Field) => `draft-field-${field.name}`;

  function fieldInput(field: Field) {
    const described = errors()[`values.${field.name}`] ? `${field.name}-error` : undefined;
    if (field.widget === "checkbox") return <input id={fieldID(field)} type="checkbox" checked={values()[field.name] === true} aria-describedby={described} onChange={e => change(field, e.currentTarget.checked)} />;
    if (field.widget === "relation") {
      void relationOptions(field); const options = () => relations()[field.name] ?? [];
      return <Combobox<RelationOption> options={options()} optionValue="value" optionTextValue="label"
        value={options().find(option => option.value === inputValue(values()[field.name])) ?? null}
        onChange={option => change(field, option ? (field.type === "integer" ? Number(option.value) : option.value) : null)}
        itemComponent={p => <Combobox.Item item={p.item}><Combobox.ItemLabel>{p.item.rawValue.label}</Combobox.ItemLabel></Combobox.Item>}>
        <Combobox.Control aria-label={field.label}><Combobox.Input id={fieldID(field)} aria-describedby={described} /><Combobox.Trigger aria-label={`Choose ${field.label}`}>⌄</Combobox.Trigger></Combobox.Control>
        <Combobox.Portal><Combobox.Content><Combobox.Listbox /></Combobox.Content></Combobox.Portal>
      </Combobox>;
    }
    if (field.widget === "textarea") return <textarea id={fieldID(field)} value={inputValue(values()[field.name])} aria-describedby={described} onInput={e => change(field, e.currentTarget.value)} />;
    return <input id={fieldID(field)} type={field.type === "integer" || field.type === "number" ? "number" : field.type === "date" ? "date" : "text"}
      value={inputValue(values()[field.name])} aria-describedby={described} onInput={e => change(field, field.type === "integer" || field.type === "number" ? Number(e.currentTarget.value) : e.currentTarget.value)} />;
  }

  function close() { if (!dirty() || window.confirm("Discard unsaved draft changes?")) props.onClose(); }

  return <section class="draft-editor" aria-labelledby="draft-title" aria-busy={state().kind === "loading" || busy() ? "true" : "false"}>
    <h3 id="draft-title">Edit private draft</h3>
    <p class="result" role="status" aria-atomic="true">{status()}</p>
    <Show when={state().kind === "error"}><Button type="button" onClick={() => { controller.abort(); controller = new AbortController(); setState({kind:"loading"}); void create(); }}>Retry draft</Button></Show>
    <Show when={(() => { const current = state(); return current.kind === "ready" ? current.draft : undefined; })()}>{draft => <>
      <form onSubmit={event => { event.preventDefault(); void save(); }}>
        <For each={writable()}>{field => <div class="form-field">
          <label for={fieldID(field)}>{field.label}</label>{fieldInput(field)}
          <Show when={errors()[`values.${field.name}`]}>{message => <p id={`${field.name}-error`} class="field-error">{message()}</p>}</Show>
        </div>}</For>
        <div class="inline"><Button type="submit" aria-disabled={busy() ? "true" : "false"}>Save draft</Button><Button type="button" class="secondary" onClick={close}>Close editor</Button></div>
      </form>
      <section aria-labelledby="diff-title"><h4 id="diff-title">Changes from published revision</h4>
        <table><thead><tr><th scope="col">Field</th><th scope="col">Published</th><th scope="col">Draft</th></tr></thead>
          <tbody><For each={writable().filter(field => !equal(draft().publishedValues[field.name], values()[field.name]))}>{field => <tr><th scope="row">{field.label}</th><td>{display(draft().publishedValues[field.name]) || "Empty"}</td><td>{display(values()[field.name]) || "Empty"}</td></tr>}</For></tbody>
        </table>
      </section>
      <Show when={props.collection.publish}><div class="inline">
        <Button type="button" onClick={() => setConfirm("publish")}>Publish revision {draft().revision}</Button>
        <Show when={draft().publishedRevision !== null}><Button type="button" class="secondary" onClick={() => setConfirm("unpublish")}>Unpublish</Button></Show>
      </div></Show>
    </>}</Show>
    <Dialog open={confirm() !== undefined} onOpenChange={open => { if (!open) setConfirm(undefined); }}>
      <Dialog.Portal><Dialog.Overlay class="dialog-overlay"/><Dialog.Content class="dialog-content">
        <Dialog.Title>{confirm() === "publish" ? "Publish this revision?" : "Unpublish this item?"}</Dialog.Title>
        <Dialog.Description>{confirm() === "publish" ? "Anonymous readers will see these committed values." : "Anonymous list, detail and relation reads will stop returning this item."}</Dialog.Description>
        <div class="inline"><Button type="button" onClick={() => void act(confirm()!)}>Confirm {confirm()}</Button><Dialog.CloseButton class="secondary">Cancel</Dialog.CloseButton></div>
      </Dialog.Content></Dialog.Portal>
    </Dialog>
  </section>;
}
