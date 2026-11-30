// Studio session state: public project info, the signed-in user, their
// access summary and the collections they can read.
import { createSignal, flush } from "solid-js";
import { ApiError, get, post, request, setUnauthorizedHandler } from "./api.ts";
import { lang, setLang, t } from "./i18n.ts";
import { BASE, location, navigate } from "./router.ts";
import { applyTheme, systemDark, type Appearance, type ThemeReport } from "../theme/theme.ts";

export type Project = {
  project_name: string; project_descriptor: string | null; project_url: string | null; project_color: string;
  project_logo: string | null; public_foreground: string | null; public_background: string | null; public_favicon: string | null;
  public_note: string | null; powered_by: boolean; default_appearance: Appearance; default_theme_light: string; default_theme_dark: string;
  theme_light_overrides: Record<string, unknown> | null; theme_dark_overrides: Record<string, unknown> | null;
  contrast_guard: boolean; custom_css: string | null; default_language: string; collaborative_editing: boolean;
};

export type Me = {
  id: string; email: string | null; first_name: string | null; last_name: string | null; avatar: string | null;
  appearance: Appearance | null; theme_light: string | null; theme_dark: string | null;
  theme_light_overrides: Record<string, unknown> | null; theme_dark_overrides: Record<string, unknown> | null;
  language: string | null; role: { name: string } | null;
};

export type Access = { admin: boolean; app: boolean; collections: Record<string, Record<string, "full" | "partial">> };

export type CollectionInfo = {
  collection: string;
  meta: { icon: string | null; note: string | null; hidden: boolean; singleton: boolean; group: string | null; sort: number | null;
    collapse: string; color: string | null; translations: unknown } | null;
  schema: { name: string } | null;
};

export type State =
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "anonymous" }
  | { kind: "no-app"; me: Me }
  | { kind: "ready"; me: Me; access: Access };

const [project, setProject] = createSignal<Project | undefined>();
const [state, setState] = createSignal<State>({ kind: "loading" });
const [collections, setCollections] = createSignal<CollectionInfo[]>([]);
const [theme, setTheme] = createSignal<ThemeReport | undefined>();
const [translations, setTranslations] = createSignal<Record<string, Record<string, string>>>({});
export { collections, project, state, theme };

/** Loads custom translation strings ($t:key), keyed by key then language. */
export async function loadTranslations() {
  try {
    const rows = await get<Array<{ key: string; language: string; value: string }>>("/translations", { fields: "key,language,value", limit: 5000 });
    const out: Record<string, Record<string, string>> = {};
    for (const r of rows) (out[r.key] ??= {})[r.language] = r.value;
    setTranslations(out);
    flush();
  } catch { /* not readable: keys show as-is */ }
}

/** The reference CMS's own translation keys, used by imported policies and roles. */
const builtin = (): Record<string, string> => ({ public_label: t("Public"), public_description: t("Controls what API data is publicly available without authenticating.") });

/** Resolves a database string: "$t:key" becomes the translation for the
 *  user's language (or its base language), else the key itself. */
export function tx(s: string | null | undefined): string {
  if (!s) return "";
  if (!s.startsWith("$t:")) return s;
  const key = s.slice(3), byLang = translations()[key] ?? {}, l = lang();
  return byLang[l] ?? byLang[l.split("-")[0]] ?? Object.entries(byLang).find(([k]) => k.split("-")[0] === l.split("-")[0])?.[1] ?? builtin()[key] ?? key;
}

const meFields = "id,email,first_name,last_name,avatar,appearance,theme_light,theme_dark,theme_light_overrides,theme_dark_overrides,language,role.name";

/** Re-applies the theme from project settings and the user's preferences. */
export function refreshTheme(overrideProject?: Partial<Project>) {
  const p = { ...project(), ...overrideProject } as Partial<Project>;
  const s = state();
  const me = s.kind === "ready" || s.kind === "no-app" ? s.me : undefined;
  setTheme(applyTheme({
    projectColor: p.project_color,
    defaultAppearance: p.default_appearance,
    appearance: me?.appearance ?? undefined,
    themeLight: me?.theme_light ?? p.default_theme_light,
    themeDark: me?.theme_dark ?? p.default_theme_dark,
    lightOverrides: { ...(p.theme_light_overrides ?? {}), ...(me?.theme_light_overrides ?? {}) },
    darkOverrides: { ...(p.theme_dark_overrides ?? {}), ...(me?.theme_dark_overrides ?? {}) },
    contrastGuard: p.contrast_guard,
    customCSS: p.custom_css,
  }));
}

if (typeof window !== "undefined") {
  window.matchMedia?.("(prefers-color-scheme: dark)").addEventListener?.("change", () => refreshTheme());
  void systemDark;
}

export async function loadProject() {
  const info = await get<{ project: Project }>("/server/info");
  setProject(info.project);
  flush();
  document.title = info.project.project_name;
  refreshTheme();
}

export async function load(opts: { quiet?: boolean } = {}) {
  if (!opts.quiet) {
    setState({ kind: "loading" });
    flush();
  }
  try {
    if (!project()) await loadProject();
    let me: Me;
    try {
      me = (await request<Me>("/users/me", { query: { fields: meFields }, quiet401: true })).data;
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) {
        setState({ kind: "anonymous" });
        flush();
        setLang(project()?.default_language ?? "en-US");
        flush();
        refreshTheme();
        return;
      }
      throw e;
    }
    setLang(me.language ?? project()?.default_language ?? "en-US");
    flush();
    const access = await get<Access>("/permissions/me");
    if (!access.app) {
      setState({ kind: "no-app", me });
      flush();
      refreshTheme();
      return;
    }
    setState({ kind: "ready", me, access });
    flush();
    refreshTheme();
    setCollections(await get<CollectionInfo[]>("/collections"));
    flush();
    void loadTranslations();
    flush();
  } catch (e) {
    setState({ kind: "error", message: e instanceof Error ? e.message : String(e) });
    flush();
  }
}

export async function signIn(email: string, password: string, otp?: string) {
  await post("/auth/login", { email, password, otp: otp || undefined, mode: "session" });
  await load({ quiet: true }); // keep the login page mounted
}

export async function signOut() {
  try { await post("/auth/logout"); } catch { /* the session may already be gone */ }
  setCollections([]);
  flush();
  setState({ kind: "anonymous" });
  flush();
  refreshTheme();
  navigate(BASE + "/login", { replace: true });
}

export function updateMe(me: Me) {
  const s = state();
  if (s.kind === "ready") setState({ ...s, me });
  setLang(me.language ?? project()?.default_language ?? "en-US");
  flush();
  refreshTheme();
}

export function updateProject(p: Project) {
  setProject(p);
  flush();
  document.title = p.project_name;
  refreshTheme();
}

setUnauthorizedHandler(() => {
  if (state().kind === "anonymous") return;
  setState({ kind: "anonymous" });
  flush();
  const here = location();
  if (!here.startsWith(BASE + "/login")) navigate(`${BASE}/login?redirect=${encodeURIComponent(here)}`, { replace: true });
});

export function displayName(me: Me): string {
  const name = [me.first_name, me.last_name].filter(Boolean).join(" ");
  return name || me.email || "—";
}
