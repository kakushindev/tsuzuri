import { object, type Session } from "./auth";
import { apiRoutes } from "./routes";
import type { Collection, Field } from "./schema";

export type Item = Record<string, unknown>;
export type Filter = { field: string; op: string; values: string[] };
/** A list query. `fields` undefined means every readable field; an empty `sort` means primary key ascending. */
export type Query = { fields?: string[]; sort: string[]; filters: Filter[]; search: string };
export type Page = { items: Item[]; next: string | null; total?: number };
export type SavedView = { id: string; collection: string; name: string; query: Query; valid: boolean };
/** A rejected request mapped to what the studio shows; `expired` means the cookie session is gone. */
export type Failure = { kind: "forbidden" | "missing" | "conflict" | "invalid" | "expired" | "error"; message: string };

export const pageSize = 25;
export const emptyQuery: Query = { sort: [], filters: [], search: "" };

const strings = (value: unknown): value is string[] => Array.isArray(value) && value.every(v => typeof v === "string");

/** Relations and JSON are neither sortable nor searchable; the API rejects them. */
export function sortable(field: Field): boolean {
  return field.widget !== "relation" && field.widget !== "multi-relation" && field.type !== "json";
}

/** Rows are titled by the first plain string field, Directus-style. */
export function titleField(fields: Field[]): Field | undefined {
  return fields.find(field => field.type === "string" && sortable(field));
}

export function queryKey(collection: string, query: Query): string {
  return JSON.stringify([collection, query.fields ?? null, query.sort, query.filters, query.search]);
}

/** Primary-key value usable in an item URL, if the row carries one. */
export function itemId(collection: Collection, item: Item): string | undefined {
  const value = collection.primaryKey === undefined ? undefined : item[collection.primaryKey];
  return typeof value === "string" || (typeof value === "number" && Number.isFinite(value)) ? String(value) : undefined;
}

export function listURL(collection: Collection, query: Query, cursor: string | null): string {
  const params = new URLSearchParams();
  if (query.fields) {
    // The key travels with a narrowed projection so rows can still open a preview.
    const fields = collection.primaryKey && !query.fields.includes(collection.primaryKey)
      ? [...query.fields, collection.primaryKey] : query.fields;
    params.set("fields", fields.join(","));
  }
  if (query.sort.length > 0) params.set("sort", query.sort.join(","));
  if (query.search !== "") params.set("search", query.search);
  for (const filter of query.filters) {
    const name = `filter[${filter.field}][${filter.op}]`;
    if (filter.op === "is_null" || filter.op === "not_null") params.append(name, "true");
    else for (const value of filter.values) params.append(name, value);
  }
  params.set("limit", String(pageSize));
  if (cursor === null) params.set("count", "true");
  else params.set("cursor", cursor);
  return `${apiRoutes.items(collection.name)}?${params}`;
}

export function itemURL(collection: Collection, id: string): string {
  return apiRoutes.item(collection.name, id);
}

/** Anonymous reads never send the cookie, so they cannot return another principal's rows. */
export function request(owner: Session, url: string, signal: AbortSignal, init: RequestInit = {}): Promise<Response> {
  return fetch(url, {
    ...init, cache: "no-store", credentials: owner.kind === "signed-in" ? "same-origin" : "omit", redirect: "error", signal,
    headers: { Accept: "application/json", ...init.headers },
  });
}

export function parsePage(body: unknown): Page | undefined {
  if (!object(body) || body.error !== null || !Array.isArray(body.data) || !body.data.every(object)
    || !object(body.meta) || !object(body.meta.pagination)) return undefined;
  const { nextCursor, hasMore, total } = body.meta.pagination;
  if (typeof hasMore !== "boolean" || (nextCursor !== null && typeof nextCursor !== "string")
    || hasMore !== (typeof nextCursor === "string")
    || (total !== undefined && (typeof total !== "number" || !Number.isInteger(total) || total < 0))) return undefined;
  return { items: body.data, next: nextCursor, total };
}

export function parseItem(body: unknown): Item | undefined {
  return object(body) && body.error === null && object(body.data) ? body.data : undefined;
}

function parseQuery(value: unknown): Query | undefined {
  if (!object(value)) return undefined;
  const { fields, sort, filters, search } = value;
  if ((fields !== undefined && !strings(fields)) || (sort !== undefined && !strings(sort))
    || (search !== undefined && typeof search !== "string")) return undefined;
  if (filters !== undefined && !(Array.isArray(filters) && filters.every(f => object(f)
    && typeof f.field === "string" && typeof f.op === "string" && strings(f.values)))) return undefined;
  return {
    fields, sort: sort ?? [], search: search ?? "",
    filters: (filters as Filter[] | undefined)?.map(({ field, op, values }) => ({ field, op, values })) ?? [],
  };
}

function parseView(value: unknown): SavedView | undefined {
  if (!object(value) || typeof value.id !== "string" || typeof value.collection !== "string"
    || typeof value.name !== "string" || typeof value.valid !== "boolean") return undefined;
  const query = parseQuery(value.query);
  return query && { id: value.id, collection: value.collection, name: value.name, query, valid: value.valid };
}

export function parseViews(body: unknown): SavedView[] | undefined {
  if (!object(body) || body.error !== null || !Array.isArray(body.data)) return undefined;
  const views = body.data.map(parseView);
  return views.every(view => view !== undefined) ? views : undefined;
}

export function parseSavedView(body: unknown): SavedView | undefined {
  return object(body) && body.error === null ? parseView(body.data) : undefined;
}

/** The members of a query the API stores; defaults are omitted. */
export function savedQuery(query: Query): Record<string, unknown> {
  return {
    ...(query.fields ? { fields: query.fields } : {}),
    ...(query.sort.length > 0 ? { sort: query.sort } : {}),
    ...(query.filters.length > 0 ? { filters: query.filters } : {}),
    ...(query.search !== "" ? { search: query.search } : {}),
  };
}

/** Maps a non-2xx response; `subject` completes "Could not load …". */
export async function failure(response: Response, owner: Session, subject: string): Promise<Failure> {
  let code: string | undefined;
  let fields: string[] = [];
  try {
    const body: unknown = await response.json();
    if (object(body) && object(body.error)) {
      if (typeof body.error.code === "string") code = body.error.code;
      const details = body.error.details;
      if (object(details) && object(details.fields)) fields = Object.values(details.fields).filter(v => typeof v === "string");
    }
  } catch { /* Fall back to the status. */ }
  switch (response.status) {
    case 401:
      return owner.kind === "signed-in"
        ? { kind: "expired", message: "Your session ended. Sign in again to see your content." }
        : { kind: "forbidden", message: `You need to sign in to read ${subject}.` };
    case 403:
      return code === "csrf_failed"
        ? { kind: "error", message: "The security check failed. Reload the page, then try again." }
        : { kind: "forbidden", message: `You do not have permission to read ${subject}.` };
    case 404: return { kind: "missing", message: `${subject[0].toUpperCase()}${subject.slice(1)} is not available to you.` };
    case 409: return { kind: "conflict", message: "That conflicts with an existing item." };
    case 422: return { kind: "invalid", message: fields.length > 0 ? fields.join(" ") : `The request for ${subject} was rejected.` };
    case 503: return { kind: "error", message: `${subject[0].toUpperCase()}${subject.slice(1)} is temporarily unavailable. Retry in a moment.` };
    default: return { kind: "error", message: `Could not load ${subject} (HTTP ${response.status}).` };
  }
}

/** Plain text for a cell or preview value; never interprets markup. */
export function display(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "boolean") return value ? "Yes" : "No";
  if (typeof value === "string" || typeof value === "number") return String(value);
  if (object(value) && Array.isArray(value.items) && typeof value.hasMore === "boolean") {
    const count = value.items.length;
    return `${count}${value.hasMore ? "+" : ""} linked ${count === 1 && !value.hasMore ? "item" : "items"}`;
  }
  return JSON.stringify(value);
}
