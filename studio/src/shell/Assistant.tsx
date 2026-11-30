// The in-app assistant (PRD AI-2): a chat that acts through the MCP tools
// as the signed-in user. Every change it wants to make is shown here with
// its before and after values, and runs only if the user approves it.
import { Dialog } from "@kobalte/core/dialog";
import { createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Notice } from "../components/Notice.tsx";
import { ApiError, request } from "../lib/api.ts";
import { aiStatus } from "../lib/ai.ts";
import { t } from "../lib/i18n.ts";
import { location } from "../lib/router.ts";

type Turn = { role: "user" | "assistant"; text?: string; tools?: Array<{ id: string; name: string; input: Record<string, unknown> }>;
  results?: Array<{ id: string; is_error: boolean; content: string }> };
type Change = { item: string; field: string; before: unknown; after: unknown };
type View = { id: string; turns: Turn[]; pending: { call_id: string; preview: { tool: string; input: Record<string, unknown>; changes?: Change[] } } | null;
  error?: { code: string; message: string } };

const toolLabel = (name: string): string => ({
  describe_schema: t("Looked at the data model"), read_items: t("Read items"), read_revisions: t("Read revisions"), read_file: t("Read a file"),
  list_flows: t("Listed flows"), create_items: t("Create items"), update_items: t("Update items"), delete_items: t("Delete items"),
  upload_file: t("Upload a file"), trigger_flow: t("Run a flow"), manage_schema: t("Change the data model"),
} as Record<string, string>)[name] ?? name;

const show = (v: unknown) => (v === null || v === undefined || v === "" ? "--" : typeof v === "string" ? v : JSON.stringify(v));

export function AssistantDrawer(props: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const [view, setView] = createSignal<View | undefined>();
  const [text, setText] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string | undefined>();
  async function send(body: Record<string, unknown>) {
    setBusy(true);
    setError(undefined);
    try {
      const r = await request<View>("/ai/assistant", { method: "POST", body: { conversation: view()?.id, context: location(), ...body } });
      setView(r.data);
      if (r.data.error) setError(r.data.error.message);
    } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); }
    finally { setBusy(false); }
  }
  function submit(e: Event) {
    e.preventDefault();
    const m = text().trim();
    if (!m || busy()) return;
    setText("");
    void send({ message: m });
  }
  const feature = () => aiStatus()?.assistant;
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="drawer" style={{ width: "min(560px, 100vw)" }}>
          <div class="flex flex-col h-full">
            <div class="header">
              <Dialog.CloseButton class="btn-icon" aria-label={t("Close")}><Icon name="close" /></Dialog.CloseButton>
              <div class="header-titles"><Dialog.Title class="header-title">{t("Assistant")}</Dialog.Title></div>
              <button type="button" class="btn btn-outline" onClick={() => { setView(undefined); setError(undefined); }}><Icon name="add" />{t("New chat")}</button>
            </div>
            <p class="m-0 px-4 pt-3 text-sm text-fg-subdued">
              {t("Your messages and the data the assistant reads go to {provider} ({model}). It acts with your permissions and asks before changing anything.",
                { provider: feature()?.provider ?? "--", model: feature()?.model ?? "--" })}</p>
            <ol class="flex-1 overflow-auto list-none m-0 p-4 grid gap-3 content-start" aria-label={t("Conversation")} aria-live="polite" aria-busy={busy() ? "true" : "false"}>
              <For each={view()?.turns ?? []}>{turn => (
                <>
                  <Show when={turn.text}>
                    <li class={turn.role === "user" ? "justify-self-end max-w-[85%] card p-3 bg-primary-bg" : "max-w-[90%] card p-3"}>
                      <span class="sr-only">{turn.role === "user" ? t("You:") : t("Assistant:")}</span>
                      <span class="whitespace-pre-wrap">{turn.text}</span>
                    </li>
                  </Show>
                  <For each={(turn.tools ?? []).filter(x => view()?.pending?.call_id !== x.id)}>{tool => (
                    <li class="text-sm text-fg-subdued flex items-center gap-2"><Icon name="build" size={16} />{toolLabel(tool.name)}
                      <Show when={tool.input.collection}><code>{String(tool.input.collection)}</code></Show></li>
                  )}</For>
                </>
              )}</For>
              <Show when={busy()}><li class="text-fg-subdued" role="status">{t("Thinking…")}</li></Show>
            </ol>
            <Show when={view()?.pending}>{p => (
              <section class="m-4 mt-0 notice grid gap-3" data-kind="warning" aria-labelledby="ai-pending-title">
                <h2 id="ai-pending-title" class="m-0 text-base flex items-center gap-2"><Icon name="approval" />
                  {t("The assistant wants to: {action}", { action: toolLabel(p().preview.tool) })}
                  <Show when={p().preview.input.collection}><code>{String(p().preview.input.collection)}</code></Show></h2>
                <Show when={p().preview.changes?.length} fallback={<pre class="m-0 text-xs overflow-auto max-h-48 whitespace-pre-wrap">{JSON.stringify(p().preview.input, null, 2)}</pre>}>
                  <table class="w-full border-collapse text-sm">
                    <caption class="sr-only">{t("Proposed changes")}</caption>
                    <thead><tr><For each={[t("Item"), t("Field"), t("Now"), t("After")]}>{h => <th scope="col" class="text-start p-1">{h}</th>}</For></tr></thead>
                    <tbody>
                      <For each={p().preview.changes}>{ch => (
                        <tr class="border-t border-line-subdued">
                          <td class="p-1"><code>{ch.item}</code></td><td class="p-1"><code>{ch.field}</code></td>
                          <td class="p-1"><del>{show(ch.before)}</del></td><td class="p-1"><ins>{show(ch.after)}</ins></td>
                        </tr>
                      )}</For>
                    </tbody>
                  </table>
                </Show>
                <div class="flex gap-2">
                  <button type="button" class="btn btn-primary" aria-disabled={busy() ? "true" : undefined}
                    onClick={() => !busy() && void send({ decision: { call_id: p().call_id, approve: true } })}><Icon name="check" />{t("Approve")}</button>
                  <button type="button" class="btn btn-secondary" aria-disabled={busy() ? "true" : undefined}
                    onClick={() => !busy() && void send({ decision: { call_id: p().call_id, approve: false } })}>{t("Decline")}</button>
                </div>
              </section>
            )}</Show>
            <Show when={error()}>{m => <div class="px-4"><Notice kind="danger" live>{m()}</Notice></div>}</Show>
            <form class="p-4 border-t border-line flex gap-2 items-end" onSubmit={submit}>
              <div class="field flex-1">
                <label class="sr-only" for="ai-message">{t("Message the assistant")}</label>
                <textarea id="ai-message" class="input py-2 min-h-11" rows={2} placeholder={t("Ask about your content, or ask for a change…")} value={text()}
                  onInput={e => setText(e.currentTarget.value)}
                  onKeyDown={e => { if (e.key === "Enter" && !e.shiftKey) submit(e); }} />
              </div>
              <button type="submit" class="btn btn-primary" aria-label={t("Send")} aria-disabled={busy() ? "true" : undefined}><Icon name="send" /></button>
            </form>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}
