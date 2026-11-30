// Studio strings (BRAND.md §13). Source code uses the English text itself:
//
//   t("Sign in with {provider}", { provider: p.label })
//
// At runtime the literal is hashed (cyrb53) and looked up in the active
// locale's catalog, falling back to the English text. `npm run i18n`
// extracts every literal t() call into src/locales/en.json (hash → English)
// and adds missing hashes to the other locales for translators; `npm run
// i18n:check` fails when a catalog is out of date. Arguments to t() must be
// string literals so the extractor can see them.
import { createSignal } from "solid-js";
import id from "../locales/id.json" with { type: "json" };

/** cyrb53: a fast, synchronous 53-bit string hash, as 14 hex digits. */
export function hash(s: string): string {
  let h1 = 0xdeadbeef, h2 = 0x41c6ce57;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    h1 = Math.imul(h1 ^ c, 2654435761);
    h2 = Math.imul(h2 ^ c, 1597334677);
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(16).padStart(14, "0");
}

type Catalog = Record<string, string>;
const catalogs: Record<string, Catalog> = { id: id as Catalog };

export const languages = [
  { code: "en-US", label: "English" },
  { code: "id-ID", label: "Bahasa Indonesia" },
] as const;

const [lang, setLang] = createSignal("en-US");
export { lang, setLang };

export function interpolate(s: string, vars: Record<string, string | number>): string {
  return s.replace(/\{(\w+)\}/g, (_, k) => (k in vars ? String(vars[k]) : `{${k}}`));
}

export function translate(text: string, language: string, vars: Record<string, string | number> = {}): string {
  const catalog = catalogs[language] ?? catalogs[language.split("-")[0]];
  return interpolate(catalog?.[hash(text)] || text, vars);
}

/** Translates an English literal into the current language. */
export function t(text: string, vars: Record<string, string | number> = {}): string {
  return translate(text, lang(), vars);
}

/** Login error messages by API error code. */
export function loginError(code: string): string {
  switch (code) {
    case "invalid_credentials": return t("That email and password don't match an active account.");
    case "invalid_otp": return t("That code didn't work. Check your authenticator and try again.");
    case "local_login_disabled": return t("Email sign-in is turned off. Use single sign-on.");
    case "invalid_state": return t("The sign-in link expired or was already used. Start again.");
    case "provider_unavailable": return t("The sign-in provider didn't respond. Try again later.");
    case "access_denied": return t("Sign-in was cancelled at the provider.");
    case "forbidden": return t("Your account can't sign in with this provider. Ask an administrator.");
    case "no_app_access": return t("Your account can use the API but not the studio. Ask an administrator for app access.");
    case "network": return t("Couldn't reach the server. Check your connection, then try again.");
  }
  return t("Couldn't sign in. Try again.");
}
