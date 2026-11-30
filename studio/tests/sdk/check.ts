// The @directus/sdk check (IMPLEMENTATION.md step 14 gate, PRD TOK-6):
// the SDK's own GraphQL and realtime clients, with staticToken(), against
// a target that holds the parity fixture. Run by test/e2e; it can also run
// against Directus itself to check the harness.
//
//   node --experimental-strip-types tests/sdk/check.ts graphql cases.json
//   node --experimental-strip-types tests/sdk/check.ts realtime golden-dir
//
// Environment: SDK_URL (API base, e.g. http://host/api/v1), SDK_WS (the
// realtime URL), SDK_TOKENS (JSON: identity → token).
import { createDirectus, createItem, deleteItem, graphql, realtime, rest, staticToken } from "@directus/sdk";
import { deepStrictEqual } from "node:assert";
import { readFileSync } from "node:fs";
import { join } from "node:path";

type Golden = { status: number; data?: unknown; errorCodes?: string[] };
type Case = { key: string; as: string; scope: "items" | "system"; query: string; variables?: Record<string, unknown>; golden: Golden };

const base = process.env.SDK_URL!;
const tokens = JSON.parse(process.env.SDK_TOKENS ?? "{}") as Record<string, string>;
const [phase, arg] = process.argv.slice(2);
const failures: string[] = [];

function client(as: string) {
  const c = createDirectus(base);
  return as === "anon" ? c : c.with(staticToken(tokens[as]!));
}

const norm = (v: unknown) => JSON.parse(JSON.stringify(v ?? null));

if (phase === "graphql") {
  const cases = JSON.parse(readFileSync(arg!, "utf8")) as Case[];
  for (const c of cases) {
    const gql = client(c.as).with(graphql());
    let data: unknown, failed: unknown;
    try { data = await gql.query(c.query, c.variables, c.scope); } catch (e) { failed = e; }
    if (c.golden.errorCodes?.length) {
      if (!failed) failures.push(`${c.key}: expected errors ${c.golden.errorCodes}, got data ${JSON.stringify(data).slice(0, 200)}`);
      continue;
    }
    if (failed) { failures.push(`${c.key}: ${(failed as Error).message}`); continue; }
    try { deepStrictEqual(norm(data), norm(c.golden.data)); } catch { failures.push(`${c.key}: data differs: ${JSON.stringify(data).slice(0, 300)}`); }
  }
  console.log(`graphql: ${cases.length} cases, ${failures.length} failures`);
} else if (phase === "realtime") {
  const golden = JSON.parse(readFileSync(join(arg!, "regions-list@admin.json"), "utf8")) as Golden;
  const c = client("admin").with(realtime({ url: process.env.SDK_WS!, authMode: "handshake", reconnect: false })).with(rest());
  await c.connect();
  const { subscription, unsubscribe } = await c.subscribe("organization_regions" as never, { query: { sort: ["id"] } as never });
  const it = subscription[Symbol.asyncIterator]();
  const next = async (what: string) => {
    const timer = new Promise<never>((_, reject) => setTimeout(() => reject(new Error(`timed out waiting for ${what}`)), 5000));
    return (await Promise.race([it.next(), timer])).value as { event: string; data: Array<Record<string, unknown>> };
  };
  try {
    const init = await next("init");
    try { deepStrictEqual(norm(init.data), norm(golden.data)); } catch { failures.push(`realtime init differs from regions-list@admin: ${JSON.stringify(init.data).slice(0, 200)}`); }
    // The SDK's generator only sees messages while a next() is pending.
    const pendingCreate = next("create");
    const created = await c.request(createItem("organization_regions" as never, { name: "SDK region" } as never)) as { id: number };
    const ev = await pendingCreate;
    if (ev.event !== "create" || ev.data[0]?.name !== "SDK region") failures.push(`realtime create: ${JSON.stringify(ev)}`);
    const pendingDelete = next("delete");
    await c.request(deleteItem("organization_regions" as never, created.id as never));
    const del = await pendingDelete;
    if (del.event !== "delete" || String(del.data[0]) !== String(created.id)) failures.push(`realtime delete: ${JSON.stringify(del)}`);
  } catch (e) {
    failures.push(`realtime: ${(e as Error).message}`);
  } finally {
    unsubscribe();
    c.disconnect();
  }
  console.log(`realtime: ${failures.length} failures`);
} else {
  console.error("usage: check.ts graphql cases.json | realtime golden-dir");
  process.exit(2);
}
for (const f of failures) console.error(f);
process.exit(failures.length ? 1 : 0);
