import createClient from 'openapi-fetch';
import type { components, paths as ArticlePaths } from './generated/articles.js';
import type { paths as FixedPaths } from './generated/fixed.js';

// Compile against the generated paths, never against hand-maintained response interfaces.
// Construct separate clients for independent identities; nothing below runs on import.
export function articleClient(origin: string) {
  return createClient<ArticlePaths>({
    baseUrl: new URL('/api/v1', origin).href,
    querySerializer: { array: { style: 'form', explode: false } },
  });
}

export function serviceClient(origin: string) {
  return createClient<FixedPaths>({ baseUrl: origin });
}

export async function readArticlePage(origin: string, cursor?: string) {
  const { data: page, error, response } = await articleClient(origin).GET('/items/articles', {
    params: { query: { limit: 50, expand: ['author'], ...(cursor ? { cursor } : {}) } },
    credentials: 'omit',
  });
  const envelope = page ?? error;
  if (!envelope || response.headers.get('X-Request-ID') !== envelope.meta.requestId) {
    throw new Error('Missing or inconsistent request ID');
  }
  if (!page) throw new Error(error.error.message);
  return {
    rows: page.data.map(({ id, title, author }) => ({ id, title, author: author?.name })),
    pagination: page.meta.pagination,
  };
}

export async function reviewDraft(origin: string, draftId: string) {
  const { data, error } = await articleClient(origin).GET('/studio/articles/drafts/{draftId}', {
    params: { path: { draftId } }, credentials: 'same-origin',
  });
  if (error) throw new Error(error.error.message);
  return data.data;
}

// Pass the exact reviewed state, not freshly fetched versions: otherwise the caller could publish edits it never saw.
export async function publishReviewedDraft(origin: string, csrfToken: string, draft: components['schemas']['Draft']) {
  return articleClient(origin).POST('/studio/articles/drafts/{draftId}/publish', {
    credentials: 'same-origin',
    params: { path: { draftId: draft.draftId }, header: { 'X-CSRF-Token': csrfToken } },
    body: {
      intent: draft.publishedRevision === null ? 'publish' : 'republish',
      expectedRevision: draft.revision,
      expectedLiveVersion: draft.liveVersion,
    },
  });
}

// Recover the in-memory CSRF token after a reload; read tokens never receive one.
export async function currentSession(origin: string) {
  const { data, error, response } = await serviceClient(origin).GET('/api/v1/session', { credentials: 'same-origin' });
  if (response.status === 401) return null;
  if (error) throw new Error(error.error.message);
  return { identity: data.data.identity, csrfToken: data.data.csrfToken ?? null };
}

export async function revokeToken(origin: string, csrfToken: string, id: string) {
  const { error } = await serviceClient(origin).DELETE('/api/v1/tokens/{id}', {
    credentials: 'same-origin', params: { path: { id }, header: { 'X-CSRF-Token': csrfToken } },
  });
  if (error) throw new Error(error.error.message);
}
