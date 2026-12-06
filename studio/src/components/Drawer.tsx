import { Dialog } from "@kobalte/core/dialog";
import type { JSX } from "@solidjs/web";
import { Show } from "solid-js";
import { t } from "../lib/i18n.ts";
import { Icon } from "./Icon.tsx";

/** A right-hand drawer (BRAND.md §7): focus trapped, Esc closes one level,
 *  focus returns to the opener. The confirm button submits the form. */
export function Drawer(props: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  crumb?: string;
  icon?: string;
  onConfirm?: () => void;
  confirmLabel?: string;
  busy?: boolean;
  width?: string;
  children: JSX.Element;
}) {
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="drawer" style={{ width: props.width ?? "min(856px, 100vw)" }}>
          <form class="flex flex-col h-full" onSubmit={e => { e.preventDefault(); props.onConfirm?.(); }}>
            <div class="header">
              <Dialog.CloseButton class="btn-icon" aria-label={t("Close")}><Icon name="close" /></Dialog.CloseButton>
              <div class="header-titles">
                <Show when={props.crumb}>{c => <div class="header-crumb">{c()}</div>}</Show>
                <Dialog.Title class="header-title">{props.title}</Dialog.Title>
              </div>
              <Show when={props.onConfirm}>
                <button type="submit" class="btn btn-primary btn-round btn-labelled" aria-label={props.confirmLabel ?? t("Save")}
                  aria-disabled={props.busy ? "true" : undefined}>
                  <Icon name={props.busy ? "hourglass_empty" : "check"} /><span class="btn-label">{props.confirmLabel ?? t("Save")}</span>
                </button>
              </Show>
            </div>
            <div class="flex-1 overflow-auto p-6 max-[600px]:p-4">{props.children}</div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}

/** Destructive confirmation (BRAND.md §7 modals). */
export function Confirm(props: { open: boolean; onOpenChange: (o: boolean) => void; title: string; body: string; action: string; onConfirm: () => void; typed?: string }) {
  let input: HTMLInputElement | undefined;
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay class="scrim" />
        <Dialog.Content class="card dialog fixed z-50 top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2 w-[min(480px,calc(100vw-32px))] p-6 grid gap-4"
          style={{ "box-shadow": "var(--theme--popover--menu--box-shadow)" }}>
          <Dialog.Title class="text-base font-semibold">{props.title}</Dialog.Title>
          <Dialog.Description class="m-0">{props.body}</Dialog.Description>
          <Show when={props.typed}>
            {typed => (
              <div class="field">
                <label class="field-label" for="confirm-typed">{t("Type {name} to confirm", { name: typed() })}</label>
                <input ref={input} id="confirm-typed" class="input input-compact mono" autocomplete="off" />
              </div>
            )}
          </Show>
          <div class="flex gap-3 justify-end">
            <Dialog.CloseButton class="btn btn-secondary">{t("Cancel")}</Dialog.CloseButton>
            <button type="button" class="btn btn-danger" onClick={() => {
              if (props.typed && input?.value !== props.typed) { input?.focus(); input?.setAttribute("aria-invalid", "true"); return; }
              props.onConfirm();
            }}>{props.action}</button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}
