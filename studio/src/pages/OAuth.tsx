// Consent for MCP clients signing in with OAuth (PRD MCP-4). The grant
// becomes an MCP-only token in the user's Tokens list.
import { createSignal, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { state } from "../lib/session.ts";
import { PublicFrame } from "./Public.tsx";

export function OAuthConsent(props: { query: URLSearchParams }) {
  const q = props.query;
  const [client, setClient] = createSignal<{ client_name: string; redirect_host: string } | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [readOnly, setReadOnly] = createSignal(true);
  const [busy, setBusy] = createSignal(false);
  const who = () => { const s = state(); return s.kind === "ready" || s.kind === "no-app" ? (s.me.email ?? "") : ""; };
  onSettled(() => {
    get<{ client_name: string; redirect_host: string }>("/oauth/client", { client_id: q.get("client_id") ?? "", redirect_uri: q.get("redirect_uri") ?? "" })
      .then(setClient, e => setError(e instanceof ApiError ? e.message : String(e)));
  });
  async function decide(approve: boolean) {
    setBusy(true);
    try {
      const r = await request<{ redirect: string }>("/oauth/authorize", { method: "POST", body: { client_id: q.get("client_id"), redirect_uri: q.get("redirect_uri"),
        state: q.get("state") ?? "", code_challenge: q.get("code_challenge"), approve, read_only: readOnly() } });
      window.location.assign(r.data.redirect);
    } catch (e) { setError(e instanceof ApiError ? e.message : String(e)); setBusy(false); }
  }
  return (
    <PublicFrame title={client() ? t("Connect {client}", { client: client()!.client_name }) : t("Connect an MCP client")}>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={client()}>{c => (
        <div class="grid gap-5">
          <p class="m-0">{t("{client} wants to read and use this workspace as you ({email}), with your permissions.", { client: c().client_name, email: who() })}</p>
          <p class="m-0 text-fg-subdued">{t("After you approve, you return to {host}. The access appears under Your account › Personal access tokens, where you can revoke it. It expires in 30 days.", { host: c().redirect_host })}</p>
          <fieldset class="border-0 p-0 m-0 grid gap-1">
            <legend class="field-label mb-1">{t("Access")}</legend>
            <label class="flex items-center gap-3 row-control"><input type="radio" name="oauth-access" class="size-5" checked={readOnly()} onChange={() => setReadOnly(true)} />{t("Read only")}</label>
            <label class="flex items-center gap-3 row-control"><input type="radio" name="oauth-access" class="size-5" checked={!readOnly()} onChange={() => setReadOnly(false)} />{t("Read and write")}</label>
          </fieldset>
          <div class="flex flex-wrap gap-3">
            <button type="button" class="btn btn-primary" aria-disabled={busy() ? "true" : undefined} onClick={() => !busy() && void decide(true)}><Icon name="check" />{t("Approve")}</button>
            <button type="button" class="btn btn-secondary" aria-disabled={busy() ? "true" : undefined} onClick={() => !busy() && void decide(false)}>{t("Deny")}</button>
          </div>
        </div>
      )}</Show>
    </PublicFrame>
  );
}
