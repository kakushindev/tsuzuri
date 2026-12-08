// Item editor data: which paths to read, and how edited values become a
// write payload (only changed fields; relations in the API's nested form).
import { templateFields } from "./display.ts";
import { primaryKey, relatedTemplate, relationOf } from "./browse.ts";
import type { Field, Schema } from "./schema.ts";

export type Item = Record<string, unknown>;

export type Rel =
  | { kind: "m2o"; related: string; pk: string; template: string }
  | { kind: "o2m"; related: string; pk: string; on: string; template: string }
  | { kind: "m2m"; junction: string; junctionPk: string; on: string; junctionField: string; related: string; pk: string; template: string }
  | { kind: "translations"; junction: string; junctionPk: string; on: string; languageField: string };

export function relation(schema: Schema, collection: string, f: Field): Rel | undefined {
  const r = relationOf(schema, collection, f.field);
  if (!r) return undefined;
  if (r.kind === "m2o") return { kind: "m2o", related: r.related, pk: pkOf(schema, r.related), template: relatedTemplate(schema, r.related) };
  if (r.kind === "o2m") return { kind: "o2m", related: r.related, pk: pkOf(schema, r.related), on: r.on, template: relatedTemplate(schema, r.related) };
  const target = schema.relations.find(x => x.collection === r.related && x.field === r.junction)?.related_collection ?? "";
  const base = { junction: r.related, junctionPk: pkOf(schema, r.related), on: r.on };
  if (f.meta?.special?.includes("translations")) return { kind: "translations", ...base, languageField: r.junction! };
  return { kind: "m2m", ...base, junctionField: r.junction!, related: target, pk: pkOf(schema, target), template: relatedTemplate(schema, target) };
}

function pkOf(schema: Schema, collection: string): string {
  return primaryKey(schema, collection)?.field ?? "id";
}

/** Field paths to read an item for the form. */
export function readPaths(schema: Schema, collection: string, fields: Field[]): string[] {
  const out = new Set<string>();
  for (const f of fields) {
    if (f.meta?.special?.includes("no-data")) continue;
    const r = relation(schema, collection, f);
    if (!r) {
      if (f.type !== "alias") out.add(f.field);
      continue;
    }
    switch (r.kind) {
      case "m2o":
        out.add(`${f.field}.${r.pk}`);
        for (const p of templateFields(r.template)) out.add(`${f.field}.${p}`);
        if (r.related === "tsuzuri_files") for (const k of ["type", "filename_download", "title", "width", "height", "filesize"]) out.add(`${f.field}.${k}`);
        break;
      case "o2m":
        out.add(`${f.field}.${r.pk}`);
        for (const p of templateFields(r.template)) out.add(`${f.field}.${p}`);
        break;
      case "m2m":
        out.add(`${f.field}.${r.junctionPk}`);
        out.add(`${f.field}.${r.junctionField}.${r.pk}`);
        for (const p of templateFields(r.template)) out.add(`${f.field}.${r.junctionField}.${p}`);
        break;
      case "translations":
        out.add(`${f.field}.*`);
        break;
    }
  }
  return [...out];
}

function same(a: unknown, b: unknown): boolean {
  return a === b || JSON.stringify(a) === JSON.stringify(b);
}

const keyOf = (v: unknown, pk: string) => (v && typeof v === "object" ? (v as Item)[pk] : v);

/**
 * The write payload: changed plain fields as values; an M2O as its key
 * (or a nested object when new); O2M, M2M and translations as the full list
 * (existing rows by key, plus edits; new rows as objects), which the API
 * treats as a replacement.
 */
export function toPayload(schema: Schema, collection: string, fields: Field[], original: Item, edited: Item): Item {
  const out: Item = {};
  for (const f of fields) {
    if (!(f.field in edited) || f.meta?.special?.includes("no-data")) continue;
    const before = original[f.field], after = edited[f.field];
    if (same(before, after)) continue;
    const r = relation(schema, collection, f);
    if (!r) { out[f.field] = after; continue; }
    switch (r.kind) {
      case "m2o":
        out[f.field] = after && typeof after === "object" && (after as Item)[r.pk] === undefined ? after : keyOf(after, r.pk) ?? null;
        break;
      case "o2m":
        out[f.field] = ((after as Item[]) ?? []).map(row => rowWrite(row, (before as Item[] | undefined)?.find(b => keyOf(b, r.pk) === row[r.pk] && row[r.pk] !== undefined), r.pk));
        break;
      case "m2m": {
        out[f.field] = ((after as Item[]) ?? []).map(row => {
          if (row[r.junctionPk] !== undefined) return { [r.junctionPk]: row[r.junctionPk] };
          const target = row[r.junctionField];
          return { [r.junctionField]: target && typeof target === "object" && (target as Item)[r.pk] !== undefined ? (target as Item)[r.pk] : target };
        });
        break;
      }
      case "translations":
        out[f.field] = ((after as Item[]) ?? []).map(row => rowWrite(row, (before as Item[] | undefined)?.find(b => b[r.junctionPk] === row[r.junctionPk] && row[r.junctionPk] !== undefined), r.junctionPk, r.on));
        break;
    }
  }
  return out;
}

/** An existing child as its key plus changed values; a new one whole. */
function rowWrite(row: Item, before: Item | undefined, pk: string, skip?: string): Item | unknown {
  if (row[pk] === undefined) {
    const copy = { ...row };
    if (skip) delete copy[skip];
    return copy;
  }
  const changed: Item = { [pk]: row[pk] };
  for (const [k, v] of Object.entries(row)) {
    if (k === pk || k === skip || typeof v === "object" && v !== null && !Array.isArray(v)) continue;
    if (!before || !same(before[k], v)) changed[k] = v;
  }
  return Object.keys(changed).length === 1 ? row[pk] : changed;
}

/** Initial values for a new item: schema defaults. */
export function defaults(fields: Field[]): Item {
  const out: Item = {};
  for (const f of fields) {
    const d = f.schema?.default_value;
    if (d === null || d === undefined || f.schema?.is_primary_key) continue;
    if (typeof d === "string" && /^(nextval|gen_random_uuid|now|CURRENT_)/i.test(d)) continue;
    out[f.field] = f.type === "boolean" ? d === true || d === "true" : d;
  }
  return out;
}
