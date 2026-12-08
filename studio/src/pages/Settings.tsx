import { createMemo, createSignal, For, onCleanup, onSettled, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Select } from "../components/Select.tsx";
import { Notice, Loading } from "../components/Notice.tsx";
import { SaveBar, useDirty } from "../components/SaveBar.tsx";
import { Section } from "../components/Section.tsx";
import { toast } from "../components/Toast.tsx";
import { ApiError, get, patch } from "../lib/api.ts";
import { t } from "../lib/i18n.ts";
import { BASE, location } from "../lib/router.ts";
import { refreshTheme, state, updateProject, type Project } from "../lib/session.ts";
import { contrast, darkSurfaces, guard, lightSurfaces, parseHex } from "../theme/contrast.ts";
import { checkOverrides, themes } from "../theme/theme.ts";

const pages = [
  { id: "project", icon: "tune", label: () => t("Project"), about: () => t("The name, address and defaults everyone in this project shares.") },
  { id: "appearance", icon: "palette", label: () => t("Appearance"), about: () => t("Colours, theme and branding for the studio and its public pages.") },
  { id: "data-model", icon: "database", label: () => t("Schema"), about: () => t("Collections, their fields and how they relate to each other.") },
  { id: "policies", icon: "admin_panel_settings", label: () => t("Access policies"), about: () => t("Who can read and change what. Policies hold permissions; roles group users.") },
  { id: "translations", icon: "translate", label: () => t("Translations"), about: () => t("Use $t:key in collection and field names, notes, choices and validation messages; the studio shows the value for each user's language.") },
  { id: "integrations", icon: "hub", label: () => t("Integrations"), about: () => t("Connect apps, sites and tools to this project's data.") },
  { id: "flows", icon: "bolt", label: () => t("Automations"), about: () => t("Automations run operations when something happens: an item changes, a URL is called, a schedule fires or someone presses a button.") },
  { id: "ai", icon: "auto_awesome", label: () => t("AI"), about: () => t("Providers, the assistant and what content may be sent to them.") },
  { id: "mcp", icon: "smart_toy", label: () => t("MCP"), about: () => t("MCP lets AI assistants such as Claude, ChatGPT and IDE agents work in this workspace as the user who connects them, with exactly that user's permissions. Every call is logged.") },
  { id: "activity", icon: "history", label: () => t("Activity"), about: () => t("Every change made in this project, who made it and when.") },
  { id: "logs", icon: "terminal", label: () => t("System logs"), about: () => t("Request logs show route templates, status and timing. Paths, query strings, tokens and content are never logged.") },
];

export function settingsTitle(page: string): string {
  return pages.find(p => p.id === page)?.label() ?? t("Settings");
}

/** One line under the header saying what the page is for. */
export function settingsAbout(page: string): string | undefined {
  return pages.find(p => p.id === page)?.about();
}

export function SettingsNav() {
  return (
    <ul class="nav-list">
      <For each={pages}>
        {p => (
          <li>
            <a class="nav-item" href={`${BASE}/settings/${p.id}`}
              aria-current={location().split("?")[0].startsWith(`${BASE}/settings/${p.id}`) ? "page" : undefined}>
              <Icon name={p.icon} /><span class="label">{p.label()}</span>
            </a>
          </li>
        )}
      </For>
    </ul>
  );
}

type Status = { kind: "idle" } | { kind: "saving" } | { kind: "saved" } | { kind: "error"; message: string };

function useSettings() {
  const [settings, setSettings] = createSignal<Project | undefined>();
  const [error, setError] = createSignal<string | undefined>();
  onSettled(() => { get<Project>("/settings").then(setSettings, (e: Error) => setError(e.message)); });
  return { settings, setSettings, error };
}

const isAdmin = () => { const s = state(); return s.kind === "ready" && s.access.admin; };

export function ProjectSettings() {
  const { settings, setSettings, error } = useSettings();
  const [status, setStatus] = createSignal<Status>({ kind: "idle" });
  let name!: HTMLInputElement, descriptor!: HTMLInputElement, url!: HTMLInputElement, note!: HTMLTextAreaElement, powered!: HTMLInputElement, collab!: HTMLInputElement;

  const form = useDirty();
  async function save() {
    if (!form.dirty()) return;
    setStatus({ kind: "saving" });
    try {
      const next = await patch<Project>("/settings", {
        project_name: name.value, project_descriptor: descriptor.value || null, project_url: url.value || null,
        public_note: note.value || null, powered_by: powered.checked, collaborative_editing: collab.checked,
      });
      setSettings(next);
      updateProject(next);
      setStatus({ kind: "saved" }); form.reset(); toast(t("Saved."));
    } catch (e) {
      setStatus({ kind: "error", message: e instanceof ApiError ? e.message : String(e) });
    }
  }

  return (
    <Show when={settings()} fallback={<Show when={error()} fallback={<Loading kind="form" />}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>}>
      {s => (
        <form id="page-form" class="settings" {...form.on} onSubmit={e => { e.preventDefault(); void save(); }}>
          <Show when={!isAdmin()}><Notice>{t("Only administrators can change project settings.")}</Notice></Show>
          <Show when={status().kind === "error" ? (status() as { message: string }).message : undefined}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>
          <Section id="s-identity" title={t("Identity")} hint={t("How this project is named in the studio and on its public pages.")}>
          <div class="form-grid">
            <div class="field">
              <label class="field-label" for="s-name">{t("Project name")}<span class="required" aria-hidden="true">*</span></label>
              <input ref={name} id="s-name" class="input" required value={s().project_name} readonly={!isAdmin()} />
            </div>
            <div class="field">
              <label class="field-label" for="s-desc">{t("Project descriptor")}</label>
              <input ref={descriptor} id="s-desc" class="input" value={s().project_descriptor ?? ""} readonly={!isAdmin()} />
            </div>
            <div class="field md:col-span-2">
              <label class="field-label" for="s-url">{t("Project URL")}</label>
              <input ref={url} id="s-url" class="input" type="url" value={s().project_url ?? ""} readonly={!isAdmin()} />
            </div>
          </div>
          </Section>
          <Section id="s-signin" title={t("Sign-in page")} hint={t("What people see before they sign in.")}>
            <div class="field">
              <label class="field-label" for="s-note">{t("Public note")}</label>
              <textarea ref={note} id="s-note" class="input py-3 min-h-28" aria-describedby="s-note-hint" readonly={!isAdmin()}>{s().public_note ?? ""}</textarea>
              <span id="s-note-hint" class="field-hint">{t("Shown on the sign-in page.")}</span>
            </div>
            <label class="check-row">
              <input ref={powered} type="checkbox" checked={s().powered_by} disabled={!isAdmin()} />
              <span>{t("Show “Powered by Tsuzuri” on the sign-in page")}</span>
            </label>
          </Section>
          <Section id="s-collab" title={t("Editing together")}>
            <label class="check-row">
              <input ref={collab} type="checkbox" checked={s().collaborative_editing} disabled={!isAdmin()} aria-describedby="s-collab-hint" />
              <span>{t("Collaborative editing")}
                <span id="s-collab-hint" class="field-hint">{t("Shows who else has an item open, softly locks fields others are editing, and refreshes forms when someone saves.")}</span>
              </span>
            </label>
          </Section>
          <Show when={isAdmin()}><SaveBar dirty={form.dirty()} saving={status().kind === "saving"} /></Show>
        </form>
      )}
    </Show>
  );
}

function Swatch(props: { color: string; label: string; textOn?: string }) {
  return (
    <div class="flex items-center gap-3">
      <span class="size-10 rounded-[var(--theme--border-radius)] border border-line grid place-items-center font-semibold"
        style={{ background: props.color, color: props.textOn }} aria-hidden="true">{props.textOn ? "Aa" : ""}</span>
      <div>
        <div class="text-fg-accent font-semibold">{props.label}</div>
        <code class="text-fg-subdued">{props.color}</code>
      </div>
    </div>
  );
}

function parseOverrides(text: string): Record<string, unknown> | null | undefined {
  if (text.trim() === "") return null;
  try {
    const v = JSON.parse(text);
    return v && typeof v === "object" && !Array.isArray(v) ? v : undefined;
  } catch { return undefined; }
}

export function AppearanceSettings() {
  const { settings, setSettings, error } = useSettings();
  const [status, setStatus] = createSignal<Status>({ kind: "idle" });
  const [color, setColor] = createSignal<string | undefined>();
  const [guardOn, setGuardOn] = createSignal<boolean | undefined>();
  const [confirmOff, setConfirmOff] = createSignal(false);
  const [lightText, setLightText] = createSignal<string | undefined>();
  const [darkText, setDarkText] = createSignal<string | undefined>();
  let css!: HTMLTextAreaElement;
  type Pick = "default_appearance" | "default_theme_light" | "default_theme_dark";
  const [picks, setPicks] = createSignal<Partial<Record<Pick, string>>>({});
  const pick = (k: Pick) => picks()[k] ?? settings()?.[k] ?? "";
  const setPick = (k: Pick) => (v: string) => setPicks(p => ({ ...p, [k]: v }));

  const current = () => color() ?? settings()?.project_color ?? "#2F5BEA";
  const valid = () => parseHex(current()) !== undefined;
  const guarding = () => guardOn() ?? settings()?.contrast_guard ?? true;
  const light = createMemo(() => guard(valid() ? current() : "#2F5BEA", lightSurfaces));
  const dark = createMemo(() => guard(valid() ? current() : "#2F5BEA", darkSurfaces, true));
  const failing = createMemo(() => [...light().adjusted, ...dark().adjusted]);
  const lightOverrides = () => parseOverrides(lightText() ?? JSON.stringify(settings()?.theme_light_overrides ?? {}, null, 2));
  const darkOverrides = () => parseOverrides(darkText() ?? JSON.stringify(settings()?.theme_dark_overrides ?? {}, null, 2));
  const rejected = createMemo(() => [
    ...checkOverrides(lightOverrides() ?? {}, false, guarding()).rejected,
    ...checkOverrides(darkOverrides() ?? {}, true, guarding()).rejected,
  ]);

  // Live preview: the studio itself shows the chosen color until saved or left.
  onCleanup(() => refreshTheme());
  const preview = (c: string) => { setColor(c); if (parseHex(c)) refreshTheme({ project_color: c }); };

  const form = useDirty();
  const dirty = () => form.dirty() || color() !== undefined || guardOn() !== undefined || lightText() !== undefined || darkText() !== undefined || Object.keys(picks()).length > 0;
  async function save() {
    if (!dirty()) return;
    if (!valid()) { setStatus({ kind: "error", message: t("Project color must be a hex color like #2F5BEA.") }); return; }
    const lo = lightOverrides(), dov = darkOverrides();
    if (lo === undefined || dov === undefined) { setStatus({ kind: "error", message: t("Overrides must be a JSON object.") }); return; }
    if (!guarding() && settings()?.contrast_guard && !confirmOff()) {
      setStatus({ kind: "error", message: t("Confirm that you want to turn the contrast guard off.") });
      return;
    }
    setStatus({ kind: "saving" });
    try {
      const next = await patch<Project>("/settings", {
        project_color: current().toUpperCase(), default_appearance: pick("default_appearance"), default_theme_light: pick("default_theme_light"),
        default_theme_dark: pick("default_theme_dark"), contrast_guard: guarding(), theme_light_overrides: lo, theme_dark_overrides: dov,
        custom_css: css.value || null,
      });
      setSettings(next);
      updateProject(next);
      setColor(undefined); setPicks({}); setLightText(undefined); setDarkText(undefined); setGuardOn(undefined); setConfirmOff(false);
      setStatus({ kind: "saved" }); form.reset(); toast(t("Saved."));
    } catch (e) {
      setStatus({ kind: "error", message: e instanceof ApiError ? e.message : String(e) });
    }
  }

  const roleLabel = (r: string) => r === "fill" ? t("Button fill") : r === "text" ? t("Text and links") : t("Focus ring");

  return (
    <Show when={settings()} fallback={<Show when={error()} fallback={<Loading kind="form" />}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>}>
      {s => (
        <form id="page-form" class="settings" {...form.on} onSubmit={e => { e.preventDefault(); void save(); }}>
          <Show when={!isAdmin()}><Notice>{t("Only administrators can change project settings.")}</Notice></Show>
          <Show when={status().kind === "error" ? (status() as { message: string }).message : undefined}>{m => <Notice kind="danger" live>{m()}</Notice>}</Show>

          <Section id="a-brand" title={t("Brand and defaults")} hint={t("The project colour and the theme people get until they choose their own.")}>
          <div class="form-grid">
            <div class="field">
              <label class="field-label" for="a-color">{t("Project color")}</label>
              <div class="flex gap-3">
                <input type="color" class="h-10 w-10 shrink-0 rounded-[var(--theme--border-radius)] border border-line-accent p-1 bg-bg cursor-pointer"
                  value={valid() ? current() : "#2F5BEA"} aria-label={t("Pick the project color")} disabled={!isAdmin()}
                  onInput={e => preview(e.currentTarget.value.toUpperCase())} />
                <input id="a-color" class="input mono" value={current()} aria-describedby="a-color-hint" aria-invalid={valid() ? undefined : "true"}
                  readonly={!isAdmin()} onInput={e => preview(e.currentTarget.value.trim())} />
              </div>
              <span id="a-color-hint" class="field-hint">{t("Hex color, for example #2F5BEA.")}</span>
            </div>
            <div class="field">
              <label class="field-label" for="a-appearance">{t("Default appearance")}</label>
              <Select id="a-appearance" value={pick("default_appearance")} onChange={setPick("default_appearance")} disabled={!isAdmin()} options={[{ value: "auto", text: t("Match system") }, { value: "light", text: t("Light") }, { value: "dark", text: t("Dark") }]} />
            </div>
            <div class="field">
              <label class="field-label" for="a-light">{t("Light theme")}</label>
              <Select id="a-light" value={pick("default_theme_light")} onChange={setPick("default_theme_light")} disabled={!isAdmin()} options={themes.light.map(th => ({ value: th.id, text: th.label }))} />
            </div>
            <div class="field">
              <label class="field-label" for="a-dark">{t("Dark theme")}</label>
              <Select id="a-dark" value={pick("default_theme_dark")} onChange={setPick("default_theme_dark")} disabled={!isAdmin()} options={themes.dark.map(th => ({ value: th.id, text: th.label }))} />
            </div>
          </div>
          </Section>

          <Section id="a-preview" title={t("Preview")} hint={t("How buttons and links look on light and dark surfaces.")}>
            <div class="grid gap-4 md:grid-cols-2">
              <For each={[{ g: light(), bg: "#FFFFFF", name: t("Light") }, { g: dark(), bg: "#111114", name: t("Dark") }]}>
                {p => (
                  <div class="card p-4 grid gap-4" style={{ background: p.bg }}>
                    <div class="flex gap-3 items-center">
                      <span class="px-4 h-11 inline-flex items-center rounded-[var(--theme--border-radius)] font-semibold"
                        style={{ background: guarding() ? p.g.fill : p.g.brand, color: p.bg === "#FFFFFF" ? "#FFFFFF" : "#111114" }}>{t("Button")}</span>
                      <span class="font-semibold underline" style={{ color: guarding() ? p.g.text : p.g.brand }}>{t("Link text")}</span>
                    </div>
                    <span class="text-xs" style={{ color: p.bg === "#FFFFFF" ? "#5F6E84" : "#8593A8" }}>{p.name}</span>
                  </div>
                )}
              </For>
            </div>
            <Show when={failing().length > 0} fallback={<Notice kind="success">{t("No adjustments needed: every pair passes.")}</Notice>}>
              <div class="grid gap-3">
                <h3 class="text-sm font-semibold">{guarding() ? t("Adjusted for contrast") : t("Turning the guard off keeps these failing pairs:")}</h3>
                <ul class="grid gap-3 m-0 p-0 list-none">
                  <For each={failing()}>
                    {a => (
                      <li class="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-3">
                        <Swatch color={a.from} label={roleLabel(a.role)} />
                        <Icon name="arrow_forward" />
                        <Swatch color={a.to} label={t("{ratio}:1 against {surface}", { ratio: contrast(a.to, a.against).toFixed(2), surface: a.against })} />
                      </li>
                    )}
                  </For>
                </ul>
              </div>
            </Show>
            <label class="check-row">
              <input type="checkbox" checked={guarding()} disabled={!isAdmin()} onChange={e => setGuardOn(e.currentTarget.checked)} />
              <span>{t("Contrast guard")}<span class="field-hint">{t("Adjust shades so text and buttons stay readable (recommended)")}</span></span>
            </label>
            <Show when={!guarding() && s().contrast_guard}>
              <Notice kind="warning">
                <label class="check-row">
                  <input type="checkbox" checked={confirmOff()} onChange={e => setConfirmOff(e.currentTarget.checked)} />
                  <span>{t("I understand: turn the contrast guard off")}</span>
                </label>
              </Notice>
            </Show>
          </Section>

          <Section id="a-advanced" title={t("Advanced")} hint={t("Token overrides and custom CSS, for when the theme isn't enough.")}>
          <div class="form-grid">
            <div class="field">
              <label class="field-label" for="a-lo">{t("Theme overrides (light)")}</label>
              <textarea id="a-lo" class="input mono py-3 min-h-36" aria-describedby="a-o-hint" readonly={!isAdmin()}
                onInput={e => setLightText(e.currentTarget.value)}>{JSON.stringify(s().theme_light_overrides ?? {}, null, 2)}</textarea>
            </div>
            <div class="field">
              <label class="field-label" for="a-do">{t("Theme overrides (dark)")}</label>
              <textarea id="a-do" class="input mono py-3 min-h-36" aria-describedby="a-o-hint" readonly={!isAdmin()}
                onInput={e => setDarkText(e.currentTarget.value)}>{JSON.stringify(s().theme_dark_overrides ?? {}, null, 2)}</textarea>
            </div>
            <span id="a-o-hint" class="field-hint md:col-span-2">{t("JSON object of --theme--* tokens, for example {example}.", { example: '{"--theme--border-radius": "4px"}' })}</span>
            <Show when={lightOverrides() === undefined || darkOverrides() === undefined}>
              <div class="md:col-span-2"><Notice kind="danger">{t("Overrides must be a JSON object.")}</Notice></div>
            </Show>
            <Show when={rejected().length > 0}>
              <div class="md:col-span-2">
                <Notice kind="warning">
                  {t("Not applied:")}
                  <ul class="m-0 ps-5"><For each={rejected()}>{r => <li><code>{r.token}</code>: {r.reason}</li>}</For></ul>
                </Notice>
              </div>
            </Show>
            <div class="field md:col-span-2">
              <label class="field-label" for="a-css">{t("Custom CSS")}</label>
              <textarea ref={css} id="a-css" class="input mono py-3 min-h-36" aria-describedby="a-css-hint" readonly={!isAdmin()}>{s().custom_css ?? ""}</textarea>
              <span id="a-css-hint" class="field-hint">{t("Applied to the studio for everyone. Selectors aren't checked for contrast: review accessibility yourself.")}</span>
            </div>
          </div>
          </Section>
          <Show when={isAdmin()}><SaveBar dirty={dirty()} saving={status().kind === "saving"} /></Show>
        </form>
      )}
    </Show>
  );
}
