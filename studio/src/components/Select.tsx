// A select drawn by the studio instead of the browser: a button that shows
// the chosen option and opens a listbox. Kobalte supplies the keyboard,
// typeahead and positioning. The chosen text is rendered by hand (not
// Select.Value) so a <label for> or aria-label names the trigger on its own.
import { Select as K } from "@kobalte/core/select";
import { createMemo, Show } from "solid-js";
import { t } from "../lib/i18n.ts";
import { Icon } from "./Icon.tsx";
import { uid } from "./Inputs.tsx";

export type SelectOption = { value: string; text: string; disabled?: boolean };

// Kobalte keys can't be empty strings, so "" travels under a stand-in.
const EMPTY = "\u0000";
const key = (v: string) => (v === "" ? EMPTY : v);

export function Select(props: {
  value: string | null | undefined;
  options: SelectOption[];
  onChange: (value: string) => void;
  id?: string;
  "aria-label"?: string;
  "aria-labelledby"?: string;
  "aria-describedby"?: string;
  "aria-invalid"?: "true";
  disabled?: boolean;
  compact?: boolean;
  class?: string;
  placeholder?: string;
}) {
  // Callers often build the options inline; keep the same list while its
  // content is the same, so an open listbox isn't rebuilt under the pointer.
  type Item = SelectOption & { key: string };
  const items = createMemo<Item[]>(() => props.options.map(o => ({ ...o, key: key(o.value) })), {
    equals: (a: Item[], b: Item[]) => a.length === b.length && a.every((o, i) => o.key === b[i]!.key && o.text === b[i]!.text && o.disabled === b[i]!.disabled),
  });
  const chosen = createMemo(() => items().find(o => o.value === (props.value ?? "")) ?? null);
  const triggerId = createMemo(() => props.id ?? undefined);
  // An aria-label goes through a hidden element: given aria-label alone,
  // Kobalte points the trigger's aria-labelledby at itself, which names it
  // by its text (the chosen option) instead.
  const labelId = uid("sl");
  const labelledBy = () => props["aria-labelledby"] ?? (props["aria-label"] ? labelId : undefined);
  let trigger!: HTMLButtonElement;
  return (
    <K<SelectOption & { key: string }>
      options={items()} optionValue="key" optionTextValue="text" optionDisabled="disabled"
      value={chosen()} onChange={o => { if (o && o.value !== (props.value ?? "")) props.onChange(o.value); }}
      disallowEmptySelection disabled={props.disabled} gutter={6} sameWidth placement="bottom-start"
      itemComponent={p => (
        <K.Item item={p.item} class="menu-item select-item" data-value={p.item.rawValue.value}>
          <K.ItemLabel class="label">{p.item.rawValue.text}</K.ItemLabel>
          <K.ItemIndicator class="select-check"><Icon name="check" /></K.ItemIndicator>
        </K.Item>
      )}>
      <K.Trigger ref={trigger} id={triggerId()} class={"input select-trigger" + (props.compact ? " input-compact" : "") + (props.class ? " " + props.class : "")}
        aria-labelledby={labelledBy()} aria-describedby={props["aria-describedby"]} aria-invalid={props["aria-invalid"]} data-value={props.value ?? ""}>
        <span class={"label" + (chosen() ? "" : " select-placeholder")}>{chosen()?.text ?? props.placeholder ?? t("Choose an option")}</span>
        <Icon name="expand_more" class="select-chevron" />
      </K.Trigger>
      <Show when={props["aria-label"] && !props["aria-labelledby"]}><span id={labelId} hidden>{props["aria-label"]}</span></Show>
      <K.Portal>
        {/* Opened from a drawer, the listbox must not be hidden as "outside" it. */}
        <K.Content class="popover select-content" data-kb-top-layer="">
          <K.Listbox class="select-listbox" aria-labelledby={labelledBy() ?? trigger?.id} />
        </K.Content>
      </K.Portal>
    </K>
  );
}
