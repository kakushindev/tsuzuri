import { createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Select } from "../components/Select.tsx";
import { Notice } from "../components/Notice.tsx";
import { SaveBar } from "../components/SaveBar.tsx";
import { toast } from "../components/Toast.tsx";
import { Section } from "../components/Section.tsx";
import { ApiError, patch } from "../lib/api.ts";
import { languages, t } from "../lib/i18n.ts";
import { project, state, updateMe, type Me } from "../lib/session.ts";
import { themes } from "../theme/theme.ts";
import { Tokens } from "./Tokens.tsx";

/** The user's own appearance, theme and language (overriding the project defaults). */
export function Account() {
  const me = () => { const s = state(); return s.kind === "ready" ? s.me : undefined; };
  const [status, setStatus] = createSignal<"idle" | "saving" | "saved" | string>("idle");
  type Pref = "appearance" | "theme_light" | "theme_dark" | "language";
  const [draft, setDraft] = createSignal<Partial<Record<Pref, string>>>({});
  const pref = (k: Pref) => draft()[k] ?? (me()?.[k] as string | null | undefined) ?? "";
  const setPref = (k: Pref) => (v: string) => setDraft(d => ({ ...d, [k]: v }));
  const orNull = (v: string) => (v === "" ? null : v);

  async function save() {
    if (!Object.keys(draft()).length) return;
    setStatus("saving");
    try {
      const fields = "id,email,first_name,last_name,avatar,appearance,theme_light,theme_dark,theme_light_overrides,theme_dark_overrides,language,role.name";
      const next = await patch<Me>(`/users/me?fields=${fields}`, {
        appearance: orNull(pref("appearance")), theme_light: orNull(pref("theme_light")),
        theme_dark: orNull(pref("theme_dark")), language: orNull(pref("language")),
      });
      updateMe(next);
      setDraft({});
      setStatus("saved");
      toast(t("Saved."));
    } catch (e) {
      setStatus(e instanceof ApiError ? e.message : String(e));
    }
  }

  const projectDefault = (v: string) => t("Project default ({value})", { value: v });

  return (
    <div class="settings wide">
    <Show when={me()}>
      {m => (
        <form id="page-form" class="settings" onSubmit={e => { e.preventDefault(); void save(); }}>
          <Show when={!["idle", "saving", "saved"].includes(status())}><Notice kind="danger" live>{status()}</Notice></Show>
          <Section id="u-prefs" title={t("Preferences")} hint={t("These preferences apply to your account only and override the project defaults.")}>
          <div class="form-grid">
            <div class="field">
              <label class="field-label" for="u-appearance">{t("Appearance")}</label>
              <Select id="u-appearance" value={pref("appearance")} onChange={setPref("appearance")} options={[{ value: "", text: projectDefault(project()?.default_appearance ?? "auto") }, { value: "auto", text: t("Match system") }, { value: "light", text: t("Light") }, { value: "dark", text: t("Dark") }]} />
            </div>
            <div class="field">
              <label class="field-label" for="u-language">{t("Language")}</label>
              <Select id="u-language" value={pref("language")} onChange={setPref("language")} options={[{ value: "", text: projectDefault(project()?.default_language ?? "en-US") }, ...languages.map(l => ({ value: l.code, text: l.label }))]} />
            </div>
            <div class="field">
              <label class="field-label" for="u-light">{t("Light theme")}</label>
              <Select id="u-light" value={pref("theme_light")} onChange={setPref("theme_light")} options={[{ value: "", text: projectDefault(project()?.default_theme_light ?? "tsuzuri-light") }, ...themes.light.map(th => ({ value: th.id, text: th.label }))]} />
            </div>
            <div class="field">
              <label class="field-label" for="u-dark">{t("Dark theme")}</label>
              <Select id="u-dark" value={pref("theme_dark")} onChange={setPref("theme_dark")} options={[{ value: "", text: projectDefault(project()?.default_theme_dark ?? "tsuzuri-dark") }, ...themes.dark.map(th => ({ value: th.id, text: th.label }))]} />
            </div>
          </div>
          </Section>
          <SaveBar dirty={Object.keys(draft()).length > 0} saving={status() === "saving"} />
        </form>
      )}
    </Show>
    <Tokens />
    </div>
  );
}
