import { createSignal, type Accessor } from "solid-js";
import { apiRoutes } from "./routes";

export type Identity = { accountId: string; email: string; role: string };
export type Session =
  | { kind: "checking" }
  | { kind: "anonymous" }
  | { kind: "signed-in"; identity: Identity; csrfToken: string };
export type AuthStatus = { state: "loading" | "ready" | "error"; message: string };
export interface Auth {
  session: Accessor<Session>;
  status: Accessor<AuthStatus>;
  busy: Accessor<boolean>;
  /** Recovers the session and its CSRF token after a reload. */
  restore(): Promise<void>;
  signIn(email: string, password: string): Promise<boolean>;
  signOut(): Promise<boolean>;
  /** Called when an authenticated request is rejected: the server-side session no longer exists. */
  expired(): void;
  dispose(): void;
}

const sessionURL = apiRoutes.session;

export function object(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

/** Identity changes whenever the account or its role changes; schema views are keyed on it. */
export function sessionKey(session: Session): string {
  return session.kind === "signed-in" ? `session:${session.identity.accountId}:${session.identity.role}` : session.kind;
}

// Accepts only a cookie session: Studio never holds bearer tokens, and a session without CSRF cannot sign out.
function parseSession(body: unknown): Session | undefined {
  if (!object(body) || body.error !== null || !object(body.data)) return undefined;
  const { identity, csrfToken } = body.data;
  if (!object(identity) || identity.credential !== "session" || typeof csrfToken !== "string" || csrfToken === "") return undefined;
  const { accountId, email, role } = identity;
  if (typeof accountId !== "string" || accountId === "" || typeof email !== "string" || email === ""
    || typeof role !== "string" || role === "") return undefined;
  return { kind: "signed-in", identity: { accountId, email, role }, csrfToken };
}

async function errorMessage(response: Response): Promise<string | undefined> {
  try {
    const body: unknown = await response.json();
    if (object(body) && object(body.error) && typeof body.error.message === "string") return body.error.message;
  } catch { /* Fall back to a generic message. */ }
  return undefined;
}

function retryAfter(response: Response): string {
  const seconds = Number.parseInt(response.headers.get("Retry-After") ?? "", 10);
  if (!Number.isFinite(seconds) || seconds <= 0) return "Try again later.";
  if (seconds < 120) return `Try again in ${seconds} ${seconds === 1 ? "second" : "seconds"}.`;
  return `Try again in ${Math.ceil(seconds / 60)} minutes.`;
}

export function describeIdentity(identity: Identity): string {
  return `${identity.email} (${identity.role})`;
}

export function createAuth(): Auth {
  const [session, setSession] = createSignal<Session>({ kind: "checking" });
  const [status, setStatus] = createSignal<AuthStatus>({ state: "loading", message: "Checking whether you are signed in…" });
  const [busy, setBusy] = createSignal(false);
  // Signals update after a flush, so in-flight guards use the latest values held here.
  let pending: AbortController | undefined;
  let latest: Session = { kind: "checking" };

  function commit(next: Session, nextStatus: AuthStatus) {
    latest = next;
    setSession(next);
    setStatus(nextStatus);
  }

  function begin(message: string): AbortController | undefined {
    if (pending) return undefined;
    const controller = new AbortController();
    pending = controller;
    setBusy(true);
    setStatus({ state: "loading", message });
    return controller;
  }

  function end(controller: AbortController): boolean {
    if (pending !== controller) return false;
    pending = undefined;
    setBusy(false);
    return true;
  }

  async function restore() {
    const controller = begin("Checking whether you are signed in…");
    if (!controller) return;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]);
    let next: Session = { kind: "anonymous" };
    let nextStatus: AuthStatus = { state: "ready", message: "Not signed in. Showing public collections." };
    try {
      const response = await fetch(sessionURL, { cache: "no-store", credentials: "same-origin", redirect: "error", signal });
      if (response.ok) {
        const restored = parseSession(await response.json());
        if (restored?.kind === "signed-in") {
          next = restored;
          nextStatus = { state: "ready", message: `Signed in as ${describeIdentity(restored.identity)}.` };
        } else {
          nextStatus = { state: "error", message: "The API returned an invalid session. Showing public collections." };
        }
      } else if (response.status !== 401) {
        nextStatus = { state: "error", message: `Could not check your session (HTTP ${response.status}). Showing public collections; reload to try again.` };
      }
    } catch {
      nextStatus = { state: "error", message: signal.aborted
        ? "Checking your session timed out. Showing public collections; reload to try again."
        : "Could not reach the API to check your session. Showing public collections; reload to try again." };
    }
    if (end(controller)) commit(next, nextStatus);
  }

  async function signIn(email: string, password: string): Promise<boolean> {
    const controller = begin("Signing in…");
    if (!controller) return false;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    let next: Session = { kind: "anonymous" };
    let nextStatus: AuthStatus;
    try {
      const response = await fetch(sessionURL, {
        method: "POST", cache: "no-store", credentials: "same-origin", redirect: "error", signal,
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ email, password }),
      });
      if (response.ok) {
        const created = parseSession(await response.json());
        if (created?.kind === "signed-in") {
          next = created;
          nextStatus = { state: "ready", message: `Signed in as ${describeIdentity(created.identity)}.` };
        } else {
          nextStatus = { state: "error", message: "The API returned an invalid sign-in response. You are not signed in." };
        }
      } else if (response.status === 401) {
        nextStatus = { state: "error", message: "The email or password is incorrect." };
      } else if (response.status === 429) {
        nextStatus = { state: "error", message: `Too many sign-in attempts. ${retryAfter(response)}` };
      } else if (response.status === 422) {
        nextStatus = { state: "error", message: (await errorMessage(response)) ?? "Check the email and password, then try again." };
      } else {
        nextStatus = { state: "error", message: `Could not sign in (HTTP ${response.status}). Try again.` };
      }
    } catch {
      nextStatus = { state: "error", message: signal.aborted
        ? "Signing in timed out. Try again."
        : "Could not reach the API. Check your connection, then try again." };
    }
    if (!end(controller)) return false;
    commit(next, nextStatus);
    return next.kind === "signed-in";
  }

  async function signOut(): Promise<boolean> {
    const current = latest;
    if (current.kind !== "signed-in") return false;
    const controller = begin("Signing out…");
    if (!controller) return false;
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
    let next: Session = current;
    let nextStatus: AuthStatus;
    try {
      const response = await fetch(sessionURL, {
        method: "DELETE", cache: "no-store", credentials: "same-origin", redirect: "error", signal,
        headers: { "X-CSRF-Token": current.csrfToken, Accept: "application/json" },
      });
      if (response.ok) {
        next = { kind: "anonymous" };
        nextStatus = { state: "ready", message: "Signed out. Showing public collections." };
      } else if (response.status === 401) {
        next = { kind: "anonymous" };
        nextStatus = { state: "ready", message: "Your session had already ended. Showing public collections." };
      } else if (response.status === 403) {
        nextStatus = { state: "error", message: "Sign-out was refused because the security check failed. Reload the page, then sign out again." };
      } else {
        nextStatus = { state: "error", message: `Could not sign out (HTTP ${response.status}). You are still signed in; try again.` };
      }
    } catch {
      nextStatus = { state: "error", message: signal.aborted
        ? "Signing out timed out. You may still be signed in; try again."
        : "Could not reach the API. You are still signed in; check your connection, then try again." };
    }
    if (!end(controller)) return false;
    commit(next, nextStatus);
    return next.kind === "anonymous";
  }

  function expired() {
    if (latest.kind !== "signed-in") return;
    pending?.abort();
    pending = undefined;
    setBusy(false);
    commit({ kind: "anonymous" }, { state: "error", message: "Your session ended. Sign in again to see your collections." });
  }

  function dispose() {
    pending?.abort();
    pending = undefined;
  }

  return { session, status, busy, restore, signIn, signOut, expired, dispose };
}
