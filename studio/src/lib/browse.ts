// Content browser state and the list request it maps to (PRD CNT-1..10).
import type { Filter } from "./filter.ts";
import type { Collection, Field, Schema } from "./schema.ts";
import { templateFields } from "./display.ts";

export type Layout = "tabular" | "cards" | "calendar" | "kanban";
export const pageSizes = [25, 50, 100, 250, 500, 1000];

export type View = {
  layout: Layout;
  fields: string[];          // table columns
  sort: string[];            // e.g. ["-date_created", "name"]
  limit: number;
  page: number;              // 1-based
  search: string;
  filter: Filter | null;
  archived: boolean;         // show archived items instead of active ones
  spacing: "compact" | "cozy" | "comfortable";
  options: Record<string, unknown>; // per layout: dateField, groupField, imageField, title, subtitle
};

export function primaryKey(schema: Schema, collection: string): Field | undefined {
  return schema.fields.find(f => f.collection === collection && f.schema?.is_primary_key);
}

export function relationOf(schema: Schema, collection: string, field: string) {
  const m2o = schema.relations.find(r => r.collection === collection && r.field === field && r.related_collection);
  if (m2o) return { kind: "m2o" as const, related: m2o.related_collection! };
  const o2m = schema.relations.find(r => r.related_collection === collection && r.meta?.one_field === field);
  if (o2m) return { kind: o2m.meta?.junction_field ? "m2m" as const : "o2m" as const, related: o2m.collection, on: o2m.field, junction: o2m.meta?.junction_field ?? null };
  return undefined;
}

/** A related collection's display template, or its primary key. */
export function relatedTemplate(schema: Schema, related: string): string {
  const c = schema.collections.find(x => x.collection === related);
  if (c?.meta?.display_template) return c.meta.display_template;
  if (related === "tsuzuri_users") return "{{first_name}} {{last_name}}";
  if (related === "tsuzuri_files") return "{{title}}";
  const named = schema.fields.find(f => f.collection === related && ["name", "title", "label"].includes(f.field));
  return `{{${named?.field ?? primaryKey(schema, related)?.field ?? "id"}}}`;
}

/** Columns shown when a user has no saved view: up to six visible fields. */
export function defaultFields(schema: Schema, collection: string): string[] {
  const list = schema.fields.filter(f => f.collection === collection && !f.meta?.hidden && f.type !== "alias")
    .sort((a, b) => (a.meta?.sort ?? Infinity) - (b.meta?.sort ?? Infinity) || a.field.localeCompare(b.field));
  const out = list.slice(0, 6).map(f => f.field);
  return out.length ? out : [primaryKey(schema, collection)?.field ?? "id"];
}

export function defaultView(schema: Schema, collection: string): View {
  return { layout: "tabular", fields: defaultFields(schema, collection), sort: [], limit: 25, page: 1, search: "", filter: null,
    archived: false, spacing: "cozy", options: {} };
}

/** Field paths to request for a column: relations expand to their template. */
export function columnPaths(schema: Schema, collection: string, field: string): string[] {
  const rel = relationOf(schema, collection, field);
  if (!rel) return [field];
  // The key comes along so a cell can open the related item.
  if (rel.kind === "m2o") return [...new Set([...templateFields(relatedTemplate(schema, rel.related)), primaryKey(schema, rel.related)?.field ?? "id"])].map(p => `${field}.${p}`);
  if (rel.kind === "m2m" && rel.junction) {
    const target = schema.relations.find(r => r.collection === rel.related && r.field === rel.junction)?.related_collection;
    if (target) return templateFields(relatedTemplate(schema, target)).map(p => `${field}.${rel.junction}.${p}`);
  }
  return templateFields(relatedTemplate(schema, rel.related)).map(p => `${field}.${p}`);
}

/** The template that renders a column's (nested) value. */
export function columnTemplate(schema: Schema, collection: string, field: string): string | undefined {
  const rel = relationOf(schema, collection, field);
  if (!rel) return undefined;
  if (rel.kind === "m2m" && rel.junction) {
    const target = schema.relations.find(r => r.collection === rel.related && r.field === rel.junction)?.related_collection;
    if (target) return relatedTemplate(schema, target).replace(/\{\{\s*([\w.]+)\s*\}\}/g, `{{${rel.junction}.$1}}`);
  }
  return relatedTemplate(schema, rel.related);
}

/** The archive condition for the view, if the collection archives. */
export function archiveFilter(c: Collection, archived: boolean): Filter | undefined {
  const m = c.meta;
  if (!m?.archive_field || m.archive_value === null) return undefined;
  if (archived) return { [m.archive_field]: { _eq: m.archive_value } };
  return m.archive_app_filter === false ? undefined : { [m.archive_field]: { _neq: m.archive_value } };
}

/** Query parameters for one page of the view. */
export function listQuery(schema: Schema, collection: Collection, view: View): Record<string, string | number> {
  const name = collection.collection;
  const pk = primaryKey(schema, name)?.field ?? "id";
  const paths = new Set<string>([pk]);
  for (const f of view.fields) for (const p of columnPaths(schema, name, f)) paths.add(p);
  for (const p of templateFields(collection.meta?.display_template)) paths.add(p);
  if (collection.meta?.sort_field) paths.add(collection.meta.sort_field);
  if (collection.meta?.archive_field) paths.add(collection.meta.archive_field);
  for (const k of ["dateField", "groupField", "imageField"]) if (typeof view.options[k] === "string" && view.options[k]) paths.add(view.options[k] as string);
  const filters = [view.filter, archiveFilter(collection, view.archived)].filter((f): f is Filter => !!f);
  const q: Record<string, string | number> = {
    fields: [...paths].join(","),
    limit: view.limit,
    page: view.page,
    meta: "filter_count",
  };
  const sort = view.sort.length ? view.sort : collection.meta?.sort_field ? [collection.meta.sort_field] : [];
  if (sort.length) q.sort = [...sort, ...(sort.some(s => s.replace(/^-/, "") === pk) ? [] : [pk])].join(",");
  if (view.search.trim()) q.search = view.search.trim();
  if (filters.length) q.filter = JSON.stringify(filters.length === 1 ? filters[0] : { _and: filters });
  return q;
}

/** "1–25 of 200 items". */
export function rangeText(page: number, limit: number, shown: number, total: number | undefined): { from: number; to: number; total: number | undefined } {
  const from = shown === 0 ? 0 : (page - 1) * limit + 1;
  return { from, to: from === 0 ? 0 : from + shown - 1, total };
}

/** Manual sort: the sort values after moving row `index` by `by`. */
export function swapSort(rows: Array<Record<string, unknown>>, index: number, by: -1 | 1, pk: string, sortField: string) {
  const j = index + by;
  if (j < 0 || j >= rows.length) return [];
  const a = rows[index], b = rows[j];
  const av = Number(a[sortField] ?? index + 1), bv = Number(b[sortField] ?? j + 1);
  // Equal or missing sort values: fall back to positions so the move shows.
  const [na, nb] = av === bv ? [j + 1, index + 1] : [bv, av];
  return [{ [pk]: a[pk], [sortField]: na }, { [pk]: b[pk], [sortField]: nb }];
}

/** Manual sort: the sort values to save after moving the row at `from` to `to`. Rows keep the page's
 *  own sort values, handed out in the new order; missing or repeated values fall back to positions. */
export function moveSort(rows: Array<Record<string, unknown>>, from: number, to: number, pk: string, sortField: string) {
  if (from === to || from < 0 || to < 0 || from >= rows.length || to >= rows.length) return [];
  const order = [...rows];
  const [moved] = order.splice(from, 1);
  order.splice(to, 0, moved!);
  const values = rows.map(r => (r[sortField] === null || r[sortField] === undefined ? NaN : Number(r[sortField])));
  const usable = values.every(v => !Number.isNaN(v)) && new Set(values).size === values.length;
  const slots = usable ? [...values].sort((a, b) => a - b) : rows.map((_, i) => i + 1);
  return order.map((r, i) => ({ r, v: slots[i]! })).filter(x => x.r[sortField] !== x.v).map(x => ({ [pk]: x.r[pk], [sortField]: x.v }));
}
