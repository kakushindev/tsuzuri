// Settings › Flows (PRD FLW-1..4): the flow list, the canvas with the
// trigger and operation graph, and run logs.
import { createMemo, createSignal, For, onSettled, Show } from "solid-js";
import type { OptionDef } from "../catalogue/catalogue.ts";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { OptionsForm, SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice, Loading } from "../components/Notice.tsx";
import { HeaderActions } from "../components/HeaderActions.tsx";
import { API, ApiError, get, request } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { BASE, navigate } from "../lib/router.ts";
import { collections } from "../lib/session.ts";

export type Flow = {
  id: string; name: string; icon: string | null; color: string | null; description: string | null; status: "active" | "inactive";
  trigger: Trigger | null; accountability: "all" | "activity" | null; options: Record<string, unknown>; operation: string | null; operations?: Op[];
};
export type Op = {
  id: string; name: string | null; key: string; type: OpType; position_x: number; position_y: number; options: Record<string, unknown>;
  resolve: string | null; reject: string | null; flow: string;
};
type Trigger = "event" | "webhook" | "schedule" | "operation" | "manual";
type OpType = "condition" | "exec" | "item-create" | "item-read" | "item-update" | "item-delete" | "mail" | "notification" | "request"
  | "transform" | "trigger" | "sleep" | "log" | "json-web-token" | "throw-error";
type Run = { id: number; status: "running" | "success" | "failed"; started_at: string; finished_at: string | null; error: string | null;
  trigger?: unknown; steps?: Array<{ key: string; type: string; status: string; error?: string; result?: unknown; options?: unknown; duration_ms: number }> };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));

const triggers = (): Array<{ value: Trigger; text: string; icon: string; hint: string }> => [
  { value: "event", text: t("Event hook"), icon: "bolt", hint: t("Runs when items are created, updated or deleted.") },
  { value: "webhook", text: t("Webhook"), icon: "webhook", hint: t("Runs when a URL is called.") },
  { value: "schedule", text: t("Schedule"), icon: "schedule", hint: t("Runs on a cron schedule.") },
  { value: "operation", text: t("Another automation"), icon: "account_tree", hint: t("Runs when another automation triggers it.") },
  { value: "manual", text: t("Manual"), icon: "touch_app", hint: t("Runs from a button on items.") },
];

const opTypes = (): Array<{ value: OpType; text: string; icon: string }> => [
  { value: "condition", text: t("Condition"), icon: "rule" },
  { value: "exec", text: t("Run script"), icon: "code" },
  { value: "item-create", text: t("Create data"), icon: "add_circle" },
  { value: "item-read", text: t("Read data"), icon: "visibility" },
  { value: "item-update", text: t("Update data"), icon: "edit" },
  { value: "item-delete", text: t("Delete data"), icon: "delete" },
  { value: "mail", text: t("Send email"), icon: "mail" },
  { value: "notification", text: t("Send notification"), icon: "notifications" },
  { value: "request", text: t("Webhook / request URL"), icon: "cloud_upload" },
  { value: "transform", text: t("Transform payload"), icon: "transform" },
  { value: "trigger", text: t("Trigger automation"), icon: "bolt" },
  { value: "sleep", text: t("Sleep"), icon: "hourglass_empty" },
  { value: "log", text: t("Log to console"), icon: "terminal" },
  { value: "json-web-token", text: t("JSON web token"), icon: "key" },
  { value: "throw-error", text: t("Throw error"), icon: "error" },
];

const collectionChoices = () => collections().filter(c => !c.collection.startsWith("tsuzuri_") && c.schema)
  .map(c => ({ value: c.collection, text: () => c.collection }));

const templateHint = () => t("Use {{ $trigger.payload.title }}, {{ $last }} or an operation key to insert values.");

function triggerDefs(trigger: Trigger | null): OptionDef[] {
  switch (trigger) {
    case "event":
      return [
        { field: "type", name: () => t("Type"), type: "select", width: "half", choices: [
          { value: "action", text: () => t("Action (non-blocking)") }, { value: "filter", text: () => t("Filter (blocking)") }],
          hint: () => t("A filter runs before the write and can change or cancel it.") },
        { field: "return", name: () => t("Filter result"), type: "select", width: "half", choices: [
          { value: "", text: () => t("Keep the payload") }, { value: "$last", text: () => t("Replace the payload with the last result") }] },
        { field: "scope", name: () => t("Events"), type: "multi", choices: [
          { value: "items.create", text: () => t("Create") }, { value: "items.update", text: () => t("Update") }, { value: "items.delete", text: () => t("Delete") }] },
        { field: "collections", name: () => t("Collections"), type: "multi", choices: collectionChoices() },
      ];
    case "webhook":
      return [
        { field: "method", name: () => t("Method"), type: "select", width: "half", choices: [{ value: "GET", text: () => "GET" }, { value: "POST", text: () => "POST" }] },
        { field: "return", name: () => t("Response body"), type: "string", width: "half", hint: () => t("$last (default), $all, or an operation key.") },
        { field: "async", name: () => t("Answer right away and run in the background"), type: "boolean" },
      ];
    case "schedule":
      return [{ field: "cron", name: () => t("Interval (cron)"), type: "string", hint: () => t("For example */15 * * * * for every 15 minutes. Six fields start with seconds.") }];
    case "operation":
      return [{ field: "return", name: () => t("Response body"), type: "string", hint: () => t("$last (default), $all, or an operation key.") }];
    case "manual":
      return [
        { field: "collections", name: () => t("Collections"), type: "multi", choices: collectionChoices() },
        { field: "requireConfirmation", name: () => t("Ask for confirmation"), type: "boolean" },
        { field: "async", name: () => t("Run in the background"), type: "boolean" },
      ];
  }
  return [];
}

const permissionDef = (): OptionDef => ({ field: "permissions", name: () => t("Permissions"), type: "select", width: "half", choices: [
  { value: "$trigger", text: () => t("From the trigger") }, { value: "$full", text: () => t("Full access") }, { value: "$public", text: () => t("Public") }],
  hint: () => t("Whose permissions the operation uses.") });
const emitDef = (): OptionDef => ({ field: "emitEvents", name: () => t("Start other automations' event hooks"), type: "boolean" });
const collectionDef = (): OptionDef => ({ field: "collection", name: () => t("Collection"), type: "select", width: "half",
  choices: [{ value: "", text: () => "—" }, ...collectionChoices()] });

function opDefs(type: OpType): OptionDef[] {
  switch (type) {
    case "condition":
      return [{ field: "filter", name: () => t("Rule"), type: "json", hint: () => t('A filter on the data, for example {"$trigger": {"payload": {"status": {"_eq": "published"}}}}.') }];
    case "exec":
      return [{ field: "code", name: () => t("Code"), type: "code", hint: () => t("module.exports = async function (data) { return {} }. No network or files; time and memory are limited.") }];
    case "item-create":
      return [collectionDef(), permissionDef(), emitDef(), { field: "payload", name: () => t("Payload"), type: "json", hint: templateHint }];
    case "item-read":
      return [collectionDef(), permissionDef(), { field: "key", name: () => t("Keys"), type: "string", width: "half" },
        { field: "query", name: () => t("Query"), type: "json", hint: () => t('For example {"filter": {"status": {"_eq": "draft"}}, "limit": 10}.') }];
    case "item-update":
      return [collectionDef(), permissionDef(), emitDef(), { field: "key", name: () => t("Keys"), type: "string", width: "half" },
        { field: "payload", name: () => t("Payload"), type: "json", hint: templateHint }, { field: "query", name: () => t("Query"), type: "json" }];
    case "item-delete":
      return [collectionDef(), permissionDef(), emitDef(), { field: "key", name: () => t("Keys"), type: "string", width: "half" },
        { field: "query", name: () => t("Query"), type: "json" }];
    case "mail":
      return [{ field: "to", name: () => t("To"), type: "string", width: "half", hint: () => t("Addresses separated by commas.") },
        { field: "subject", name: () => t("Subject"), type: "string", width: "half" },
        { field: "type", name: () => t("Format"), type: "select", width: "half", choices: [{ value: "markdown", text: () => "Markdown" }, { value: "wysiwyg", text: () => "HTML" }] },
        { field: "body", name: () => t("Body"), type: "text", hint: templateHint }];
    case "notification":
      return [{ field: "recipient", name: () => t("Recipients"), type: "string", hint: () => t("User IDs separated by commas.") },
        { field: "subject", name: () => t("Subject"), type: "string", width: "half" }, { field: "message", name: () => t("Message"), type: "text" },
        { field: "collection", name: () => t("Collection"), type: "string", width: "half" }, { field: "item", name: () => t("Item"), type: "string", width: "half" }];
    case "request":
      return [{ field: "method", name: () => t("Method"), type: "select", width: "half", choices: ["GET", "POST", "PATCH", "PUT", "DELETE"].map(m => ({ value: m, text: () => m })) },
        { field: "url", name: () => t("URL"), type: "string", width: "half" },
        { field: "headers", name: () => t("Headers"), type: "json", hint: () => t('A list such as [{"header": "Authorization", "value": "Bearer …"}]. Values are hidden in run logs.') },
        { field: "body", name: () => t("Body"), type: "code" }];
    case "transform":
      return [{ field: "json", name: () => t("JSON"), type: "json", hint: templateHint }];
    case "trigger":
      return [{ field: "flow", name: () => t("Automation ID"), type: "string", width: "half" },
        { field: "iterationMode", name: () => t("For a list payload"), type: "select", width: "half", choices: [
          { value: "serial", text: () => t("One at a time") }, { value: "batch", text: () => t("In batches") }, { value: "parallel", text: () => t("All at once") }] },
        { field: "batchSize", name: () => t("Batch size"), type: "number", width: "half" },
        { field: "payload", name: () => t("Payload"), type: "json", hint: templateHint }];
    case "sleep":
      return [{ field: "milliseconds", name: () => t("Milliseconds"), type: "number", width: "half" }];
    case "log":
      return [{ field: "message", name: () => t("Message"), type: "text" }];
    case "json-web-token":
      return [{ field: "operation", name: () => t("Operation"), type: "select", width: "half", choices: [
        { value: "sign", text: () => t("Sign") }, { value: "verify", text: () => t("Verify") }, { value: "decode", text: () => t("Decode") }] },
        { field: "secret", name: () => t("Secret"), type: "string", width: "half" }, { field: "token", name: () => t("Token"), type: "string" },
        { field: "payload", name: () => t("Payload"), type: "json" },
        { field: "options", name: () => t("Options"), type: "json", hint: () => t('For example {"expiresIn": "1h", "algorithm": "HS256"}.') }];
    case "throw-error":
      return [{ field: "status", name: () => t("Status"), type: "number", width: "half" }, { field: "code", name: () => t("Code"), type: "string", width: "half" },
        { field: "message", name: () => t("Message"), type: "string" }];
  }
}

const triggerText = (tr: Trigger | null) => triggers().find(x => x.value === tr)?.text ?? t("No trigger");
const opText = (ty: OpType) => opTypes().find(x => x.value === ty)?.text ?? ty;
const opIcon = (ty: OpType) => opTypes().find(x => x.value === ty)?.icon ?? "extension";
const when = (s: string) => new Date(s).toLocaleString(lang());

// ---------------------------------------------------------------- list

export function FlowsList() {
  const [list, setList] = createSignal<Flow[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [creating, setCreating] = createSignal(false);
  async function load() {
    try { setList(await get<Flow[]>("/flows", { fields: "id,name,icon,color,status,trigger,description", sort: "name", limit: -1 })); }
    catch (e) { setError(errorText(e)); }
  }
  onSettled(() => { void load(); });
  return (
    <div class="settings wide">
      <HeaderActions>
        <button type="button" class="btn btn-primary btn-round btn-labelled" aria-label={t("Create automation")} onClick={() => setCreating(true)}><Icon name="add" /><span class="btn-label">{t("Create automation")}</span></button>
      </HeaderActions>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={list()} fallback={<Show when={!error()}><Loading /></Show>}>
        <Show when={list()!.length} fallback={<EmptyState icon="bolt" title={t("No automations yet")}>{t("Automations run operations when something happens: an item changes, a URL is called, a schedule fires or someone presses a button.")}</EmptyState>}>
          <div class="overflow-x-auto card">
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Automations")}</caption>
              <thead><tr class="border-b border-line">
                <For each={[t("Name"), t("Trigger"), t("Status")]}>{h => <th scope="col" class="text-start p-3 text-fg-accent">{h}</th>}</For>
              </tr></thead>
              <tbody>
                <For each={list()}>{f => (
                  <tr class="border-b border-line-subdued">
                    <td class="p-3"><a class="font-semibold flex items-center gap-2" href={`${BASE}/settings/flows/${f.id}`}>
                      <Icon name={f.icon || "bolt"} />{f.name}</a>
                      <Show when={f.description}><span class="block text-fg-subdued text-sm">{f.description}</span></Show></td>
                    <td class="p-3">{triggerText(f.trigger)}</td>
                    <td class="p-3">{f.status === "active" ? t("Active") : t("Inactive")}</td>
                  </tr>
                )}</For>
              </tbody>
            </table>
          </div>
        </Show>
      </Show>
      <Show when={creating()}>
        <FlowDrawer onClose={() => setCreating(false)} onSaved={f => { setCreating(false); navigate(`${BASE}/settings/flows/${f.id}`); }} />
      </Show>
    </div>
  );
}

/** Flow settings and trigger. */
function FlowDrawer(props: { flow?: Flow; onClose: () => void; onSaved: (f: Flow) => void }) {
  const f = props.flow;
  const [name, setName] = createSignal(f?.name ?? "");
  const [icon, setIcon] = createSignal(f?.icon ?? "bolt");
  const [description, setDescription] = createSignal(f?.description ?? "");
  const [status, setStatus] = createSignal<string>(f?.status ?? "active");
  const [accountability, setAccountability] = createSignal<string>(f ? (f.accountability ?? "") : "all");
  const [trigger, setTrigger] = createSignal<Trigger | null>(f?.trigger ?? "event");
  const [options, setOptions] = createSignal<Record<string, unknown>>(f?.options ?? { type: "action", scope: ["items.create"] });
  const [error, setError] = createSignal<string | undefined>();
  async function save() {
    const body = { name: name(), icon: icon() || null, description: description() || null, status: status(), accountability: accountability() || null,
      trigger: trigger(), options: options() };
    try {
      const res = f ? await request<Flow>(`/flows/${f.id}`, { method: "PATCH", body }) : await request<Flow>("/flows", { method: "POST", body });
      props.onSaved(res.data);
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={f ? t("Automation settings") : t("Create automation")} crumb={t("Automations")} onConfirm={() => void save()}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Name")} required value={name()} onInput={setName} autofocus />
          <TextField label={t("Icon")} mono value={icon()} onInput={setIcon} hint={t("A Material Symbols name, for example storefront.")} />
          <TextField class="md:col-span-2" label={t("Description")} value={description()} onInput={setDescription} />
          <SelectField label={t("Status")} value={status()} onChange={setStatus} options={[{ value: "active", text: t("Active") }, { value: "inactive", text: t("Inactive") }]} />
          <SelectField label={t("Run logs")} value={accountability()} onChange={setAccountability} hint={t("Logs hide passwords, tokens and keys.")}
            options={[{ value: "all", text: t("Log runs with their data") }, { value: "activity", text: t("Log runs without data") }, { value: "", text: t("Don't log runs") }]} />
        </div>
        <fieldset class="border-0 p-0 m-0 grid gap-3">
          <legend class="field-label mb-2">{t("Trigger")}</legend>
          <div class="grid gap-3 md:grid-cols-2">
            <For each={triggers()}>{tr => (
              <label class={"card p-4 flex gap-3 items-start cursor-pointer" + (trigger() === tr.value ? " outline outline-2 outline-[var(--theme--primary-fill)]" : "")}>
                <input type="radio" name="flow-trigger" class="size-5 mt-0.5" checked={trigger() === tr.value}
                  onChange={() => { setTrigger(tr.value); setOptions(tr.value === "event" ? { type: "action", scope: ["items.create"] } : tr.value === "webhook" ? { method: "POST" } : {}); }} />
                <span><span class="flex items-center gap-2 font-semibold text-fg-accent"><Icon name={tr.icon} />{tr.text}</span>
                  <span class="block text-fg-subdued text-sm">{tr.hint}</span></span>
              </label>
            )}</For>
          </div>
        </fieldset>
        <Show when={trigger()} keyed>{tr => <OptionsForm defs={triggerDefs(tr)} values={options()} onChange={setOptions} />}</Show>
      </div>
    </Drawer>
  );
}

// ---------------------------------------------------------------- canvas

const GRID = 14;
const CARD_W = 16 * GRID, CARD_H = 9 * GRID;

export function FlowPage(props: { id: string }) {
  const [flow, setFlow] = createSignal<Flow | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [editing, setEditing] = createSignal<{ op?: Op; parent?: { id: string | "trigger"; path: "resolve" | "reject" } } | undefined>();
  const [settings, setSettings] = createSignal(false);
  const [confirmDelete, setConfirmDelete] = createSignal(false);
  const [runs, setRuns] = createSignal<Run[]>([]);
  const [run, setRun] = createSignal<Run | undefined>();

  async function load() {
    try {
      setFlow(await get<Flow>(`/flows/${props.id}`, { fields: "*,operations.*" }));
      setRuns(await get<Run[]>("/flows/runs", { fields: "id,status,started_at,finished_at,error", sort: "-id", limit: 20,
        filter: JSON.stringify({ flow: { _eq: props.id } }) }));
    } catch (e) { setError(errorText(e)); }
  }
  onSettled(() => { void load(); });

  const ops = createMemo(() => flow()?.operations ?? []);
  const byId = (id: string | null) => ops().find(o => o.id === id);
  const trigger = () => triggers().find(x => x.value === flow()?.trigger);
  const size = createMemo(() => ({
    w: Math.max(900, ...ops().map(o => o.position_x * GRID + CARD_W + 80)),
    h: Math.max(320, ...ops().map(o => o.position_y * GRID + CARD_H + 80)),
  }));
  // Edges: trigger → first operation, then each resolve and reject.
  const edges = createMemo(() => {
    const out: Array<{ from: { x: number; y: number }; to: Op; kind: "resolve" | "reject" }> = [];
    const first = byId(flow()?.operation ?? null);
    if (first) out.push({ from: { x: GRID + CARD_W, y: GRID + CARD_H / 2 }, to: first, kind: "resolve" });
    for (const o of ops()) {
      const r = byId(o.resolve), j = byId(o.reject);
      if (r) out.push({ from: { x: o.position_x * GRID + CARD_W, y: o.position_y * GRID + CARD_H * 0.35 }, to: r, kind: "resolve" });
      if (j) out.push({ from: { x: o.position_x * GRID + CARD_W, y: o.position_y * GRID + CARD_H * 0.75 }, to: j, kind: "reject" });
    }
    return out;
  });
  const path = (e: { from: { x: number; y: number }; to: Op }) => {
    const tx = e.to.position_x * GRID, ty = e.to.position_y * GRID + CARD_H / 2;
    const dx = Math.max(40, (tx - e.from.x) / 2);
    return `M ${e.from.x} ${e.from.y} C ${e.from.x + dx} ${e.from.y}, ${tx - dx} ${ty}, ${tx} ${ty}`;
  };

  async function toggle() {
    const f = flow()!;
    await request(`/flows/${f.id}`, { method: "PATCH", body: { status: f.status === "active" ? "inactive" : "active" } });
    void load();
  }

  // Drag to move (pointer); the operation drawer has position fields for keyboards.
  let drag: { op: Op; sx: number; sy: number; ox: number; oy: number } | undefined;
  function onPointerDown(e: PointerEvent, op: Op) {
    drag = { op, sx: e.clientX, sy: e.clientY, ox: op.position_x, oy: op.position_y };
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
  }
  function onPointerMove(e: PointerEvent) {
    if (!drag) return;
    const x = Math.max(0, Math.round(drag.ox + (e.clientX - drag.sx) / GRID)), y = Math.max(0, Math.round(drag.oy + (e.clientY - drag.sy) / GRID));
    setFlow(f => f && { ...f, operations: f.operations!.map(o => (o.id === drag!.op.id ? { ...o, position_x: x, position_y: y } : o)) });
  }
  async function onPointerUp() {
    if (!drag) return;
    const moved = byId(drag.op.id);
    const d = drag;
    drag = undefined;
    if (moved && (moved.position_x !== d.ox || moved.position_y !== d.oy)) {
      await request(`/operations/${moved.id}`, { method: "PATCH", body: { position_x: moved.position_x, position_y: moved.position_y } }).catch(e => setError(errorText(e)));
    }
  }

  return (
    <Show when={flow()} fallback={<Show when={error()} fallback={<Loading />}>
      {m => <Notice kind="danger" live>{m()}</Notice>}</Show>}>
      {f => (
        <div class="grid gap-6">
          <div class="flex flex-wrap items-center gap-3">
            <h2 class="m-0 text-lg flex items-center gap-2"><Icon name={f().icon || "bolt"} />{f().name}</h2>
            <span class="flex-1" />
            <label class="flex items-center gap-2">
              <input type="checkbox" role="switch" class="size-5" checked={f().status === "active"} onChange={() => void toggle()} />{t("Active")}
            </label>
            <button type="button" class="btn btn-secondary" onClick={() => setSettings(true)}><Icon name="tune" />{t("Automation settings")}</button>
            <button type="button" class="btn-icon" aria-label={t("Delete automation")} onClick={() => setConfirmDelete(true)}><Icon name="delete" /></button>
          </div>
          <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <Show when={f().trigger === "webhook" || f().trigger === "manual"}>
            <p class="m-0 text-fg-subdued">{f().trigger === "webhook" ? t("Call this URL to run the automation:") : t("The studio runs this automation from item pages. Its URL:")}{" "}
              <code>{`${location.origin}${API}/flows/trigger/${f().id}`}</code></p>
          </Show>
          <div class="card overflow-auto" role="region" aria-label={t("Automation canvas")} tabindex="0">
            <div class="relative" style={{ width: `${size().w}px`, height: `${size().h}px`, "background-image": "radial-gradient(var(--theme--border-color-subdued) 1px, transparent 1px)",
              "background-size": `${GRID}px ${GRID}px` }} onPointerMove={onPointerMove} onPointerUp={() => void onPointerUp()}>
              <svg class="absolute inset-0 pointer-events-none" width={size().w} height={size().h} aria-hidden="true">
                <For each={edges()}>{e => (
                  <path d={path(e)} fill="none" stroke-width="2"
                    stroke={e.kind === "resolve" ? "var(--theme--primary-fill)" : "var(--theme--danger)"} stroke-dasharray={e.kind === "reject" ? "6 4" : undefined} />
                )}</For>
              </svg>
              {/* Trigger */}
              <div class="absolute card p-3 grid gap-2 content-start" style={{ left: `${GRID}px`, top: `${GRID}px`, width: `${CARD_W}px`, height: `${CARD_H}px` }}>
                <div class="text-xs uppercase text-fg-subdued">{t("Trigger")}</div>
                <button type="button" class="text-start bg-transparent border-0 p-0 font-semibold text-fg-accent flex items-center gap-2 cursor-pointer min-h-6"
                  onClick={() => setSettings(true)}><Icon name={trigger()?.icon ?? "bolt"} />{triggerText(f().trigger)}</button>
                <Show when={!f().operation}>
                  <button type="button" class="btn btn-outline" onClick={() => setEditing({ parent: { id: "trigger", path: "resolve" } })}>
                    <Icon name="add" />{t("Add operation")}</button>
                </Show>
              </div>
              <For each={ops()}>{o => (
                <div class="absolute card p-3 grid gap-1 content-start" style={{ left: `${o.position_x * GRID}px`, top: `${o.position_y * GRID}px`, width: `${CARD_W}px`, height: `${CARD_H}px` }}>
                  <div class="flex items-center gap-1">
                    <span class="cursor-grab touch-none text-fg-subdued" title={t("Drag to move")} aria-hidden="true" onPointerDown={e => onPointerDown(e, o)}>
                      <Icon name="drag_indicator" /></span>
                    <button type="button" class="flex-1 text-start bg-transparent border-0 p-0 font-semibold text-fg-accent flex items-center gap-2 cursor-pointer min-h-6 truncate"
                      aria-label={t("Edit operation {name}", { name: o.name || o.key })} onClick={() => setEditing({ op: o })}>
                      <Icon name={opIcon(o.type)} />{o.name || o.key}</button>
                  </div>
                  <div class="text-sm text-fg-subdued"><code>{o.key}</code> · {opText(o.type)}</div>
                  <div class="flex gap-2 mt-auto">
                    <Show when={!o.resolve}>
                      <button type="button" class="btn-icon" aria-label={t("Add an operation after {name} when it succeeds", { name: o.name || o.key })}
                        onClick={() => setEditing({ parent: { id: o.id, path: "resolve" } })}><Icon name="add_circle" /></button>
                    </Show>
                    <Show when={!o.reject}>
                      <button type="button" class="btn-icon text-danger" aria-label={t("Add an operation after {name} when it fails", { name: o.name || o.key })}
                        onClick={() => setEditing({ parent: { id: o.id, path: "reject" } })}><Icon name="remove_circle" /></button>
                    </Show>
                  </div>
                </div>
              )}</For>
            </div>
          </div>
          <p class="m-0 text-fg-subdued text-sm flex flex-wrap gap-4">
            <span class="flex items-center gap-1"><span class="inline-block w-6 border-t-2 border-[var(--theme--primary-fill)]" />{t("On success")}</span>
            <span class="flex items-center gap-1"><span class="inline-block w-6 border-t-2 border-dashed border-[var(--theme--danger)]" />{t("On failure")}</span>
          </p>

          <section class="grid gap-3" aria-labelledby="flow-runs">
            <div class="flex items-center gap-3"><h2 id="flow-runs" class="m-0 text-lg">{t("Run logs")}</h2><span class="flex-1" />
              <button type="button" class="btn btn-outline" onClick={() => void load()}><Icon name="refresh" />{t("Refresh")}</button></div>
            <Show when={runs().length} fallback={<p class="m-0 text-fg-subdued">{t("No runs yet.")}</p>}>
              <ul class="m-0 p-0 list-none grid gap-1" aria-label={t("Runs")}>
                <For each={runs()}>{r => (
                  <li><button type="button" class="w-full text-start card p-3 flex items-center gap-3 cursor-pointer" onClick={() => void openRun(r.id)}>
                    <Icon name={r.status === "success" ? "check_circle" : r.status === "failed" ? "error" : "pending"} class={r.status === "failed" ? "text-danger" : r.status === "success" ? "text-success" : ""} />
                    <span class="font-semibold">{r.status === "success" ? t("Succeeded") : r.status === "failed" ? t("Failed") : t("Running")}</span>
                    <span class="text-fg-subdued">{when(r.started_at)}</span>
                    <Show when={r.error}><span class="text-danger truncate">{r.error}</span></Show>
                  </button></li>
                )}</For>
              </ul>
            </Show>
          </section>

          <Show when={settings()}>
            <FlowDrawer flow={f()} onClose={() => setSettings(false)} onSaved={() => { setSettings(false); void load(); }} />
          </Show>
          <Show when={editing()} keyed>{ed => (
            <OpDrawer flow={f()} op={ed.op} parent={ed.parent} parentOp={ed.parent && ed.parent.id !== "trigger" ? byId(ed.parent.id) : undefined}
              onClose={() => setEditing(undefined)} onSaved={() => { setEditing(undefined); void load(); }} />
          )}</Show>
          <Show when={run()} keyed>{r => <RunDrawer run={r} onClose={() => setRun(undefined)} />}</Show>
          <Confirm open={confirmDelete()} onOpenChange={setConfirmDelete} title={t("Delete {name}?", { name: f().name })}
            body={t("The automation, its operations and its run logs are deleted. This can't be undone.")} action={t("Delete automation")}
            onConfirm={() => { setConfirmDelete(false); void request(`/flows/${f().id}`, { method: "DELETE" }).then(() => navigate(`${BASE}/settings/flows`), e => setError(errorText(e))); }} />
        </div>
      )}
    </Show>
  );

  async function openRun(id: number) {
    try { setRun(await get<Run>(`/flows/runs/${id}`)); } catch (e) { setError(errorText(e)); }
  }
}

function OpDrawer(props: { flow: Flow; op?: Op; parent?: { id: string | "trigger"; path: "resolve" | "reject" }; parentOp?: Op;
  onClose: () => void; onSaved: () => void }) {
  const o = props.op;
  const startX = () => (props.parentOp ? props.parentOp.position_x + 20 : 20);
  const startY = () => (props.parentOp ? props.parentOp.position_y + (props.parent?.path === "reject" ? 12 : 0) : 1);
  const [name, setName] = createSignal(o?.name ?? "");
  const [key, setKey] = createSignal(o?.key ?? "");
  const [type, setType] = createSignal<OpType>(o?.type ?? "log");
  const [options, setOptions] = createSignal<Record<string, unknown>>(o?.options ?? {});
  const [x, setX] = createSignal(String(o?.position_x ?? startX()));
  const [y, setY] = createSignal(String(o?.position_y ?? startY()));
  const [error, setError] = createSignal<string | undefined>();
  const [confirm, setConfirm] = createSignal(false);
  const autoKey = () => key() || (name() || type()).toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_|_$/g, "").slice(0, 64) || "op";

  async function save() {
    const body = { name: name() || null, key: autoKey(), type: type(), options: options(), position_x: Number(x()) || 0, position_y: Number(y()) || 0 };
    try {
      if (o) {
        await request(`/operations/${o.id}`, { method: "PATCH", body });
      } else {
        const res = await request<Op>("/operations", { method: "POST", body: { ...body, flow: props.flow.id } });
        if (props.parent?.id === "trigger") await request(`/flows/${props.flow.id}`, { method: "PATCH", body: { operation: res.data.id } });
        else if (props.parent) await request(`/operations/${props.parent.id}`, { method: "PATCH", body: { [props.parent.path]: res.data.id } });
      }
      props.onSaved();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Drawer open onOpenChange={v => { if (!v) props.onClose(); }} title={o ? (o.name || o.key) : t("Add operation")} crumb={props.flow.name} onConfirm={() => void save()}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <Show when={props.parent && props.parentOp}>
          <p class="m-0 text-fg-subdued">{props.parent!.path === "resolve" ? t("Runs after {name} succeeds.", { name: props.parentOp!.name || props.parentOp!.key })
            : t("Runs after {name} fails.", { name: props.parentOp!.name || props.parentOp!.key })}</p>
        </Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Name")} value={name()} onInput={setName} autofocus />
          <TextField label={t("Key")} mono value={key()} placeholder={autoKey()} onInput={v => setKey(v)}
            hint={t("Later operations read this one's result as {{ key }}. Lowercase letters, digits and underscores.")} />
          <SelectField class="md:col-span-2" label={t("Type")} value={type()} onChange={v => { setType(v as OpType); setOptions({}); }}
            options={opTypes().map(x => ({ value: x.value, text: x.text }))} />
        </div>
        <Show when={type()} keyed>{ty => <OptionsForm defs={opDefs(ty)} values={options()} onChange={setOptions} />}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Position across")} type="number" value={x()} onInput={setX} />
          <TextField label={t("Position down")} type="number" value={y()} onInput={setY} />
        </div>
        <Show when={o}>
          <div><button type="button" class="btn btn-danger" onClick={() => setConfirm(true)}><Icon name="delete" />{t("Delete operation")}</button></div>
          <Confirm open={confirm()} onOpenChange={setConfirm} title={t("Delete {name}?", { name: o!.name || o!.key })}
            body={t("Operations after it stay but are no longer connected.")} action={t("Delete operation")}
            onConfirm={() => { setConfirm(false); void request(`/operations/${o!.id}`, { method: "DELETE" }).then(props.onSaved, e => setError(errorText(e))); }} />
        </Show>
      </div>
    </Drawer>
  );
}

function RunDrawer(props: { run: Run; onClose: () => void }) {
  const r = props.run;
  const json = (v: unknown) => JSON.stringify(v, null, 2);
  return (
    <Drawer open onOpenChange={v => { if (!v) props.onClose(); }} title={t("Run {id}", { id: r.id })} crumb={t("Run logs")}>
      <div class="grid gap-6 max-w-[792px]">
        <dl class="m-0 grid grid-cols-[auto_1fr] gap-x-6 gap-y-2">
          <dt class="font-semibold">{t("Status")}</dt><dd class="m-0">{r.status === "success" ? t("Succeeded") : r.status === "failed" ? t("Failed") : t("Running")}</dd>
          <dt class="font-semibold">{t("Started")}</dt><dd class="m-0">{when(r.started_at)}</dd>
          <Show when={r.finished_at}><dt class="font-semibold">{t("Finished")}</dt><dd class="m-0">{when(r.finished_at!)}</dd></Show>
          <Show when={r.error}><dt class="font-semibold">{t("Error")}</dt><dd class="m-0 text-danger">{r.error}</dd></Show>
        </dl>
        <Show when={r.trigger !== null && r.trigger !== undefined} fallback={<p class="m-0 text-fg-subdued">{t("This automation logs runs without their data.")}</p>}>
          <section><h3 class="mt-0">{t("Trigger")}</h3><pre class="card p-3 overflow-auto text-xs m-0">{json(r.trigger)}</pre></section>
          <ol class="m-0 p-0 list-none grid gap-3" aria-label={t("Steps")}>
            <For each={r.steps ?? []}>{s => (
              <li class="card p-3 grid gap-2">
                <div class="flex items-center gap-2 font-semibold">
                  <Icon name={s.status === "resolve" ? "check_circle" : "error"} class={s.status === "resolve" ? "text-success" : "text-danger"} />
                  <code>{s.key}</code><span class="text-fg-subdued">{opText(s.type as OpType)} · {s.duration_ms} ms</span></div>
                <Show when={s.error}><p class="m-0 text-danger">{s.error}</p></Show>
                <details><summary class="cursor-pointer">{t("Options and result")}</summary>
                  <pre class="overflow-auto text-xs m-0 mt-2">{json({ options: s.options, result: s.result })}</pre></details>
              </li>
            )}</For>
          </ol>
        </Show>
      </div>
    </Drawer>
  );
}

// ---------------------------------------------------------------- manual

/** Buttons for active manual flows on a collection (FLW-2), for the item
 *  sidebar (the open item) and the browse sidebar (the selected items). */
export function ManualFlows(props: { collection: string; keys: () => string[]; onDone?: () => void }) {
  const [list, setList] = createSignal<Flow[]>([]);
  const [confirming, setConfirming] = createSignal<Flow | undefined>();
  const [status, setStatus] = createSignal<{ kind: "ok" | "error"; text: string } | undefined>();
  const [busy, setBusy] = createSignal<string | undefined>();
  onSettled(() => {
    get<Flow[]>("/flows", { fields: "id,name,icon,options,trigger,status", filter: JSON.stringify({ _and: [{ trigger: { _eq: "manual" } }, { status: { _eq: "active" } }] }), limit: -1 })
      .then(all => setList(all.filter(f => Array.isArray(f.options?.collections) && (f.options.collections as string[]).includes(props.collection))), () => setList([]));
  });
  async function run(f: Flow) {
    setConfirming(undefined);
    setBusy(f.id);
    setStatus(undefined);
    try {
      await request(`/flows/trigger/${f.id}`, { method: "POST", body: { collection: props.collection, keys: props.keys() } });
      setStatus({ kind: "ok", text: f.options?.async ? t("{name} started.", { name: f.name }) : t("{name} finished.", { name: f.name }) });
      props.onDone?.();
    } catch (e) { setStatus({ kind: "error", text: errorText(e) }); }
    finally { setBusy(undefined); }
  }
  return (
    <div class="grid gap-3">
      <Show when={list().length} fallback={<p class="m-0 text-fg-subdued">{t("No automations run from here.")}</p>}>
        <For each={list()}>{f => (
          <button type="button" class="btn btn-secondary justify-start" aria-disabled={busy() || !props.keys().length ? "true" : undefined}
            onClick={() => { if (busy() || !props.keys().length) return; if (f.options?.requireConfirmation) setConfirming(f); else void run(f); }}>
            <Icon name={busy() === f.id ? "hourglass_empty" : f.icon || "bolt"} />{f.name}</button>
        )}</For>
        <Show when={!props.keys().length}><p class="m-0 text-fg-subdued text-sm">{t("Select items to run an automation on them.")}</p></Show>
      </Show>
      <div role="status" aria-live="polite">
        <Show when={status()}>{s => <span class={s().kind === "ok" ? "text-success" : "text-danger"}>{s().text}</span>}</Show>
      </div>
      <Confirm open={!!confirming()} onOpenChange={o => { if (!o) setConfirming(undefined); }} title={t("Run {name}?", { name: confirming()?.name ?? "" })}
        body={t("It runs on the selected items ({n}).", { n: props.keys().length })} action={t("Run automation")} onConfirm={() => void run(confirming()!)} />
    </div>
  );
}
