// Navigation state that outlives page changes: which tree branches are
// open and how wide the navigation pane is (kept per browser), and where
// each pane was scrolled to (kept per tab).
import { createSignal } from "solid-js";

const KEY = "tsuzuri.nav";
type Saved = { open: Record<string, boolean>; width?: number };

function read(): Saved {
  try { return { open: {}, ...JSON.parse(localStorage.getItem(KEY) ?? "{}") }; } catch { return { open: {} }; }
}
const saved = read();
const [open, setOpenMap] = createSignal<Record<string, boolean>>(saved.open);
const [navWidth, setNavWidthSignal] = createSignal<number>(saved.width ?? 260);

function persist() {
  try { localStorage.setItem(KEY, JSON.stringify({ open: open(), width: navWidth() })); } catch { /* private mode */ }
}

/** Whether a branch is open: the user's choice, else its default. */
export const isOpen = (id: string, fallback: boolean) => open()[id] ?? fallback;
export function setOpen(id: string, value: boolean) {
  setOpenMap(m => ({ ...m, [id]: value }));
  persist();
}
/** Opens branches without overriding a later choice to close them. */
export function openAll(ids: string[]) {
  const m = open();
  if (ids.every(id => m[id] === true)) return;
  setOpenMap({ ...m, ...Object.fromEntries(ids.map(id => [id, true])) });
  persist();
}

export const NAV_MIN = 200, NAV_MAX = 440;
export { navWidth };
export function setNavWidth(w: number) {
  setNavWidthSignal(Math.round(Math.min(NAV_MAX, Math.max(NAV_MIN, w))));
}
export const saveNavWidth = persist;

// Where each navigation pane was scrolled to, for this tab only.
const scrolls = new Map<string, number>();
export const navScroll = (pane: string) => scrolls.get(pane) ?? 0;
export const saveNavScroll = (pane: string, top: number) => { scrolls.set(pane, top); };
