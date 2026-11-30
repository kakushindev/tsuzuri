import assert from "node:assert/strict";
import { test } from "node:test";
import { createTsuzuriFetch, referenceCode } from "./api.ts";

const json = (status: number, body: unknown) => async () =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

test("tsuzuriFetch unwraps success envelopes into the reference shape", async () => {
  const f = createTsuzuriFetch(json(200, { meta: { requestId: "r", pagination: { limit: 2, offset: 0, nextCursor: null, hasMore: false, total: 7 } }, data: [{ id: 1 }], error: null }) as typeof fetch);
  const body = await (await f("/api/v1/items/x")).json();
  assert.deepEqual(body, { data: [{ id: 1 }], meta: { filter_count: 7 } });
});

test("tsuzuriFetch turns errors into reference errors", async () => {
  const f = createTsuzuriFetch(json(403, { meta: { requestId: "r" }, data: null, error: { code: "forbidden", message: "No." } }) as typeof fetch);
  const res = await f("/api/v1/items/x");
  assert.equal(res.status, 403);
  assert.deepEqual(await res.json(), { errors: [{ message: "No.", extensions: { code: "FORBIDDEN", tsuzuri: "forbidden" } }] });
});

test("tsuzuriFetch passes non-envelope responses through", async () => {
  const f = createTsuzuriFetch(json(200, { openapi: "3.1.0" }) as typeof fetch);
  assert.deepEqual(await (await f("/api/v1/openapi.json")).json(), { openapi: "3.1.0" });
});

test("unknown codes map by status", () => {
  assert.equal(referenceCode("something_new", 401), "INVALID_CREDENTIALS");
  assert.equal(referenceCode("something_new", 404), "FORBIDDEN");
  assert.equal(referenceCode("something_new", 502), "INTERNAL_SERVER_ERROR");
  assert.equal(referenceCode("record_not_unique", 400), "RECORD_NOT_UNIQUE");
});
