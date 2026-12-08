// Toasts: short confirmations that don't move the page. toast() queues one;
// <Toaster /> renders the queue once, at the app root. A toast leaves on its
// own unless the pointer or keyboard focus is on it; errors stay longer.
import { createSignal, For } from "solid-js";
import { t } from "../lib/i18n.ts";
import { Icon } from "./Icon.tsx";

type Kind = "success" | "info" | "danger";
type Toast = { id: number; kind: Kind; message: string };

const icons: Record<Kind, string> = { success: "check_circle", info: "info", danger: "error" };
const [toasts, setToasts] = createSignal<Toast[]>([]);
const timers = new Map<number, number>();
let next = 1;

function dismiss(id: number) {
  window.clearTimeout(timers.get(id));
  timers.delete(id);
  setToasts(list => list.filter(x => x.id !== id));
}

function arm(id: number, kind: Kind) {
  window.clearTimeout(timers.get(id));
  timers.set(id, window.setTimeout(() => dismiss(id), kind === "danger" ? 8000 : 4000));
}

/** Shows a toast. The same message twice in a row restarts its timer instead of stacking. */
export function toast(message: string, kind: Kind = "success") {
  const same = toasts().find(x => x.message === message && x.kind === kind);
  if (same) { arm(same.id, kind); return; }
  const id = next++;
  setToasts(list => [...list.slice(-3), { id, kind, message }]);
  arm(id, kind);
}

export function Toaster() {
  return (
    <div class="toaster" role="status" aria-live="polite">
      <For each={toasts()}>{x => (
        <div class="toast" data-kind={x.kind}
          onPointerEnter={() => window.clearTimeout(timers.get(x.id))} onPointerLeave={() => arm(x.id, x.kind)}
          onFocusIn={() => window.clearTimeout(timers.get(x.id))} onFocusOut={() => arm(x.id, x.kind)}>
          <Icon name={icons[x.kind]} />
          <span class="toast-text">{x.message}</span>
          <button type="button" class="btn-icon" aria-label={t("Dismiss")} onClick={() => dismiss(x.id)}><Icon name="close" /></button>
        </div>
      )}</For>
    </div>
  );
}
