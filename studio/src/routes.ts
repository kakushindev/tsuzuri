/** One source for every shipped web and REST path used by Studio. */
export const webRoutes = {
  home: "/",
  staticAssets: "/studio-static/",
} as const;

const segment = (value: string) => encodeURIComponent(value);

export const apiRoutes = {
  health: "/healthz",
  ready: "/readyz",
  openapi: "/api/v1/openapi.json",
  schema: "/api/v1/schema",
  session: "/api/v1/session",
  tokens: "/api/v1/tokens",
  token: (id: string) => `/api/v1/tokens/${segment(id)}` as const,
  accounts: "/api/v1/accounts",
  account: (id: string) => `/api/v1/accounts/${segment(id)}` as const,
  items: (collection: string) => `/api/v1/items/${segment(collection)}` as const,
  item: (collection: string, id: string) => `/api/v1/items/${segment(collection)}/${segment(id)}` as const,
  views: "/api/v1/views",
  view: (id: string) => `/api/v1/views/${segment(id)}` as const,
  drafts: (collection: string) => `/api/v1/studio/${segment(collection)}/drafts` as const,
  draft: (collection: string, id: string) => `/api/v1/studio/${segment(collection)}/drafts/${segment(id)}` as const,
  publishDraft: (collection: string, id: string) => `/api/v1/studio/${segment(collection)}/drafts/${segment(id)}/publish` as const,
  unpublishDraft: (collection: string, id: string) => `/api/v1/studio/${segment(collection)}/drafts/${segment(id)}/unpublish` as const,
} as const;
