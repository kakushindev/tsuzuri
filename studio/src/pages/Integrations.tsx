// Settings › Integrations: how to connect an app, site or tool to this
// project's data. Three steps (token, collection, request), then every
// endpoint to copy, then the other ways in and out.
import { createMemo, createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { SelectField } from "../components/Inputs.tsx";
import { CopyField } from "../components/SaveBar.tsx";
import { API } from "../lib/api.ts";
import { lang, t } from "../lib/i18n.ts";
import { BASE } from "../lib/router.ts";
import { displayName } from "../lib/schema.ts";
import { collections } from "../lib/session.ts";
import { schema } from "./DataModel.tsx";

type Kind = "rest" | "graphql" | "js";

export function Integrations() {
  const origin = location.origin;
  const mine = createMemo(() => collections().filter(c => !c.collection.startsWith("tsuzuri_") && c.schema));
  const [picked, setPicked] = createSignal("");
  const [kind, setKind] = createSignal<Kind>("rest");
  const name = () => picked() || mine()[0]?.collection || "your_collection";
  const key = () => schema()?.fields.find(f => f.collection === name() && f.schema?.is_primary_key)?.field ?? "id";
  const snippet = () => {
    const c = name();
    if (kind() === "rest") return `curl "${origin}${API}/items/${c}?limit=10" \\\n  -H "Authorization: Bearer YOUR_TOKEN"`;
    if (kind() === "graphql") return `curl "${origin}${API}/graphql" \\\n  -H "Authorization: Bearer YOUR_TOKEN" \\\n  -H "Content-Type: application/json" \\\n  -d '{"query":"{ ${c} { ${key()} } }"}'`;
    return `const res = await fetch("${origin}${API}/items/${c}?limit=10", {\n  headers: { Authorization: "Bearer YOUR_TOKEN" },\n});\nconst { data } = await res.json();`;
  };
  const kinds: Array<{ id: Kind; text: string }> = [{ id: "rest", text: "REST" }, { id: "graphql", text: "GraphQL" }, { id: "js", text: "JavaScript" }];
  const more = () => [
    { icon: "bolt", href: `${BASE}/settings/flows`, title: t("Automations"), text: t("Call another service when an item changes, or let a service call a URL here to run steps.") },
    { icon: "smart_toy", href: `${BASE}/settings/mcp`, title: "MCP", text: t("Let AI assistants read and edit content as the person who connects them.") },
    { icon: "auto_awesome", href: `${BASE}/settings/ai`, title: t("AI"), text: t("Add a model provider for the assistant and for translation.") },
    { icon: "admin_panel_settings", href: `${BASE}/settings/policies`, title: t("Access policies"), text: t("Decide what a token's owner, or the public, may read and change.") },
  ];
  return (
    <div class="settings">
      <section class="settings-section" aria-labelledby="int-steps">
        <h2 id="int-steps">{t("Set up in three steps")}</h2>
        <ol class="steps">
          <li>
            <h3>{t("Create an access token")}</h3>
            <p>{t("A token acts as you, limited to the surfaces and collections you choose. The secret is shown once.")}</p>
            <div><a class="btn btn-secondary" href={`${BASE}/account`}><Icon name="key" />{t("Open your tokens")}</a></div>
          </li>
          <li>
            <h3>{t("Pick a collection")}</h3>
            <Show when={mine().length} fallback={<p>{t("No collections yet.")} <a href={`${BASE}/settings/data-model`}>{t("Create one in Schema.")}</a></p>}>
              <SelectField label={t("Collection")} value={name()} onChange={setPicked}
                options={mine().map(c => ({ value: c.collection, text: displayName(c.collection, c.meta?.translations as never, lang()) }))} />
            </Show>
          </li>
          <li>
            <h3>{t("Copy a request")}</h3>
            <p>{t("Replace YOUR_TOKEN with the token's secret. Keep it on a server, never in public code.")}</p>
            <div class="segmented w-fit" role="group" aria-label={t("Request style")}>
              <For each={kinds}>{k => <button type="button" aria-pressed={kind() === k.id ? "true" : "false"} onClick={() => setKind(k.id)}>{k.text}</button>}</For>
            </div>
            <CopyField multiline id="int-snippet" label={t("Request")} value={snippet()} />
          </li>
        </ol>
      </section>
      <section class="settings-section" aria-labelledby="int-endpoints">
        <h2 id="int-endpoints">{t("Endpoints")}</h2>
        <CopyField id="int-rest" label={t("REST API")} value={`${origin}${API}`} hint={t("Items live under /items/{collection}. Filter, sort, search and paginate with query parameters.")} />
        <CopyField id="int-graphql" label="GraphQL" value={`${origin}${API}/graphql`} hint={t("One query for exactly the fields you need, across relations.")} />
        <CopyField id="int-realtime" label={t("Realtime")} value={`${origin.replace(/^http/, "ws")}/websocket`} hint={t("A WebSocket that sends changes as they are saved.")} />
        <CopyField id="int-mcp" label="MCP" value={`${origin}${API}/mcp`} hint={t("Add as a remote MCP server in an AI assistant.")} />
      </section>
      <section class="settings-section" aria-labelledby="int-more">
        <h2 id="int-more">{t("More ways to connect")}</h2>
        <ul class="link-list">
          <For each={more()}>{m => (
            <li><a href={m.href}><Icon name={m.icon} /><span class="grid min-w-0"><strong>{m.title}</strong><span>{m.text}</span></span><Icon name="chevron_right" /></a></li>
          )}</For>
        </ul>
      </section>
    </div>
  );
}
