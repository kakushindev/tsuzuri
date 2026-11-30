import { For, Show } from "solid-js";
import { t } from "../lib/i18n.ts";
import type { OptionDef } from "../catalogue/catalogue.ts";
import { Icon } from "./Icon.tsx";

let seq = 0;
export const uid = (p: string) => `${p}-${++seq}`;

export function TextField(props: { label: string; value: string | null | undefined; onInput: (v: string) => void; hint?: string; mono?: boolean;
  required?: boolean; placeholder?: string; error?: string; multiline?: boolean; type?: string; readonly?: boolean; class?: string; autofocus?: boolean }) {
  const id = uid("f");
  return (
    <div class={"field " + (props.class ?? "")}>
      <label class="field-label" for={id}>{props.label}<Show when={props.required}><span class="required" aria-hidden="true">*</span></Show></label>
      <Show when={props.multiline} fallback={
        <input id={id} class={"input input-compact" + (props.mono ? " mono" : "")} type={props.type ?? "text"} value={props.value ?? ""}
          placeholder={props.placeholder} required={props.required} readonly={props.readonly} autofocus={props.autofocus}
          aria-invalid={props.error ? "true" : undefined} aria-describedby={props.hint || props.error ? id + "-hint" : undefined}
          onInput={e => props.onInput(e.currentTarget.value)} />
      }>
        <textarea id={id} class={"input py-3 min-h-28" + (props.mono ? " mono" : "")} placeholder={props.placeholder} readonly={props.readonly}
          aria-invalid={props.error ? "true" : undefined} aria-describedby={props.hint || props.error ? id + "-hint" : undefined}
          onInput={e => props.onInput(e.currentTarget.value)}>{props.value ?? ""}</textarea>
      </Show>
      <Show when={props.error} fallback={<Show when={props.hint}><span id={id + "-hint"} class="field-hint">{props.hint}</span></Show>}>
        <span id={id + "-hint"} class="field-error"><Icon name="error" size={18} />{props.error}</span>
      </Show>
    </div>
  );
}

export function SelectField(props: { label: string; value: string | null | undefined; onChange: (v: string) => void;
  options: Array<{ value: string; text: string }>; hint?: string; class?: string; disabled?: boolean }) {
  const id = uid("s");
  return (
    <div class={"field " + (props.class ?? "")}>
      <label class="field-label" for={id}>{props.label}</label>
      <select id={id} class="input input-compact" disabled={props.disabled} onChange={e => props.onChange(e.currentTarget.value)}
        aria-describedby={props.hint ? id + "-hint" : undefined}>
        <For each={props.options}>{o => <option value={o.value} selected={(props.value ?? "") === o.value}>{o.text}</option>}</For>
      </select>
      <Show when={props.hint}><span id={id + "-hint"} class="field-hint">{props.hint}</span></Show>
    </div>
  );
}

export function Checkbox(props: { label: string; checked: boolean; onChange: (v: boolean) => void; hint?: string; disabled?: boolean }) {
  return (
    <label class="flex items-start gap-3 min-h-11 py-2 cursor-pointer">
      <input type="checkbox" class="size-5 mt-0.5 shrink-0" checked={props.checked} disabled={props.disabled} onChange={e => props.onChange(e.currentTarget.checked)} />
      <span><span class="text-fg-accent font-semibold">{props.label}</span>
        <Show when={props.hint}><span class="block field-hint">{props.hint}</span></Show></span>
    </label>
  );
}

/** JSON editor for objects and arrays; reports parse errors without losing input. */
export function JSONField(props: { label: string; value: unknown; onChange: (v: unknown, ok: boolean) => void; hint?: string; class?: string }) {
  const id = uid("j");
  let error = "";
  return (
    <div class={"field " + (props.class ?? "")}>
      <label class="field-label" for={id}>{props.label}</label>
      <textarea id={id} class="input mono py-3 min-h-28" spellcheck={false} aria-describedby={id + "-hint"}
        onInput={e => {
          const text = e.currentTarget.value.trim();
          try { props.onChange(text === "" ? null : JSON.parse(text), true); error = ""; e.currentTarget.removeAttribute("aria-invalid"); }
          catch { props.onChange(undefined, false); error = t("Not valid JSON yet."); e.currentTarget.setAttribute("aria-invalid", "true"); }
          const hint = document.getElementById(id + "-hint");
          if (hint) hint.textContent = error || props.hint || "";
        }}>{props.value === null || props.value === undefined ? "" : JSON.stringify(props.value, null, 2)}</textarea>
      <span id={id + "-hint"} class="field-hint" aria-live="polite">{props.hint ?? ""}</span>
    </div>
  );
}

type Choice = { text: string; value: string; color?: string; icon?: string };

/** Choices list editor for dropdowns, radios, checkboxes and labels. */
export function ChoicesField(props: { label: string; value: Choice[] | null | undefined; onChange: (v: Choice[]) => void }) {
  const list = () => props.value ?? [];
  const set = (i: number, patch: Partial<Choice>) => props.onChange(list().map((c, j) => (j === i ? { ...c, ...patch } : c)));
  return (
    <fieldset class="field border-0 p-0 m-0 md:col-span-2">
      <legend class="field-label mb-2">{props.label}</legend>
      <ul class="grid gap-2 m-0 p-0 list-none">
        <For each={list()}>
          {(c, i) => (
            <li class="grid grid-cols-[1fr_1fr_120px_44px] gap-2 items-center max-[600px]:grid-cols-1">
              <input class="input input-compact" aria-label={t("Text for choice {n}", { n: i() + 1 })} value={c.text} onInput={e => set(i(), { text: e.currentTarget.value })} />
              <input class="input input-compact mono" aria-label={t("Value for choice {n}", { n: i() + 1 })} value={c.value} onInput={e => set(i(), { value: e.currentTarget.value })} />
              <input class="input input-compact mono" aria-label={t("Color for choice {n}", { n: i() + 1 })} placeholder="#2F5BEA" value={c.color ?? ""}
                onInput={e => set(i(), { color: e.currentTarget.value || undefined })} />
              <button type="button" class="btn-icon" aria-label={t("Remove choice {n}", { n: i() + 1 })}
                onClick={() => props.onChange(list().filter((_, j) => j !== i()))}><Icon name="delete" /></button>
            </li>
          )}
        </For>
      </ul>
      <div><button type="button" class="btn btn-outline mt-2" onClick={() => props.onChange([...list(), { text: "", value: "" }])}>
        <Icon name="add" />{t("Add choice")}</button></div>
    </fieldset>
  );
}

/** Renders an interface's or display's options from its definition. */
export function OptionsForm(props: { defs: OptionDef[]; values: Record<string, unknown>; onChange: (v: Record<string, unknown>) => void }) {
  const set = (k: string, v: unknown) => props.onChange({ ...props.values, [k]: v });
  return (
    <Show when={props.defs.length > 0} fallback={<p class="text-fg-subdued m-0">{t("This has no options.")}</p>}>
      <div class="grid gap-x-8 gap-y-6 md:grid-cols-2">
        <For each={props.defs}>
          {d => {
            const cls = d.width === "half" ? "" : "md:col-span-2";
            const v = () => props.values[d.field];
            switch (d.type) {
              case "boolean":
                return <div class={cls}><Checkbox label={d.name()} hint={d.hint?.()} checked={v() === true} onChange={x => set(d.field, x)} /></div>;
              case "number":
                return <TextField class={cls} type="number" label={d.name()} value={v() === undefined || v() === null ? "" : String(v())}
                  onInput={x => set(d.field, x === "" ? null : Number(x))} />;
              case "select":
                return <SelectField class={cls} label={d.name()} hint={d.hint?.()} value={(v() as string) ?? ""} onChange={x => set(d.field, x)}
                  options={(d.choices ?? []).map(c => ({ value: c.value, text: c.text() }))} />;
              case "json":
                return <JSONField class={cls} label={d.name()} hint={d.hint?.()} value={v()} onChange={(x, ok) => { if (ok) set(d.field, x); }} />;
              case "choices":
                return <ChoicesField label={d.name()} value={v() as Choice[]} onChange={x => set(d.field, x)} />;
              case "text":
                return <TextField class={cls} multiline label={d.name()} value={(v() as string) ?? ""} hint={d.hint?.()} onInput={x => set(d.field, x || null)} />;
              case "code":
                return <TextField class={cls} multiline mono label={d.name()} value={(v() as string) ?? ""} hint={d.hint?.()} onInput={x => set(d.field, x || null)} />;
              case "multi": {
                const list = () => (Array.isArray(v()) ? (v() as string[]) : []);
                return (
                  <fieldset class={"field border-0 p-0 m-0 " + cls}>
                    <legend class="field-label mb-1">{d.name()}</legend>
                    <div class="flex flex-wrap gap-x-6">
                      <For each={d.choices ?? []}>{c => (
                        <Checkbox label={c.text()} checked={list().includes(c.value)}
                          onChange={on => set(d.field, on ? [...list(), c.value] : list().filter(x => x !== c.value))} />
                      )}</For>
                    </div>
                    <Show when={d.hint}><span class="field-hint">{d.hint!()}</span></Show>
                  </fieldset>
                );
              }
              default:
                return <TextField class={cls} mono={d.type === "icon" || d.type === "color"} label={d.name()} value={(v() as string) ?? ""}
                  hint={d.hint?.() ?? (d.type === "icon" ? t("A Material Symbols name, for example storefront.") : d.type === "color" ? t("Hex color, for example #2F5BEA.") : undefined)}
                  onInput={x => set(d.field, x || null)} />;
            }
          }}
        </For>
      </div>
    </Show>
  );
}
