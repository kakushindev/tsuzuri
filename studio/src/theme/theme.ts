// Theme runtime: resolves appearance and theme, runs the contrast guard on
// the project color and overrides, and writes the result as CSS variables.
import { contrast, darkSurfaces, guard, lightSurfaces, parseHex, unguarded, type Adjustment, type Guarded } from "./contrast.ts";

export type Appearance = "auto" | "light" | "dark";

export const themes = {
  light: [
    { id: "tsuzuri-light", label: "Tsuzuri Light" },
    { id: "tsuzuri-minimal", label: "Tsuzuri Minimal" },
    { id: "tsuzuri-color-match", label: "Tsuzuri Color Match" },
  ],
  dark: [
    { id: "tsuzuri-dark", label: "Tsuzuri Dark" },
    { id: "tsuzuri-minimal", label: "Tsuzuri Minimal" },
    { id: "tsuzuri-color-match", label: "Tsuzuri Color Match" },
  ],
} as const;

export type ThemeInput = {
  projectColor?: string | null;
  appearance?: Appearance | null; // the user's choice wins over the project default
  defaultAppearance?: Appearance | null;
  themeLight?: string | null;
  themeDark?: string | null;
  lightOverrides?: Record<string, unknown> | null;
  darkOverrides?: Record<string, unknown> | null;
  contrastGuard?: boolean | null;
  customCSS?: string | null;
};

export type OverrideIssue = { token: string; value: string; reason: string };

export type ThemeReport = {
  dark: boolean;
  theme: string;
  primary: Guarded;
  /** Overrides that were dropped because they failed a contrast pair. */
  rejected: OverrideIssue[];
};

const tokenName = /^--theme--[a-z0-9-]+$/;
const unsafeValue = /[;{}<>]|url\s*\(|expression\s*\(|@import/i;

/** Text/background pairs the guard checks for overrides (4.5:1). */
const pairs: Array<[string, string]> = [
  ["--theme--foreground", "--theme--background"],
  ["--theme--foreground-accent", "--theme--background"],
  ["--theme--foreground-subdued", "--theme--background"],
  ["--theme--foreground", "--theme--background-normal"],
  ["--theme--foreground-accent", "--theme--background-accent"],
];

const defaults = {
  light: { "--theme--foreground": "#3D4A5C", "--theme--foreground-accent": "#121B2B", "--theme--foreground-subdued": "#5F6E84",
    "--theme--background": "#FFFFFF", "--theme--background-normal": "#F1F4F9", "--theme--background-accent": "#E6EBF2" },
  dark: { "--theme--foreground": "#C5CEDB", "--theme--foreground-accent": "#F1F4F9", "--theme--foreground-subdued": "#8593A8",
    "--theme--background": "#0F1726", "--theme--background-normal": "#172033", "--theme--background-accent": "#1F2A40" },
} as Record<"light" | "dark", Record<string, string>>;

/** Keeps only well-formed token overrides and, with the guard on, drops
 *  color overrides that would break a text/background pair. */
export function checkOverrides(raw: Record<string, unknown> | null | undefined, dark: boolean, guardOn: boolean) {
  const accepted: Record<string, string> = {};
  const rejected: OverrideIssue[] = [];
  for (const [token, v] of Object.entries(raw ?? {})) {
    const value = typeof v === "string" ? v.trim() : "";
    if (!tokenName.test(token)) { rejected.push({ token, value, reason: "not a theme token" }); continue; }
    if (value === "" || unsafeValue.test(value)) { rejected.push({ token, value, reason: "not a plain CSS value" }); continue; }
    accepted[token] = value;
  }
  if (guardOn) {
    const base = { ...defaults[dark ? "dark" : "light"], ...accepted };
    for (const [fg, bg] of pairs) {
      const a = parseHex(base[fg] ?? ""), b = parseHex(base[bg] ?? "");
      if (!a || !b || contrast(a, b) >= 4.5) continue;
      for (const token of [fg, bg]) {
        if (token in accepted) {
          rejected.push({ token, value: accepted[token], reason: `${fg} on ${bg} is ${contrast(a, b).toFixed(2)}:1, below 4.5:1` });
          delete accepted[token];
        }
      }
    }
  }
  return { accepted, rejected };
}

export function systemDark(): boolean {
  return typeof window !== "undefined" && window.matchMedia?.("(prefers-color-scheme: dark)").matches === true;
}

/** Applies the theme to the document and returns what the guard did. */
export function applyTheme(input: ThemeInput, root: HTMLElement = document.documentElement): ThemeReport {
  const appearance = input.appearance ?? input.defaultAppearance ?? "auto";
  const dark = appearance === "dark" || (appearance === "auto" && systemDark());
  if (appearance === "auto") root.removeAttribute("data-appearance");
  else root.setAttribute("data-appearance", appearance);
  const theme = (dark ? input.themeDark : input.themeLight) ?? (dark ? "tsuzuri-dark" : "tsuzuri-light");
  root.setAttribute("data-theme", theme);

  const guardOn = input.contrastGuard !== false;
  const color = input.projectColor ?? "#2F5BEA";
  const darkColor = dark && (color.toUpperCase() === "#2F5BEA") ? "#6E8CFF" : color; // the brand's dark primary
  const primary = guardOn ? guard(darkColor, dark ? darkSurfaces : lightSurfaces, dark) : unguarded(darkColor);
  const set = (k: string, v: string) => root.style.setProperty(k, v);
  for (const k of Array.from(root.style)) if (k.startsWith("--theme--")) root.style.removeProperty(k);
  set("--theme--primary", primary.brand);
  set("--theme--primary-fill", primary.fill);
  set("--theme--primary-text", primary.text);
  set("--theme--focus", primary.focus);

  const { accepted, rejected } = checkOverrides(dark ? input.darkOverrides : input.lightOverrides, dark, guardOn);
  for (const [k, v] of Object.entries(accepted)) set(k, v);

  let style = document.getElementById("tsuzuri-custom-css") as HTMLStyleElement | null;
  if (input.customCSS) {
    if (!style) {
      style = document.createElement("style");
      style.id = "tsuzuri-custom-css";
      document.head.append(style);
    }
    style.textContent = input.customCSS; // text, never markup
  } else style?.remove();

  return { dark, theme, primary, rejected };
}

export type { Adjustment, Guarded };
