// A page's actions live in the header, at its end, on every page: Save for a
// form, Create for a list. The shell renders the slot; a page fills it with
// <HeaderActions>, so the flow matches the content pages.
import { createSignal, Show } from "solid-js";
import { Portal } from "@solidjs/web";
import type { JSX } from "@solidjs/web";

const [mount, setMount] = createSignal<HTMLElement | undefined>();

/** Rendered once by the shell, inside the header's actions. */
export function HeaderSlot() {
  return <span class="header-slot" ref={el => { setMount(el); }} />;
}

/** Buttons for the header. Secondary actions first, the main one last. */
export function HeaderActions(props: { children: JSX.Element }) {
  return <Show when={mount()}>{m => <Portal mount={m()}>{props.children}</Portal>}</Show>;
}
