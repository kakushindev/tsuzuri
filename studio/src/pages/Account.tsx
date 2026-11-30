import { createSignal, For, Show } from "solid-js";
import { Icon } from "../components/Icon.tsx";
import { Notice } from "../components/Notice.tsx";
import { ApiError, patch } from "../lib/api.ts";
import { languages, t } from "../lib/i18n.ts";
import { project, state, updateMe, type Me } from "../lib/session.ts";
import { themes } from "../theme/theme.ts";
import { Tokens } from "./Tokens.tsx";

/** The user's own appearance, theme and language (overriding the project defaults). */
export function Account() {
  const me = () => { const s = state(); return s.kind === "ready" ? s.me : undefined; };
  const [status, setStatus] = createSignal<"idle" | "saving" | "saved" | string>("idle");
  let appearance!: HTMLSelectElement, themeLight!: HTMLSelectElement, themeDark!: HTMLSelectElement, language!: HTMLSelectElement;
  const orNull = (v: string) => (v === "" ? null : v);

  async function save() {
    setStatus("saving");
    try {
      const fields = "id,email,first_name,last_name,avatar,appearance,theme_light,theme_dark,theme_light_overrides,theme_dark_overrides,language,role.name";
      const next = await patch<Me>(`/users/me?fields=${fields}`, {
        appearance: orNull(appearance.value), theme_light: orNull(themeLight.value),
        theme_dark: orNull(themeDark.value), language: orNull(language.value),
      });
      updateMe(next);
      setStatus("saved");
    } catch (e) {
      setStatus(e instanceof ApiError ? e.message : String(e));
    }
  }

  const projectDefault = (v: string) => t("Project default ({value})", { value: v });

  return (
    <div class="grid gap-12">
    <Show when={me()}>
      {m => (
        <form class="grid gap-10 max-w-[792px]" onSubmit={e => { e.preventDefault(); void save(); }}>
          <Show when={!["idle", "saving", "saved"].includes(status())}><Notice kind="danger" live>{status()}</Notice></Show>
          <p class="m-0 text-fg-subdued">{t("These preferences apply to your account only and override the project defaults.")}</p>
          <div class="grid gap-x-8 gap-y-10 md:grid-cols-2">
            <div class="field">
              <label class="field-label" for="u-appearance">{t("Appearance")}</label>
              <select ref={appearance} id="u-appearance" class="input">
                <option value="" selected={m().appearance === null}>{projectDefault(project()?.default_appearance ?? "auto")}</option>
                <option value="auto" selected={m().appearance === "auto"}>{t("Match system")}</option>
                <option value="light" selected={m().appearance === "light"}>{t("Light")}</option>
                <option value="dark" selected={m().appearance === "dark"}>{t("Dark")}</option>
              </select>
            </div>
            <div class="field">
              <label class="field-label" for="u-language">{t("Language")}</label>
              <select ref={language} id="u-language" class="input">
                <option value="" selected={m().language === null}>{projectDefault(project()?.default_language ?? "en-US")}</option>
                <For each={languages}>{l => <option value={l.code} selected={m().language === l.code}>{l.label}</option>}</For>
              </select>
            </div>
            <div class="field">
              <label class="field-label" for="u-light">{t("Light theme")}</label>
              <select ref={themeLight} id="u-light" class="input">
                <option value="" selected={m().theme_light === null}>{projectDefault(project()?.default_theme_light ?? "tsuzuri-light")}</option>
                <For each={themes.light}>{th => <option value={th.id} selected={m().theme_light === th.id}>{th.label}</option>}</For>
              </select>
            </div>
            <div class="field">
              <label class="field-label" for="u-dark">{t("Dark theme")}</label>
              <select ref={themeDark} id="u-dark" class="input">
                <option value="" selected={m().theme_dark === null}>{projectDefault(project()?.default_theme_dark ?? "tsuzuri-dark")}</option>
                <For each={themes.dark}>{th => <option value={th.id} selected={m().theme_dark === th.id}>{th.label}</option>}</For>
              </select>
            </div>
          </div>
          <div class="flex items-center gap-4">
            <button type="submit" class="btn btn-primary" aria-disabled={status() === "saving" ? "true" : undefined}>
              {status() === "saving" ? t("Saving…") : t("Save")}
            </button>
            <div role="status" aria-live="polite">
              <Show when={status() === "saved"}><span class="text-success flex items-center gap-1"><Icon name="check_circle" />{t("Saved.")}</span></Show>
            </div>
          </div>
        </form>
      )}
    </Show>
    <Tokens />
    </div>
  );
}
