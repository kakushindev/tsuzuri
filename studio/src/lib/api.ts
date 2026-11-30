// Tsuzuri API client. Every JSON response is the {meta, data, error}
// envelope; the studio uses the session cookie (same origin, CSRF-checked
// by Origin), never bearer tokens.

export const API = "/api/v1";

export type Pagination = { limit: number; offset: number; nextCursor: string | null; hasMore: boolean; total?: number; collectionTotal?: number };
export type Envelope<T> = { meta: { requestId: string; revision?: string; pagination?: Pagination }; data: T; error: null | ApiErrorBody };
export type ApiErrorBody = { code: string; message: string; details?: Record<string, unknown> };

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details?: Record<string, unknown>;
  readonly requestId?: string;
  constructor(status: number, code: string, message: string, details?: Record<string, unknown>, requestId?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
    this.requestId = requestId;
  }
}

/** Called once when any request comes back 401: the session is gone. */
let onUnauthorized: (() => void) | undefined;
export function setUnauthorizedHandler(f: () => void) { onUnauthorized = f; }

export type RequestOptions = { method?: string; body?: unknown; query?: Record<string, string | number | undefined>; signal?: AbortSignal; quiet401?: boolean; revision?: string; headers?: Record<string, string> };

export function url(path: string, query?: RequestOptions["query"]): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(query ?? {})) if (v !== undefined) q.set(k, String(v));
  const s = q.toString();
  return API + path + (s ? "?" + s : "");
}

export async function request<T>(path: string, opts: RequestOptions = {}): Promise<Envelope<T>> {
  const init: RequestInit = { method: opts.method ?? "GET", credentials: "same-origin", signal: opts.signal, headers: { ...opts.headers } };
  if (opts.revision) (init.headers as Record<string, string>)["X-Item-Revision"] = opts.revision;
  if (opts.body !== undefined) {
    init.body = JSON.stringify(opts.body);
    (init.headers as Record<string, string>)["Content-Type"] = "application/json";
  }
  let res: Response;
  try {
    res = await fetch(url(path, opts.query), init);
  } catch (e) {
    if ((e as Error).name === "AbortError") throw e;
    throw new ApiError(0, "network", "Couldn't reach the server. Check your connection, then try again.");
  }
  let body: Envelope<T> | undefined;
  try { body = await res.json(); } catch { /* not JSON */ }
  if (!res.ok || !body || body.error) {
    const err = body?.error;
    if (res.status === 401 && !opts.quiet401) onUnauthorized?.();
    throw new ApiError(res.status, err?.code ?? "http_" + res.status, err?.message ?? `The server answered ${res.status}.`, err?.details, body?.meta?.requestId);
  }
  return body;
}

export const get = <T>(path: string, query?: RequestOptions["query"], signal?: AbortSignal) => request<T>(path, { query, signal }).then(r => r.data);
export const patch = <T>(path: string, body: unknown) => request<T>(path, { method: "PATCH", body }).then(r => r.data);
export const post = <T>(path: string, body?: unknown) => request<T>(path, { method: "POST", body: body ?? {} }).then(r => r.data);
export const del = (path: string) => request<null>(path, { method: "DELETE" }).then(() => undefined);

/**
 * tsuzuriFetch adapts Tsuzuri responses to the Directus shape so
 * `@directus/sdk` works unchanged (PRD API-8):
 *   createDirectus(url, { globals: { fetch: tsuzuriFetch } })
 * Success: {meta, data, error:null} → {data, meta}. Errors:
 * {error:{code,message}} → {errors:[{message, extensions:{code}}]}.
 * Paths are rewritten under /api/v1 when the SDK URL is the site root.
 */
export function createTsuzuriFetch(base: typeof fetch = fetch): typeof fetch {
  return async (input, init) => {
    const res = await base(input, init);
    const type = res.headers.get("Content-Type") ?? "";
    if (!type.startsWith("application/json")) return res;
    const text = await res.text();
    let body: unknown;
    try { body = JSON.parse(text); } catch { return new Response(text, res); }
    if (!body || typeof body !== "object" || !("meta" in body) || !("error" in body)) return new Response(text, res);
    const env = body as Envelope<unknown>;
    const out = env.error
      ? { errors: [{ message: env.error.message, extensions: { code: directusCode(env.error.code, res.status), tsuzuri: env.error.code } }] }
      : { data: env.data, meta: env.meta.pagination ? { filter_count: env.meta.pagination.total, total_count: env.meta.pagination.collectionTotal } : undefined };
    const headers = new Headers(res.headers);
    headers.delete("Content-Length");
    return new Response(JSON.stringify(out), { status: res.status, statusText: res.statusText, headers });
  };
}

/** Maps Tsuzuri error codes to Directus extension codes. */
export function directusCode(code: string, status: number): string {
  const map: Record<string, string> = {
    invalid_credentials: "INVALID_CREDENTIALS", invalid_otp: "INVALID_OTP", otp_required: "INVALID_OTP",
    invalid_token: "INVALID_TOKEN", token_expired: "TOKEN_EXPIRED", forbidden: "FORBIDDEN", csrf: "FORBIDDEN",
    not_found: "FORBIDDEN", invalid_payload: "INVALID_PAYLOAD", invalid_query: "INVALID_QUERY",
    validation_failed: "FAILED_VALIDATION", record_not_unique: "RECORD_NOT_UNIQUE", invalid_foreign_key: "INVALID_FOREIGN_KEY",
    rate_limited: "REQUESTS_EXCEEDED", internal_error: "INTERNAL_SERVER_ERROR",
  };
  return map[code] ?? (status === 401 ? "INVALID_CREDENTIALS" : status === 403 || status === 404 ? "FORBIDDEN" : status >= 500 ? "INTERNAL_SERVER_ERROR" : "INVALID_PAYLOAD");
}
