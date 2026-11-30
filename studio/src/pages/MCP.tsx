// Settings › MCP (PRD SET-7, MCP-1..5): the switch, what tools may do,
// prompts and the system prompt, how to connect, and recent tool calls.
import { createSignal, For, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Checkbox, SelectField, TextField } from "../components/Inputs.tsx";
import { Notice } from "../components/Notice.tsx";
import { API, ApiError, get, patch } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { collections } from "../lib/session.ts";

type Settings = { mcp_enabled: boolean; mcp_allow_deletes: boolean; mcp_allow_schema: boolean; mcp_prompts_collection: string | null; mcp_system_prompt: string | null };
type Call = { id: number; timestamp: string; tool: string; collection: string | null; item: string | null; status: string; error: string | null; user: { email: string | null } | null };

export function MCPSettings() {
  const [s, setS] = createSignal<Settings | undefined>();
  const [calls, setCalls] = createSignal<Call[]>([]);
  const [status, setStatus] = createSignal<string | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  async function load() {
    try {
      setS(await get<Settings>("/settings", { fields: "mcp_enabled,mcp_allow_deletes,mcp_allow_schema,mcp_prompts_collection,mcp_system_prompt" }));
      setCalls(await get<Call[]>("/mcp/log", { fields: "id,timestamp,tool,collection,item,status,error,user.email", sort: "-id", limit: 50 }));
    } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); }
  }
  onSettled(() => { void load(); });
  const set = (patchValue: Partial<Settings>) => setS(v => v && { ...v, ...patchValue });
  async function save() {
    setStatus(undefined);
    const v = s()!;
    const body = { mcp_enabled: v.mcp_enabled, mcp_allow_deletes: v.mcp_allow_deletes, mcp_allow_schema: v.mcp_allow_schema,
      mcp_prompts_collection: v.mcp_prompts_collection, mcp_system_prompt: v.mcp_system_prompt };
    try { setS(await patch<Settings>("/settings", body)); setStatus(t("Saved.")); } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); }
  }
  const endpoint = `${location.origin}${API}/mcp`;
  return (
    <div class="grid gap-10 max-w-[1000px]">
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={s()}>{v => (
        <form class="grid gap-6 max-w-[792px]" onSubmit={e => { e.preventDefault(); void save(); }}>
          <p class="m-0 text-fg-subdued">{t("MCP lets AI assistants such as Claude, ChatGPT and IDE agents work in this workspace as the user who connects them, with exactly that user's permissions. Every call is logged.")}</p>
          <Checkbox label={t("Enable the MCP server")} checked={v().mcp_enabled} onChange={x => set({ mcp_enabled: x })} />
          <Checkbox label={t("Allow deletes")} checked={v().mcp_allow_deletes} onChange={x => set({ mcp_allow_deletes: x })}
            hint={t("Adds a delete tool for tokens that can write. Off by default.")} />
          <Checkbox label={t("Allow schema and access changes")} checked={v().mcp_allow_schema} onChange={x => set({ mcp_allow_schema: x })}
            hint={t("Adds a tool for collections, fields, relations, policies and permissions. It still needs the user's own rights to change them.")} />
          <SelectField label={t("Prompts collection")} value={v().mcp_prompts_collection ?? ""} onChange={x => set({ mcp_prompts_collection: x || null })}
            hint={t("Each row with name, description, system_prompt and messages becomes a prompt. {{ name }} placeholders become arguments.")}
            options={[{ value: "", text: t("None") }, ...collections().filter(c => !c.collection.startsWith("tsuzuri_") && c.schema).map(c => ({ value: c.collection, text: c.collection }))]} />
          <TextField multiline label={t("System prompt")} value={v().mcp_system_prompt ?? ""} onInput={x => set({ mcp_system_prompt: x || null })}
            hint={t("Sent to clients as the server's instructions. Leave empty for the built-in guidance.")} />
          <div class="flex items-center gap-4">
            <button type="submit" class="btn btn-primary">{t("Save")}</button>
            <span role="status" class="text-success">{status()}</span>
          </div>
        </form>
      )}</Show>
      <section class="grid gap-3" aria-labelledby="mcp-connect">
        <h2 id="mcp-connect" class="m-0 text-lg">{t("Connect a client")}</h2>
        <div class="field max-w-[792px]">
          <label class="field-label" for="mcp-url">{t("Server URL")}</label>
          <input id="mcp-url" class="input mono" readonly value={endpoint} onFocus={e => e.currentTarget.select()} />
        </div>
        <p class="m-0 text-fg-subdued max-w-[792px]">{t("Add it as a remote MCP server. Clients that support OAuth open a sign-in page here; others take a personal access token that includes MCP, sent as a Bearer token.")}</p>
      </section>
      <section class="grid gap-3" aria-labelledby="mcp-calls">
        <div class="flex items-center gap-3"><h2 id="mcp-calls" class="m-0 text-lg">{t("Recent tool calls")}</h2><span class="flex-1" />
          <button type="button" class="btn btn-outline" onClick={() => void load()}><Icon name="refresh" />{t("Refresh")}</button></div>
        <Show when={calls().length} fallback={<p class="m-0 text-fg-subdued">{t("No calls yet.")}</p>}>
          <div class="overflow-x-auto card" tabindex="0" role="region" aria-label={t("Recent tool calls")}>
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Recent tool calls")}</caption>
              <thead><tr class="border-b border-line">
                <For each={[t("When"), t("Who"), t("Tool"), t("Target"), t("Result")]}>{h => <th scope="col" class="text-start p-2 text-fg-accent">{h}</th>}</For>
              </tr></thead>
              <tbody>
                <For each={calls()}>{c => (
                  <tr class="border-b border-line-subdued">
                    <td class="p-2 whitespace-nowrap">{new Date(c.timestamp).toLocaleString(lang())}</td>
                    <td class="p-2">{c.user?.email ?? "--"}</td>
                    <td class="p-2"><code>{c.tool}</code></td>
                    <td class="p-2"><code>{[c.collection, c.item].filter(Boolean).join(" / ")}</code></td>
                    <td class="p-2">{c.status === "ok" ? t("OK") : c.status === "limited" ? t("Rate limited") : c.status === "denied" ? t("Denied") : t("Error")}
                      <Show when={c.error}><span class="block text-sm text-fg-subdued">{c.error}</span></Show></td>
                  </tr>
                )}</For>
              </tbody>
            </table>
          </div>
        </Show>
      </section>
    </div>
  );
}
