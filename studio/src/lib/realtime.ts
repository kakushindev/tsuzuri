// One shared WebSocket for live updates and presence (PRD API-4, EDT-9).
// The socket authenticates with the session cookie on the handshake,
// reconnects with backoff, and re-sends subscriptions and presence after a
// reconnect. Everything here is best effort: the studio works without it.
import { createSignal } from "solid-js";

export type LiveEvent = { event: "init" | "create" | "update" | "delete"; data: unknown[] };
export type Viewer = { id: string; name: string; field?: string };

type Sub = { collection: string; item?: string; query?: Record<string, unknown>; on: (e: LiveEvent) => void };

let socket: WebSocket | undefined;
let ready = false;
let retry = 0;
let timer: ReturnType<typeof setTimeout> | undefined;
let seq = 0;
const subs = new Map<string, Sub>();
let spot: { collection: string; item: string; field?: string } | undefined;
const [viewers, setViewers] = createSignal<{ collection: string; item: string; users: Viewer[] } | undefined>();
const [connected, setConnected] = createSignal(false);
export { connected };

function send(m: Record<string, unknown>) {
  if (socket && ready && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(m));
}

function subscribeMessage(uid: string, s: Sub) {
  return { type: "subscribe", uid, collection: s.collection, item: s.item, query: s.query };
}

function connect() {
  if (socket || typeof WebSocket === "undefined") return;
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const ws = new WebSocket(`${proto}//${location.host}/websocket`);
  socket = ws;
  ws.onmessage = e => {
    let m: Record<string, unknown>;
    try { m = JSON.parse(e.data as string); } catch { return; }
    switch (m.type) {
      case "auth":
        if (m.status === "ok") {
          ready = true; retry = 0; setConnected(true);
          for (const [uid, s] of subs) send(subscribeMessage(uid, s));
          if (spot) send({ type: "presence", action: "join", ...spot });
        } else {
          ws.close(); // signed out: don't keep retrying with dead credentials
          retry = 99;
        }
        break;
      case "ping":
        send({ type: "pong" });
        break;
      case "subscription": {
        const s = subs.get(String(m.uid));
        if (s && m.event !== "unsubscribe" && Array.isArray(m.data)) s.on({ event: m.event as LiveEvent["event"], data: m.data });
        break;
      }
      case "presence":
        setViewers({ collection: String(m.collection), item: String(m.item), users: (m.users as Viewer[]) ?? [] });
        break;
    }
  };
  ws.onclose = () => {
    socket = undefined; ready = false; setConnected(false);
    if (!subs.size && !spot) return;
    if (retry >= 99) return;
    clearTimeout(timer);
    timer = setTimeout(connect, Math.min(30_000, 1000 * 2 ** retry++));
  };
}

function idle() {
  if (!subs.size && !spot && socket) { socket.close(); socket = undefined; ready = false; }
}

/** Watches a collection (or one item) for committed changes. Returns the
 *  unsubscribe function. */
export function subscribe(collection: string, on: (e: LiveEvent) => void, opts: { item?: string; query?: Record<string, unknown> } = {}): () => void {
  const uid = `s${++seq}`;
  const s: Sub = { collection, on, ...opts };
  subs.set(uid, s);
  if (retry >= 99) retry = 0;
  connect();
  send(subscribeMessage(uid, s));
  return () => {
    subs.delete(uid);
    send({ type: "unsubscribe", uid });
    idle();
  };
}

/** Announces that this user is looking at an item, optionally in a field. */
export function joinPresence(collection: string, item: string) {
  spot = { collection, item };
  connect();
  send({ type: "presence", action: "join", collection, item });
  return () => {
    spot = undefined;
    send({ type: "presence", action: "leave" });
    setViewers(undefined);
    idle();
  };
}

export function focusField(field: string | undefined) {
  if (!spot || spot.field === field) return;
  spot = { ...spot, field };
  send({ type: "presence", action: "focus", ...spot });
}

/** Others viewing the item, excluding the signed-in user. */
export function othersHere(collection: string, item: string, me: string | undefined): Viewer[] {
  const v = viewers();
  if (!v || v.collection !== collection || v.item !== item) return [];
  return v.users.filter(u => u.id !== me);
}
