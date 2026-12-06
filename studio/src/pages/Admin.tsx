// Settings › Activity and Settings › System logs (PRD SET-9, SET-11).
import { createSignal, For, onCleanup, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice, Loading } from "../components/Notice.tsx";
import { HeaderActions } from "../components/HeaderActions.tsx";
import { API, ApiError, get } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";

type Activity = { id: number; action: string; timestamp: string; collection: string; item: string; ip: string | null;
  user: { email: string | null; first_name: string | null; last_name: string | null } | null };

export function ActivityLog() {
  const [rows, setRows] = createSignal<Activity[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [action, setAction] = createSignal("");
  const [collection, setCollection] = createSignal("");
  async function load() {
    const filter: Record<string, unknown>[] = [];
    if (action()) filter.push({ action: { _eq: action() } });
    if (collection().trim()) filter.push({ collection: { _eq: collection().trim() } });
    try {
      setRows(await get<Activity[]>("/activity", { fields: "id,action,timestamp,collection,item,ip,user.email,user.first_name,user.last_name",
        sort: "-id", limit: 200, filter: filter.length ? JSON.stringify({ _and: filter }) : undefined }));
      setError(undefined);
    } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); }
  }
  onSettled(() => { void load(); });
  const who = (a: Activity) => (a.user ? [a.user.first_name, a.user.last_name].filter(Boolean).join(" ") || a.user.email : t("System"));
  return (
    <div class="settings wide">
      <form class="flex flex-wrap gap-3 items-end" onSubmit={e => { e.preventDefault(); void load(); }}>
        <SelectField label={t("Action")} value={action()} onChange={setAction} options={[{ value: "", text: t("Any action") },
          ...["create", "update", "delete", "comment", "login"].map(a => ({ value: a, text: a }))]} />
        <TextField label={t("Collection")} mono value={collection()} onInput={setCollection} />
        <button type="submit" class="btn btn-secondary"><Icon name="filter_list" />{t("Apply filters")}</button>
      </form>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={rows()} fallback={<Loading />}>
        <Show when={rows()!.length} fallback={<EmptyState icon="history" title={t("No activity")} />}>
          <div class="overflow-x-auto card" tabindex="0" role="region" aria-label={t("Activity")}>
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Activity")}</caption>
              <thead><tr class="border-b border-line">
                <For each={[t("When"), t("Who"), t("Action"), t("Collection"), t("Item")]}>{h => <th scope="col" class="text-start p-2 text-fg-accent">{h}</th>}</For>
              </tr></thead>
              <tbody>
                <For each={rows()}>{a => (
                  <tr class="border-b border-line-subdued">
                    <td class="p-2 whitespace-nowrap">{new Date(a.timestamp).toLocaleString(lang())}</td>
                    <td class="p-2">{who(a)}</td>
                    <td class="p-2">{a.action}</td>
                    <td class="p-2"><code>{a.collection}</code></td>
                    <td class="p-2"><code>{a.item}</code></td>
                  </tr>
                )}</For>
              </tbody>
            </table>
          </div>
        </Show>
      </Show>
    </div>
  );
}

type Line = { time: string; level: string; message: string; method?: string; route?: string; status?: number; duration?: number; request_id?: string };

/** Live server logs over server-sent events; request lines carry route templates only. */
export function SystemLogs() {
  const [lines, setLines] = createSignal<Line[]>([]);
  const [state, setState] = createSignal<"connecting" | "live" | "closed">("connecting");
  const [paused, setPaused] = createSignal(false);
  onSettled(() => {
    const es = new EventSource(`${API}/server/logs`, { withCredentials: true });
    es.onopen = () => setState("live");
    es.onerror = () => setState(es.readyState === EventSource.CLOSED ? "closed" : "connecting");
    es.onmessage = e => {
      if (paused()) return;
      try { setLines(l => [...l.slice(-499), JSON.parse(e.data) as Line]); } catch { /* skip */ }
    };
    onCleanup(() => es.close());
  });
  return (
    <div class="settings wide">
      <div class="flex items-center gap-3">
        <span role="status" class="flex items-center gap-2"><Icon name={state() === "live" ? "sensors" : "sensors_off"} />
          {state() === "live" ? t("Live") : state() === "connecting" ? t("Connecting…") : t("Disconnected")}</span>
        <HeaderActions>
          <button type="button" class="btn btn-secondary btn-round btn-labelled" aria-label={paused() ? t("Resume") : t("Pause")} aria-pressed={paused() ? "true" : "false"} onClick={() => setPaused(p => !p)}>
            <Icon name={paused() ? "play_arrow" : "pause"} /><span class="btn-label">{paused() ? t("Resume") : t("Pause")}</span></button>
          <button type="button" class="btn btn-secondary btn-round btn-labelled" aria-label={t("Clear")} onClick={() => setLines([])}><Icon name="delete_sweep" /><span class="btn-label">{t("Clear")}</span></button>
        </HeaderActions>
      </div>
      <div class="card overflow-auto max-h-[60vh]" role="log" aria-live="off" aria-label={t("Server logs")} tabindex="0">
        <table class="w-full border-collapse mono text-xs">
          <tbody>
            <For each={lines()}>{l => (
              <tr class="border-b border-line-subdued">
                <td class="p-1 whitespace-nowrap">{new Date(l.time).toLocaleTimeString(lang())}</td>
                <td class="p-1">{l.level}</td>
                <td class="p-1">{l.method ?? ""} {l.route ?? l.message}</td>
                <td class="p-1">{l.status ?? ""}</td>
                <td class="p-1 text-end">{l.duration !== undefined ? `${Math.round(l.duration * 1000)} ms` : ""}</td>
              </tr>
            )}</For>
          </tbody>
        </table>
      </div>
    </div>
  );
}
