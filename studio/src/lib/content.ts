import { lang, t } from "./i18n.ts";
import { BASE } from "./router.ts";
import type { Collection, Field, Schema } from "./schema.ts";
import { state, tx } from "./session.ts";
import { label } from "../shell/treeLogic.ts";

export type Item = Record<string, unknown>;

const systemPaths: Record<string, string> = { tsuzuri_users: "users", tsuzuri_files: "files", tsuzuri_folders: "folders" };

export function itemsPath(collection: string, key?: string) {
  const path = systemPaths[collection] ? "/" + systemPaths[collection] : "/items/" + encodeURIComponent(collection);
  return key === undefined ? path : path + "/" + encodeURIComponent(key);
}

export function contentPath(collection: string, key?: string) {
  const path = BASE + "/content/" + encodeURIComponent(collection);
  return key === undefined ? path : path + "/" + encodeURIComponent(key);
}

export function canWrite(collection: string, action: "create" | "update" | "delete"): boolean {
  const user = state();
  return user.kind === "ready" && (user.access.admin || !!user.access.collections[collection]?.[action]);
}

export function itemKey(row: Item, pk: Field | undefined): string | undefined {
  const value = pk ? row[pk.field] : undefined;
  return typeof value === "string" || typeof value === "number" ? String(value) : undefined;
}

export function fieldLabel(field: Field): string {
  return tx(label(field.field, field.meta?.translations, lang()));
}

export function collectionFields(schema: Schema, collection: string): Field[] {
  return schema.fields.filter(f => f.collection === collection).sort((a, b) =>
    (a.meta?.sort ?? Infinity) - (b.meta?.sort ?? Infinity) || a.field.localeCompare(b.field));
}

export function getValue(row: Item, path: string): unknown {
  return path.split(".").reduce<unknown>((value, part) => {
    if (!value || typeof value !== "object") return undefined;
    if (Array.isArray(value)) return value.flatMap(entry => entry && typeof entry === "object" ? [(entry as Item)[part]] : []);
    return (value as Item)[part];
  }, row);
}

export function rowTitle(row: Item, collection: Collection, pk: Field | undefined): string {
  const template = collection.meta?.display_template;
  if (template) {
    const title = template.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, field: string) => displayValue(getValue(row, field), true)).trim();
    if (title) return title;
  }
  for (const field of ["title", "name", "label", "key", "slug"]) {
    const value = row[field];
    if (typeof value === "string" && value) return value;
  }
  return itemKey(row, pk) ?? t("Item");
}

export function displayValue(value: unknown, blank = false): string {
  if (value === null || value === undefined || value === "") return blank ? "" : "--";
  if (typeof value === "boolean") return value ? t("Yes") : t("No");
  if (Array.isArray(value)) return value.map(v => displayValue(v, blank)).join(", ") || (blank ? "" : "--");
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

export function sameValue(a: unknown, b: unknown): boolean {
  return Object.is(a, b) || JSON.stringify(a) === JSON.stringify(b);
}
