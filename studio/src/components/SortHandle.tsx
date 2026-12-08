// Drag-and-drop reordering for any vertical list, as one grip button.
//
// Put <SortHandle> inside each row and mark the row with `data-sort-item`.
// The handle finds its row and the row's siblings itself, so lists, nested
// trees and table rows all use it the same way. Dragging works with mouse,
// pen and touch; with the keyboard, focus the grip and press the arrow keys.
import { onCleanup } from "solid-js";
import { t } from "../lib/i18n.ts";
import { Icon } from "./Icon.tsx";

/** `list` with the item at `from` moved to `to`. */
export function reorder<T>(list: readonly T[], from: number, to: number): T[] {
  const next = [...list];
  if (from === to || from < 0 || to < 0 || from >= next.length || to >= next.length) return next;
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item!);
  return next;
}

export function SortHandle(props: {
  /** Element id, so focus returns to the grip after the list re-renders. */
  id: string;
  index: number;
  count: number;
  /** The row's name, for the accessible label. */
  name: string;
  onMove: (from: number, to: number) => void | Promise<void>;
  disabled?: boolean;
}) {
  let stop: (() => void) | undefined;
  onCleanup(() => stop?.());

  const commit = async (from: number, to: number, refocus: boolean) => {
    await props.onMove(from, to);
    if (refocus) window.setTimeout(() => document.getElementById(props.id)?.focus(), 150);
  };

  const start = (e: PointerEvent) => {
    if (props.disabled || e.button !== 0) return;
    const item = (e.currentTarget as HTMLElement).closest<HTMLElement>("[data-sort-item]");
    const parent = item?.parentElement;
    if (!item || !parent) return;
    e.preventDefault();
    const items = [...parent.children].filter((c): c is HTMLElement => c instanceof HTMLElement && c.hasAttribute("data-sort-item"));
    const from = items.indexOf(item), last = items.length - 1;
    if (from < 0 || last < 1) return;
    const rects = items.map(x => x.getBoundingClientRect());
    const gap = from < last ? rects[from + 1]!.top - rects[from]!.bottom : rects[from]!.top - rects[from - 1]!.bottom;
    const step = rects[from]!.height + gap;
    const startY = e.clientY;
    let to = from;
    item.setAttribute("data-dragging", "");
    parent.setAttribute("data-sorting", "");

    const move = (ev: PointerEvent) => {
      const dy = Math.max(rects[0]!.top - rects[from]!.top, Math.min(rects[last]!.bottom - rects[from]!.bottom, ev.clientY - startY));
      item.style.transform = `translateY(${dy}px)`;
      const centre = rects[from]!.top + rects[from]!.height / 2 + dy;
      to = from;
      rects.forEach((r, i) => {
        const mid = r.top + r.height / 2;
        if (i < from && centre <= mid) to = Math.min(to, i);
        if (i > from && centre >= mid) to = Math.max(to, i);
      });
      items.forEach((x, i) => {
        if (x === item) return;
        x.style.transform = i >= to && i < from ? `translateY(${step}px)` : i <= to && i > from ? `translateY(${-step}px)` : "";
      });
    };
    const clear = () => {
      for (const x of items) { x.style.transform = ""; x.style.transition = ""; }
      item.removeAttribute("data-dragging");
      parent.removeAttribute("data-sorting");
    };
    const finish = (done: boolean) => {
      stop?.();
      // The rows hold their dropped places until the new order has rendered.
      if (done && to !== from) {
        // Settle the row into its new slot, so nothing overlaps while the order is saved.
        const settle = to < from ? rects[to]!.top - rects[from]!.top : rects[to]!.bottom - rects[from]!.bottom;
        item.style.transition = "transform 160ms";
        item.style.transform = `translateY(${settle}px)`;
        void commit(from, to, false).finally(clear);
      } else clear();
    };
    const up = () => finish(true);
    const cancel = () => finish(false);
    const key = (ev: KeyboardEvent) => { if (ev.key === "Escape") { ev.preventDefault(); finish(false); } };
    stop = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", cancel);
      window.removeEventListener("keydown", key, true);
      stop = undefined;
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", cancel);
    window.addEventListener("keydown", key, true);
  };

  const keys = (e: KeyboardEvent) => {
    const by = e.key === "ArrowUp" ? -1 : e.key === "ArrowDown" ? 1 : 0;
    if (!by || props.disabled) return;
    e.preventDefault();
    const to = props.index + by;
    if (to >= 0 && to < props.count) void commit(props.index, to, true);
  };

  return (
    <button type="button" class="sort-handle" id={props.id} disabled={props.disabled || props.count < 2}
      aria-label={t("Reorder {name}", { name: props.name })} title={t("Drag to reorder, or press the arrow keys")}
      onPointerDown={start} onKeyDown={keys}>
      <Icon name="drag_indicator" />
    </button>
  );
}
