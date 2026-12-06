// The Save row under a settings form, and a field that shows a value to copy.
import { createSignal, Show } from "solid-js";
import { t } from "../lib/i18n.ts";
import { HeaderActions } from "./HeaderActions.tsx";
import { Icon } from "./Icon.tsx";
import { toast } from "./Toast.tsx";

/** The id every page form carries, so the header's Save can submit it. */
export const PAGE_FORM = "page-form";

/** Save sits in the header, as on an item: quiet until something changed, then the primary action. */
export function SaveBar(props: { dirty: boolean; saving?: boolean }) {
  return (
    <HeaderActions>
      <button type="submit" form={PAGE_FORM} class={"btn btn-round btn-labelled " + (props.dirty ? "btn-primary" : "btn-secondary")}
        aria-label={t("Save")} title={props.dirty ? t("Save") : t("No changes to save")}
        aria-disabled={props.saving || !props.dirty ? "true" : undefined}>
        <Icon name={props.saving ? "hourglass_empty" : "check"} /><span class="btn-label">{props.saving ? t("Saving…") : t("Save")}</span>
      </button>
    </HeaderActions>
  );
}

/** Tracks whether a form was edited: spread `on` onto the form, call `reset` after a save. */
export function useDirty() {
  const [dirty, setDirty] = createSignal(false);
  const touch = () => setDirty(true);
  return { dirty, touch, reset: () => setDirty(false), on: { onInput: touch, onChange: touch } };
}

/** A read-only value (URL, command, snippet) with a copy button. */
export function CopyField(props: { label: string; value: string; id: string; multiline?: boolean; hint?: string }) {
  const [copied, setCopied] = createSignal(false);
  let timer: number | undefined;
  const copy = () => {
    void navigator.clipboard?.writeText(props.value).then(() => {
      setCopied(true); toast(t("Copied."));
      window.clearTimeout(timer); timer = window.setTimeout(() => setCopied(false), 2000);
    });
  };
  return (
    <div class="field min-w-0">
      <label class="field-label" for={props.id}>{props.label}</label>
      <div class="copy-field" data-multiline={props.multiline ? "" : undefined}>
        <Show when={props.multiline} fallback={<input id={props.id} class="input mono" readonly value={props.value} onFocus={e => e.currentTarget.select()} />}>
          <pre id={props.id} tabindex="0"><code>{props.value}</code></pre>
        </Show>
        <button type="button" class="btn-icon" aria-label={t("Copy {name}", { name: props.label })} title={t("Copy")} onClick={copy}>
          <Icon name={copied() ? "check" : "content_copy"} />
        </button>
      </div>
      <Show when={props.hint}><span class="field-hint">{props.hint}</span></Show>
    </div>
  );
}
