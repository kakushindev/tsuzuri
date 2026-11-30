// Settings › AI (PRD SET-6, AI-1, AI-6): providers with write-only keys,
// which model each feature uses, what may be sent to providers, monthly
// budgets and usage.
import { createSignal, For, onSettled, Show } from "solid-js";
import { Confirm, Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { Checkbox, SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, patch, request } from "../lib/api.ts";
import { loadAIStatus } from "../lib/ai.ts";
import { t } from "../lib/i18n.ts";
import { collections } from "../lib/session.ts";

type Provider = { id: string; name: string; kind: string; base_url: string | null; models: string[]; enabled: boolean; key_set: boolean; header_names: string[] | null };
type Settings = { ai_assistant_enabled: boolean; ai_assistant_provider: string | null; ai_assistant_model: string | null; ai_translation_enabled: boolean;
  ai_translation_provider: string | null; ai_translation_model: string | null; ai_translation_style: string | null; ai_monthly_token_budget: number | null;
  ai_blocked_collections: string[] };
type Usage = { user: string; feature: string; provider: string; model: string; input_tokens: number; output_tokens: number; calls: number };

const errorText = (e: unknown) => (e instanceof ApiError ? e.message : String(e));
const kinds = () => [{ value: "anthropic", text: "Anthropic" }, { value: "openai", text: "OpenAI" }, { value: "google", text: "Google" },
  { value: "openai_compatible", text: t("OpenAI-compatible endpoint") }];
const kindText = (k: string) => kinds().find(x => x.value === k)?.text ?? k;
const settingKeys: Array<keyof Settings> = ["ai_assistant_enabled", "ai_assistant_provider", "ai_assistant_model", "ai_translation_enabled", "ai_translation_provider",
  "ai_translation_model", "ai_translation_style", "ai_monthly_token_budget", "ai_blocked_collections"];

export function AISettings() {
  const [providers, setProviders] = createSignal<Provider[]>([]);
  const [s, setS] = createSignal<Settings | undefined>();
  const [usage, setUsage] = createSignal<Usage[]>([]);
  const [editing, setEditing] = createSignal<Provider | "new" | undefined>();
  const [removing, setRemoving] = createSignal<Provider | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [saved, setSaved] = createSignal("");
  async function load() {
    try {
      setProviders(await get<Provider[]>("/ai/providers"));
      setS(await get<Settings>("/settings"));
      setUsage(await get<Usage[]>("/ai/usage"));
    } catch (e) { setError(errorText(e)); }
  }
  onSettled(() => { void load(); });
  const set = (v: Partial<Settings>) => setS(x => x && { ...x, ...v });
  async function save() {
    const v = s()!;
    const body = Object.fromEntries(settingKeys.map(k => [k, v[k]]));
    try { setS(await patch<Settings>("/settings", body)); setSaved(t("Saved.")); void loadAIStatus(); } catch (e) { setError(errorText(e)); }
  }
  const providerOptions = () => [{ value: "", text: t("None") }, ...providers().map(p => ({ value: p.id, text: p.name }))];
  const modelOptions = (id: string | null) => {
    const p = providers().find(x => x.id === id);
    return [{ value: "", text: t("Choose a model") }, ...(p?.models ?? []).map(m => ({ value: m, text: m }))];
  };
  const all = () => collections().filter(c => c.schema).map(c => c.collection).sort();
  const shared = (name: string) => !(s()?.ai_blocked_collections ?? []).includes(name);
  const share = (name: string, on: boolean) => set({ ai_blocked_collections: on ? s()!.ai_blocked_collections.filter(x => x !== name) : [...s()!.ai_blocked_collections, name] });

  return (
    <div class="grid gap-10 max-w-[1000px]">
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <section class="grid gap-3" aria-labelledby="ai-providers">
        <div class="flex items-center gap-3"><h2 id="ai-providers" class="m-0 text-lg">{t("Providers")}</h2><span class="flex-1" />
          <button type="button" class="btn btn-primary" onClick={() => setEditing("new")}><Icon name="add" />{t("Add provider")}</button></div>
        <Show when={providers().length} fallback={<EmptyState icon="smart_toy" title={t("No providers yet")}>{t("Add Anthropic, OpenAI, Google or an OpenAI-compatible endpoint, then choose which features use it.")}</EmptyState>}>
          <ul class="list-none m-0 p-0 grid gap-2" aria-label={t("Providers")}>
            <For each={providers()}>{p => (
              <li class="card p-3 flex flex-wrap items-center gap-3">
                <span class="font-semibold">{p.name}</span><span class="text-fg-subdued">{kindText(p.kind)}</span>
                <span class="text-sm">{p.key_set ? t("Key saved") : t("No key")}</span>
                <span class="text-sm text-fg-subdued">{p.models.join(", ")}</span>
                <span class="flex-1" />
                <Show when={!p.enabled}><span class="text-sm">{t("Off")}</span></Show>
                <button type="button" class="btn-icon" aria-label={t("Edit {name}", { name: p.name })} onClick={() => setEditing(p)}><Icon name="edit" /></button>
                <button type="button" class="btn-icon" aria-label={t("Remove {name}", { name: p.name })} onClick={() => setRemoving(p)}><Icon name="delete" /></button>
              </li>
            )}</For>
          </ul>
        </Show>
      </section>

      <Show when={s()}>{v => (
        <form class="grid gap-10" onSubmit={e => { e.preventDefault(); void save(); }}>
          <section class="grid gap-4 max-w-[792px]" aria-labelledby="ai-assistant">
            <h2 id="ai-assistant" class="m-0 text-lg">{t("Assistant")}</h2>
            <Checkbox label={t("Turn on the assistant")} checked={v().ai_assistant_enabled} onChange={x => set({ ai_assistant_enabled: x })}
              hint={t("A chat in the studio that works through the same tools as MCP, with each user's permissions. It asks before every change.")} />
            <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
              <SelectField label={t("Assistant provider")} value={v().ai_assistant_provider ?? ""} onChange={x => set({ ai_assistant_provider: x || null })} options={providerOptions()} />
              <SelectField label={t("Assistant model")} value={v().ai_assistant_model ?? ""} onChange={x => set({ ai_assistant_model: x || null })} options={modelOptions(v().ai_assistant_provider)} />
            </div>
          </section>
          <section class="grid gap-4 max-w-[792px]" aria-labelledby="ai-translation">
            <h2 id="ai-translation" class="m-0 text-lg">{t("Translation")}</h2>
            <Checkbox label={t("Turn on machine translation")} checked={v().ai_translation_enabled} onChange={x => set({ ai_translation_enabled: x })}
              hint={t("Fills empty languages in translations fields. Editors review the text; nothing is saved until they save.")} />
            <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
              <SelectField label={t("Translation provider")} value={v().ai_translation_provider ?? ""} onChange={x => set({ ai_translation_provider: x || null })} options={providerOptions()} />
              <SelectField label={t("Translation model")} value={v().ai_translation_model ?? ""} onChange={x => set({ ai_translation_model: x || null })} options={modelOptions(v().ai_translation_provider)} />
            </div>
            <TextField multiline label={t("Glossary and style guide")} value={v().ai_translation_style ?? ""} onInput={x => set({ ai_translation_style: x || null })}
              hint={t("Terms to keep or translate a certain way, and the tone to use.")} />
          </section>
          <section class="grid gap-4" aria-labelledby="ai-data">
            <h2 id="ai-data" class="m-0 text-lg">{t("Data sent to providers")}</h2>
            <p class="m-0 text-fg-subdued max-w-[792px]">{t("Only checked collections may be read by the assistant and MCP clients or sent for translation. Leave collections with personal data unchecked.")}</p>
            <fieldset class="border-0 p-0 m-0">
              <legend class="sr-only">{t("Collections shared with AI")}</legend>
              <div class="grid gap-x-6 md:grid-cols-3">
                <For each={all()}>{name => <Checkbox label={name.replace(/^tsuzuri_/, "")} checked={shared(name)} onChange={on => share(name, on)} />}</For>
              </div>
            </fieldset>
            <TextField class="max-w-[360px]" type="number" label={t("Monthly tokens per user")} value={v().ai_monthly_token_budget === null ? "" : String(v().ai_monthly_token_budget)}
              onInput={x => set({ ai_monthly_token_budget: x === "" ? null : Number(x) })} hint={t("Leave empty for no limit.")} />
          </section>
          <div class="flex items-center gap-4">
            <button type="submit" class="btn btn-primary">{t("Save")}</button>
            <span role="status" class="text-success">{saved()}</span>
          </div>
        </form>
      )}</Show>

      <section class="grid gap-3" aria-labelledby="ai-usage">
        <h2 id="ai-usage" class="m-0 text-lg">{t("Usage this month")}</h2>
        <Show when={usage().length} fallback={<p class="m-0 text-fg-subdued">{t("No usage yet.")}</p>}>
          <div class="overflow-x-auto card" tabindex="0" role="region" aria-label={t("Usage this month")}>
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Usage this month")}</caption>
              <thead><tr class="border-b border-line">
                <For each={[t("Who"), t("Feature"), t("Provider"), t("Model"), t("Calls"), t("Tokens in"), t("Tokens out")]}>{h => <th scope="col" class="text-start p-2 text-fg-accent">{h}</th>}</For>
              </tr></thead>
              <tbody><For each={usage()}>{u => (
                <tr class="border-b border-line-subdued">
                  <td class="p-2">{u.user}</td><td class="p-2">{u.feature === "assistant" ? t("Assistant") : t("Translation")}</td>
                  <td class="p-2">{u.provider}</td><td class="p-2"><code>{u.model}</code></td>
                  <td class="p-2">{u.calls}</td><td class="p-2">{u.input_tokens}</td><td class="p-2">{u.output_tokens}</td>
                </tr>
              )}</For></tbody>
            </table>
          </div>
        </Show>
      </section>

      <Show when={editing()} keyed>{p => <ProviderDrawer provider={p === "new" ? undefined : p} onClose={() => setEditing(undefined)} onSaved={() => { setEditing(undefined); void load(); }} />}</Show>
      <Confirm open={!!removing()} onOpenChange={o => { if (!o) setRemoving(undefined); }} title={t("Remove {name}?", { name: removing()?.name ?? "" })}
        body={t("Features that use it stop until you choose another provider.")} action={t("Remove")}
        onConfirm={() => { const p = removing()!; setRemoving(undefined); void request(`/ai/providers/${p.id}`, { method: "DELETE" }).then(load, e => setError(errorText(e))); }} />
    </div>
  );
}

function ProviderDrawer(props: { provider?: Provider; onClose: () => void; onSaved: () => void }) {
  const p = props.provider;
  const [name, setName] = createSignal(p?.name ?? "");
  const [kind, setKind] = createSignal(p?.kind ?? "anthropic");
  const [baseURL, setBaseURL] = createSignal(p?.base_url ?? "");
  const [key, setKey] = createSignal("");
  const [headers, setHeaders] = createSignal("");
  const [models, setModels] = createSignal(p?.models.join(", ") ?? "");
  const [enabled, setEnabled] = createSignal(p?.enabled ?? true);
  const [error, setError] = createSignal<string | undefined>();
  async function save() {
    const body: Record<string, unknown> = { name: name(), kind: kind(), base_url: baseURL(), enabled: enabled(),
      models: models().split(",").map(m => m.trim()).filter(Boolean) };
    if (key()) body.api_key = key();
    if (headers().trim()) {
      try { body.headers = JSON.parse(headers()); } catch { setError(t("Headers must be a JSON object, for example {\"X-Org\": \"value\"}.")); return; }
    }
    if (!p && !models().trim()) delete body.models; // the server suggests defaults
    try {
      if (p) await request(`/ai/providers/${p.id}`, { method: "PATCH", body });
      else await request("/ai/providers", { method: "POST", body });
      props.onSaved();
    } catch (e) { setError(errorText(e)); }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={p ? p.name : t("Add provider")} crumb={t("AI")} onConfirm={() => void save()}>
      <div class="grid gap-8 max-w-[792px]">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
          <TextField label={t("Name")} required value={name()} onInput={setName} autofocus />
          <SelectField label={t("Kind")} value={kind()} onChange={setKind} options={kinds()} />
          <TextField class="md:col-span-2" label={t("Base URL")} mono value={baseURL()} onInput={setBaseURL}
            hint={kind() === "openai_compatible" ? t("Required: the endpoint that serves /chat/completions.") : t("Optional: leave empty for the provider's own endpoint.")} />
          <TextField class="md:col-span-2" label={t("API key")} type="password" value={key()} onInput={setKey}
            hint={p?.key_set ? t("A key is saved. Leave empty to keep it; it's never shown again.") : t("Stored encrypted; it's never shown again.")} />
          <TextField class="md:col-span-2" multiline mono label={t("Extra headers (JSON)")} value={headers()} onInput={setHeaders}
            hint={p?.header_names?.length ? t("Saved headers: {names}. Enter all of them again to change them.", { names: p.header_names.join(", ") }) : t("Optional, stored encrypted.")} />
          <TextField class="md:col-span-2" label={t("Allowed models")} mono value={models()} onInput={setModels}
            hint={t("Separate with commas. Leave empty on a new Anthropic provider for the current Claude models.")} />
        </div>
        <Checkbox label={t("Enabled")} checked={enabled()} onChange={setEnabled} />
      </div>
    </Drawer>
  );
}
