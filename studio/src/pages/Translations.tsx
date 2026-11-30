import { createSignal, For, onSettled, Show } from "solid-js";
import { Drawer } from "../components/Drawer.tsx";
import { Icon } from "../components/Icon.tsx";
import { SelectField, TextField } from "../components/Inputs.tsx";
import { EmptyState, Notice } from "../components/Notice.tsx";
import { ApiError, get, request } from "../lib/api.ts";
import { languages, t } from "../lib/i18n.ts";
import { loadTranslations } from "../lib/session.ts";

type Row = { id: string; key: string; language: string; value: string };
const errorText = (e: unknown) => (e instanceof ApiError ? e.message : e instanceof Error ? e.message : String(e));

/** Custom translation strings (L10N-1..4): `$t:key` in labels, notes and
 *  choices resolves here for the user's language. */
export function Translations() {
  const [rows, setRows] = createSignal<Row[] | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  const [editing, setEditing] = createSignal<Row | "new" | undefined>();

  async function load() {
    try { setRows(await get<Row[]>("/translations", { sort: "key,language", limit: 5000 })); } catch (e) { setError(errorText(e)); }
  }
  onSettled(() => { void load(); });

  return (
    <div class="grid gap-6 max-w-[1000px]">
      <p class="m-0 text-fg-subdued">{t("Use $t:key in collection and field names, notes, choices and validation messages; the studio shows the value for each user's language.")}</p>
      <div><button type="button" class="btn btn-primary" onClick={() => setEditing("new")}><Icon name="add" />{t("Add translation")}</button></div>
      <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
      <Show when={rows()} fallback={<p aria-busy="true">{t("Loading…")}</p>}>
        <Show when={rows()!.length} fallback={<EmptyState icon="translate" title={t("No translations yet")} />}>
          <div class="overflow-x-auto card">
            <table class="w-full border-collapse">
              <caption class="sr-only">{t("Translations")}</caption>
              <thead><tr class="border-b border-line">
                <th scope="col" class="text-start p-3 text-fg-accent">{t("Key")}</th>
                <th scope="col" class="text-start p-3 text-fg-accent">{t("Language")}</th>
                <th scope="col" class="text-start p-3 text-fg-accent">{t("Value")}</th>
                <th scope="col" class="p-3"><span class="sr-only">{t("Actions")}</span></th>
              </tr></thead>
              <tbody>
                <For each={rows()}>
                  {r => (
                    <tr class="border-b border-line-subdued">
                      <td class="p-3"><code>{r.key}</code></td>
                      <td class="p-3">{r.language}</td>
                      <td class="p-3">{r.value}</td>
                      <td class="p-1 text-end whitespace-nowrap">
                        <button type="button" class="btn-icon" aria-label={t("Edit {key} ({language})", { key: r.key, language: r.language })} onClick={() => setEditing(r)}><Icon name="edit" /></button>
                        <button type="button" class="btn-icon" aria-label={t("Delete {key} ({language})", { key: r.key, language: r.language })}
                          onClick={() => void request(`/translations/${r.id}`, { method: "DELETE" }).then(() => { void load(); void loadTranslations(); }, e => setError(errorText(e)))}><Icon name="delete" /></button>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
        </Show>
      </Show>
      <Show when={editing()} keyed>
        {row => <Editor row={row === "new" ? undefined : row} onClose={() => setEditing(undefined)} onSaved={() => { setEditing(undefined); void load(); void loadTranslations(); }} />}
      </Show>
    </div>
  );
}

function Editor(props: { row?: Row; onClose: () => void; onSaved: () => void }) {
  const [key, setKey] = createSignal(props.row?.key ?? "");
  const [language, setLanguage] = createSignal(props.row?.language ?? "id-ID");
  const [value, setValue] = createSignal(props.row?.value ?? "");
  const [error, setError] = createSignal<string | undefined>();
  async function save() {
    try {
      const body = { key: key().trim(), language: language(), value: value() };
      if (props.row) await request(`/translations/${props.row.id}`, { method: "PATCH", body });
      else await request("/translations", { method: "POST", body });
      props.onSaved();
    } catch (e) {
      setError(errorText(e));
    }
  }
  return (
    <Drawer open onOpenChange={o => { if (!o) props.onClose(); }} title={props.row ? props.row.key : t("Add translation")} crumb={t("Translations")}
      onConfirm={() => void save()} width="min(560px, 100vw)">
      <div class="grid gap-6">
        <Show when={error()}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
        <TextField label={t("Key")} mono required value={key()} onInput={setKey} autofocus hint={t("Letters, digits, dots, dashes and underscores.")} />
        <SelectField label={t("Language")} value={language()} onChange={setLanguage} options={languages.map(l => ({ value: l.code, text: l.label }))} />
        <TextField label={t("Value")} required multiline value={value()} onInput={setValue} />
      </div>
    </Drawer>
  );
}
