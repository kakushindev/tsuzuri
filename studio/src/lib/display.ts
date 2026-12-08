// Display values for layouts and relation lists (PRD §3.3 displays). Pure
// functions returning text plus an optional color/icon, so tables, cards
// and kanban share them and they can be unit-tested.
import { lang, t } from "./i18n.ts";
import { isGeometry, previewValue } from "./types.ts";

export type FieldLike = {
  field: string;
  type: string;
  meta?: { interface?: string | null; display?: string | null; display_options?: Record<string, unknown> | null; options?: Record<string, unknown> | null; special?: string[] | null } | null;
};

export type Shown = { text: string; color?: string; icon?: string; empty?: boolean; labels?: Array<{ text: string; color?: string }> };

type Choice = { text?: string; value?: unknown; color?: string; icon?: string };

const empty: Shown = { text: "—", empty: true };

/** Renders {{a.b}} placeholders against an item. */
export function renderTemplate(template: string, item: unknown): string {
  return template.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, path: string) => {
    const v = path.split(".").reduce<unknown>((o, k) => {
      if (Array.isArray(o)) return o.map(x => (x && typeof x === "object" ? (x as Record<string, unknown>)[k] : undefined));
      return o && typeof o === "object" ? (o as Record<string, unknown>)[k] : undefined;
    }, item);
    if (v === null || v === undefined) return "";
    if (Array.isArray(v)) return v.filter(x => x !== null && x !== undefined).join(", ");
    return typeof v === "object" ? JSON.stringify(v) : String(v);
  }).replace(/\s+/g, " ").trim();
}

/** The fields a template reads, as paths relative to the item. */
export function templateFields(template: string | null | undefined): string[] {
  return [...(template ?? "").matchAll(/\{\{\s*([\w.]+)\s*\}\}/g)].map(m => m[1]);
}

function choicesOf(f: FieldLike): Choice[] {
  const c = f.meta?.display_options?.choices ?? f.meta?.options?.choices;
  return Array.isArray(c) ? (c as Choice[]) : [];
}

function formatDate(v: string, type: string, opts: Record<string, unknown>): string {
  const d = type === "time" ? new Date(`1970-01-01T${v}`) : new Date(type === "date" ? `${v}T00:00:00` : v);
  if (Number.isNaN(d.getTime())) return v;
  if (opts.relative && type !== "time" && type !== "date") {
    const diff = (d.getTime() - Date.now()) / 1000;
    const units: Array<[Intl.RelativeTimeFormatUnit, number]> = [["year", 31536000], ["month", 2592000], ["day", 86400], ["hour", 3600], ["minute", 60]];
    const rtf = new Intl.RelativeTimeFormat(lang(), { numeric: "auto" });
    for (const [unit, secs] of units) if (Math.abs(diff) >= secs) return rtf.format(Math.round(diff / secs), unit);
    return rtf.format(Math.round(diff), "second");
  }
  const style = opts.format === "short" ? "short" : "medium";
  if (type === "date") return d.toLocaleDateString(lang(), { dateStyle: style });
  if (type === "time") return d.toLocaleTimeString(lang(), { timeStyle: "short" });
  return d.toLocaleString(lang(), { dateStyle: style, timeStyle: "short" });
}

/** How a field's value is shown, by its display (default: by type). */
export function show(f: FieldLike, value: unknown, relatedTemplate?: string | null): Shown {
  const display = f.meta?.display ?? "";
  const opts = f.meta?.display_options ?? {};
  if (f.type === "hash") return value ? { text: "••••••••" } : empty;
  if (value === null || value === undefined || value === "" || (Array.isArray(value) && value.length === 0)) return empty;
  if (display === "labels" || (display === "" && choicesOf(f).length > 0)) {
    const list = Array.isArray(value) ? value : [value];
    const labels = list.map(v => {
      const c = choicesOf(f).find(x => String(x.value) === String(v));
      return { text: c?.text ?? String(v), color: c?.color };
    });
    return { text: labels.map(l => l.text).join(", "), labels };
  }
  if (f.type === "boolean" || display === "boolean") {
    const on = value === true || value === "true";
    const label = (on ? opts.labelOn : opts.labelOff) as string | undefined;
    return { text: label || (on ? t("Yes") : t("No")), icon: on ? (opts.iconOn as string) ?? "check" : (opts.iconOff as string) ?? "close" };
  }
  if (typeof value === "object" && relatedTemplate) {
    const items = Array.isArray(value) ? value : [value];
    const text = items.map(v => renderTemplate(relatedTemplate, v)).filter(Boolean).join(", ");
    return text ? { text } : empty;
  }
  if (["dateTime", "timestamp", "date", "time"].includes(f.type) && typeof value === "string") return { text: formatDate(value, f.type, opts) };
  if (display === "color" && typeof value === "string") return { text: value, color: value };
  if (display === "formatted-value") {
    let text = String(value);
    if (opts.format && !Number.isNaN(Number(value))) text = Number(value).toLocaleString(lang());
    return { text: `${(opts.prefix as string) ?? ""}${text}${(opts.suffix as string) ?? ""}` };
  }
  if (display === "filesize" && !Number.isNaN(Number(value))) {
    const n = Number(value), units = ["B", "kB", "MB", "GB", "TB"];
    const i = n > 0 ? Math.min(units.length - 1, Math.floor(Math.log(n) / Math.log(1000))) : 0;
    return { text: `${(n / 1000 ** i).toLocaleString(lang(), { maximumFractionDigits: 1 })} ${units[i]}` };
  }
  // Bytes and shapes are named, never dumped.
  if (f.type === "binary" || isGeometry(f.type)) return { text: previewValue(f.type, value) ?? String(value) };
  if (f.type === "csv" && Array.isArray(value)) return { text: value.join(", ") };
  if (typeof value === "object") return { text: JSON.stringify(value) };
  // Formatted text is listed as plain words, not as its markup.
  const widget = f.meta?.interface;
  if (widget === "input-rich-text-md") return { text: plainMarkdown(String(value)) };
  if (widget === "input-rich-text-html") return { text: String(value).replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim() };
  return { text: String(value) };
}

/** Markdown reduced to its words, for one-line previews. */
export function plainMarkdown(source: string): string {
  return source
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/^\s{0,3}(#{1,6}|>|[-*+]|\d+[.)])\s+(\[[ xX]\]\s+)?/gm, "")
    .replace(/(\*\*|__|~~|`|\*|_)/g, "")
    .replace(/\s+/g, " ").trim();
}
