import { Button } from "@kobalte/core/button";
import { createEffect, createMemo, createSignal, flush, For, onSettled, Show } from "solid-js";
import { sessionKey, type Auth, type Session } from "./auth";
import { failure, parseSavedView, parseViews, request, savedQuery, type Query, type SavedView } from "./content";
import type { Collection } from "./schema";
import { apiRoutes } from "./routes";

// States and notices record the identity and collection they belong to and are hidden for any other.
type Scope = { owner: Session; collection: string };
type ViewsState = Scope & { attempt: number } & (
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "ready"; views: SavedView[] });
type Notice = Scope & { state: "ready" | "error"; message: string };

const maxViews = 50;

export function SavedViews(props: {
  auth: Auth;
  owner: Session;
  collection: Collection;
  query: Query;
  onApply: (view: SavedView) => void;
}) {
  const [state, setState] = createSignal<ViewsState | undefined>(undefined);
  const [notice, setNotice] = createSignal<Notice | undefined>(undefined);
  const [attempt, setAttempt] = createSignal(0);
  const [busy, setBusy] = createSignal(false);
  let current: AbortController | undefined;
  let mutation: AbortController | undefined;
  let nameInput: HTMLInputElement | undefined;

  const key = createMemo(() => ({ owner: props.owner, collection: props.collection.name, attempt: attempt() }), {
    equals: (a, b) => a.owner === b.owner && a.collection === b.collection && a.attempt === b.attempt,
  });
  const mine = (scope: Scope | undefined) => scope !== undefined && scope.owner === props.owner
    && scope.collection === props.collection.name;

  async function load(scope: Scope & { attempt: number }) {
    current?.abort();
    const controller = new AbortController();
    current = controller;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]);
    let next: ViewsState;
    let expired = false;
    try {
      const response = await request(scope.owner, `${apiRoutes.views}?${new URLSearchParams({ collection: scope.collection, limit: "100" })}`, signal);
      if (response.ok) {
        const views = parseViews(await response.json());
        next = views ? { ...scope, kind: "ready", views } : { ...scope, kind: "error", message: "The API returned invalid saved views." };
      } else {
        const failed = await failure(response, scope.owner, "your saved views");
        expired = failed.kind === "expired";
        next = { ...scope, kind: "error", message: failed.message };
      }
    } catch {
      if (controller.signal.aborted) return;
      next = { ...scope, kind: "error", message: signal.aborted ? "Loading saved views timed out." : "Could not load your saved views. Check your connection, then retry." };
    }
    if (current !== controller) return;
    current = undefined;
    setState(next);
    if (expired) props.auth.expired();
  }

  createEffect(() => key(), scope => {
    void load(scope);
    return () => { current?.abort(); current = undefined; };
  });

  // A different identity or collection drops the listed views, notices, any half-finished mutation and typed name.
  createEffect(() => `${sessionKey(props.owner)}\u0000${props.collection.name}`, () => {
    if (nameInput) nameInput.value = "";
    setState(undefined);
    setNotice(undefined);
    return () => { mutation?.abort(); mutation = undefined; setBusy(false); };
  });

  onSettled(() => () => { current?.abort(); mutation?.abort(); });

  const view = createMemo((): ViewsState => {
    const value = state();
    return value && mine(value) && value.attempt === attempt()
      ? value : { owner: props.owner, collection: props.collection.name, attempt: attempt(), kind: "loading" };
  });
  const shownNotice = () => { const value = notice(); return mine(value) ? value : undefined; };
  const views = () => { const value = view(); return value.kind === "ready" ? value.views : []; };

  /** Runs one mutation at a time for the current scope; returns undefined when superseded. */
  async function mutate(method: string, url: string, body?: unknown): Promise<Response | undefined> {
    const session = props.auth.session();
    if (session.kind !== "signed-in" || mutation) return undefined;
    const token = session.csrfToken;
    const controller = new AbortController();
    mutation = controller;
    setBusy(true);
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    try {
      return await request(props.owner, url, signal, {
        method,
        headers: { "X-CSRF-Token": token, ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
    } catch {
      if (controller.signal.aborted && mutation !== controller) return undefined;
      return Response.error();
    } finally {
      if (mutation === controller) { mutation = undefined; setBusy(false); }
    }
  }

  function report(scope: Scope, state: Notice["state"], message: string) {
    if (scope.owner === props.owner && scope.collection === props.collection.name) setNotice({ ...scope, state, message });
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (busy()) return;
    const scope: Scope = { owner: props.owner, collection: props.collection.name };
    const name = nameInput?.value.trim() ?? "";
    if (name === "") {
      report(scope, "error", "Enter a name for the view.");
      nameInput?.focus();
      return;
    }
    const response = await mutate("POST", apiRoutes.views, { collection: scope.collection, name, query: savedQuery(props.query) });
    if (!response || !mine(scope)) return;
    if (response.type === "error") {
      report(scope, "error", "Could not reach the API. Your view was not saved; try again.");
      return;
    }
    if (response.ok) {
      const saved = parseSavedView(await response.json().catch(() => undefined));
      if (!saved || !mine(scope)) {
        if (!saved) report(scope, "error", "The API returned an invalid saved view. Refresh saved views to see it.");
        return;
      }
      const value = state();
      if (value && mine(value) && value.kind === "ready") setState({ ...value, views: [...value.views, saved] });
      if (nameInput) nameInput.value = "";
      report(scope, "ready", `Saved view “${saved.name}”.`);
      return;
    }
    const failed = await failure(response, scope.owner, "saved views");
    if (failed.kind === "expired") { props.auth.expired(); return; }
    if (failed.kind !== "conflict") report(scope, "error", `The view was not saved. ${failed.message}`);
    else if (views().some(v => v.name === name)) report(scope, "error", `You already have a view named “${name}” for ${props.collection.label}. Choose another name.`);
    else if (views().length >= maxViews) report(scope, "error", `You can keep up to ${maxViews} views for ${props.collection.label}. Delete one, then save again.`);
    else report(scope, "error", `The view was not saved: the name “${name}” is taken or you reached ${maxViews} views. Refresh saved views, then try again.`);
  }

  async function remove(saved: SavedView) {
    if (busy()) return;
    const scope: Scope = { owner: props.owner, collection: props.collection.name };
    const response = await mutate("DELETE", apiRoutes.view(saved.id));
    if (!response || !mine(scope)) return;
    if (response.type === "error") {
      report(scope, "error", `Could not reach the API. “${saved.name}” was not deleted; try again.`);
      return;
    }
    if (response.ok || response.status === 404) {
      const value = state();
      if (value && mine(value) && value.kind === "ready") setState({ ...value, views: value.views.filter(v => v.id !== saved.id) });
      report(scope, "ready", `Deleted view “${saved.name}”.`);
      flush(); // The deleted row's button is gone; keep focus in the panel.
      nameInput?.focus();
      return;
    }
    const failed = await failure(response, scope.owner, "saved views");
    if (failed.kind === "expired") { props.auth.expired(); return; }
    report(scope, "error", `“${saved.name}” was not deleted. ${failed.message}`);
  }

  function apply(saved: SavedView) {
    if (!saved.valid) return;
    props.onApply(saved);
    report({ owner: props.owner, collection: props.collection.name }, "ready", `Applied view “${saved.name}”.`);
  }

  function status(): string {
    const value = view();
    if (value.kind === "loading") return "Loading your saved views…";
    if (value.kind === "error") return value.message;
    const own = shownNotice();
    if (own) return own.message;
    const count = value.views.length;
    return count === 0 ? `No saved views for ${props.collection.label} yet.` : `${count} saved ${count === 1 ? "view" : "views"}.`;
  }

  return (
    <section class="saved-views" aria-labelledby="saved-views-title">
      <h3 id="saved-views-title">Saved views</h3>
      <p class="result" role="status" aria-atomic="true"
        data-state={view().kind === "ready" ? shownNotice()?.state ?? "ready" : view().kind}>{status()}</p>
      <Button type="button" class="secondary" aria-disabled={view().kind === "loading" ? "true" : "false"}
        onClick={() => { if (view().kind !== "loading") { setNotice(undefined); setAttempt(n => n + 1); } }}>
        {view().kind === "error" ? "Retry saved views" : "Refresh saved views"}
      </Button>
      <form class="save-view" onSubmit={save}>
        <label for="save-view-name">View name</label>
        <div class="inline">
          <input id="save-view-name" ref={el => (nameInput = el)} name="name" type="text" maxlength={80} autocomplete="off"
            aria-describedby="save-view-hint" />
          <Button type="submit" aria-disabled={busy() || views().length >= maxViews ? "true" : "false"}>Save view</Button>
        </div>
        <small id="save-view-hint">Saves the current search, sort and columns for {props.collection.label}.</small>
      </form>
      <Show when={views().length > 0}>
        <ul class="views">
          <For each={views()}>{saved => (
            <li>
              <span class="view-name">{saved.name}</span>
              {saved.valid ? null : <span class="unavailable">Unavailable: uses fields you can no longer read</span>}
              <span class="view-actions">
                <Button type="button" aria-disabled={saved.valid ? "false" : "true"} aria-label={`Apply ${saved.name}`}
                  onClick={() => apply(saved)}>Apply</Button>
                <Button type="button" class="secondary" aria-disabled={busy() ? "true" : "false"} aria-label={`Delete ${saved.name}`}
                  onClick={() => void remove(saved)}>Delete</Button>
              </span>
            </li>
          )}</For>
        </ul>
      </Show>
    </section>
  );
}
