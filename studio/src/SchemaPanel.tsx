import { Button } from "@kobalte/core/button";
import { createEffect, createMemo, createSignal, For } from "solid-js";
import { sessionKey, type Auth, type Session } from "./auth";
import { parseCollections, type Collection, type Field } from "./schema";
import { apiRoutes } from "./routes";

// Every state records the identity it was loaded for; a state for any other identity, even a later sign-in
// to the same account, is never rendered.
type SchemaState = { owner: Session | undefined } & (
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "ready"; collections: Collection[] });

function status(state: SchemaState, personal: boolean): string {
  if (state.kind === "loading") return personal ? "Loading your collections…" : "Loading public collections…";
  if (state.kind === "error") return state.message;
  const count = state.collections.length;
  const noun = count === 1 ? "collection" : "collections";
  if (personal) return count === 0 ? "No collections are available to you." : `${count} ${noun} available to you.`;
  return count === 0 ? "No public collections are available." : `${count} public ${noun} available.`;
}

function preview(field: Field) {
  switch (field.widget) {
    case "text": case "number": case "checkbox": case "date": case "time":
      return <input type={field.widget} disabled />;
    case "datetime": return <input type="datetime-local" disabled />;
    case "textarea": case "json": return <textarea rows={3} disabled />;
    case "relation": case "multi-relation":
      return <select disabled multiple={field.widget === "multi-relation"}>
        <option>{field.targetCollection ? `Related collection: ${field.targetCollection}` : "Related collection"}</option>
      </select>;
    default: return <output>Preview unavailable for this widget.</output>;
  }
}

export function SchemaPanel(props: { auth: Auth }) {
  // Same account and role → same identity; re-committing an equal session must not refetch.
  const identity = createMemo(() => props.auth.session(), { equals: (a, b) => sessionKey(a) === sessionKey(b) });
  const [state, setState] = createSignal<SchemaState>({ owner: undefined, kind: "loading" });
  const personal = () => identity().kind === "signed-in";
  let current: AbortController | undefined;

  // `refresh` clears the current projection itself; after an identity change `view` already shows loading.
  async function load(owner: Session, refresh: boolean) {
    const controller = new AbortController();
    current = controller;
    if (refresh) setState({ owner, kind: "loading" });
    const signedIn = owner.kind === "signed-in";
    const subject = signedIn ? "your schema" : "the public schema";
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]);
    let next: SchemaState;
    let expired = false;
    try {
      // Anonymous views never send the cookie, so they cannot show another principal's metadata.
      const response = await fetch(apiRoutes.schema, {
        cache: "no-store", credentials: signedIn ? "same-origin" : "omit", redirect: "error", signal,
      });
      if (signedIn && response.status === 401) {
        expired = true;
        next = { owner, kind: "error", message: "Your session ended. Sign in again to see your collections." };
      } else if (!response.ok) {
        next = { owner, kind: "error", message: `Could not load ${subject} (HTTP ${response.status}).` };
      } else {
        const collections = parseCollections(await response.json());
        next = collections
          ? { owner, kind: "ready", collections }
          : { owner, kind: "error", message: `The API returned an invalid ${signedIn ? "schema" : "public schema"}.` };
      }
    } catch {
      next = { owner, kind: "error", message: signal.aborted ? "The schema request timed out." : `Could not load ${subject}. Check your connection, then retry.` };
    }
    if (current === controller) {
      current = undefined;
      setState(next);
      if (expired) props.auth.expired();
    }
  }

  // Every identity change fetches the new principal's schema; `view` hides the previous one in the same flush.
  createEffect(() => identity(), session => {
    if (session.kind !== "checking") void load(session, false);
    return () => { current?.abort(); current = undefined; };
  });

  function refresh() {
    const session = identity();
    if (current || session.kind === "checking") return;
    void load(session, true);
  }

  const view = createMemo((): SchemaState => {
    const value = state();
    const owner = identity();
    return value.owner === owner ? value : { owner, kind: "loading" };
  });

  function collections() {
    const value = view();
    return value.kind === "ready" ? value.collections : undefined;
  }

  return (
    <section class="schema-panel" aria-labelledby="schema-title">
      <h2 id="schema-title">{personal() ? "Your collections" : "Public collections"}</h2>
      <p>{personal()
        ? "Preview the fields your role can read. Fields marked “Writable” can be edited with your role. These controls show the schema, not saved records."
        : "Preview the fields available to public readers. These controls show the schema, not saved records."}</p>
      <p class="result" role="status" aria-atomic="true" data-state={view().kind}>{status(view(), personal())}</p>
      <Button type="button" aria-disabled={view().kind === "loading" ? "true" : "false"} onClick={refresh}>
        {view().kind === "error" ? "Retry schema" : "Refresh schema"}
      </Button>
      <For each={collections()}>{collection => (
        <article class="collection" aria-label={collection.label}>
          <h3>{collection.label}</h3>
          <code>{collection.name}</code>
          {collection.fields.length === 0 ? <p>No fields are available.</p> : (
            <ul class="fields">
              <For each={collection.fields}>{field => (
                <li>
                  <label><span>{field.label}</span>{preview(field)}</label>
                  <small class="field-meta">
                    <code>{field.name}</code> · {field.type} · {field.widget}
                    {field.writable ? <> · <strong class="writable">Writable</strong></> : null}
                  </small>
                </li>
              )}</For>
            </ul>
          )}
        </article>
      )}</For>
    </section>
  );
}
