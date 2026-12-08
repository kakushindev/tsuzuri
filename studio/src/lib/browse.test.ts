import assert from "node:assert/strict";
import { test } from "node:test";
import { archiveFilter, columnPaths, defaultView, listQuery, moveSort, rangeText, swapSort } from "./browse.ts";
import type { Schema } from "./schema.ts";

const meta = (m: Record<string, unknown>) => ({ hidden: false, sort: null, group: null, ...m }) as never;
const schema: Schema = {
  collections: [
    { collection: "posts", meta: meta({ display_template: "{{title}}", archive_field: "status", archive_value: "archived", archive_app_filter: true, sort_field: "sort" }), schema: { name: "posts" } },
    { collection: "brands", meta: meta({ display_template: "{{name}}" }), schema: { name: "brands" } },
    { collection: "tags", meta: null, schema: { name: "tags" } },
    { collection: "posts_tags", meta: null, schema: { name: "posts_tags" } },
  ],
  fields: [
    { collection: "posts", field: "id", type: "integer", meta: { hidden: true, sort: 1 } as never, schema: { is_primary_key: true } as never },
    { collection: "posts", field: "title", type: "string", meta: { sort: 2 } as never, schema: {} as never },
    { collection: "posts", field: "brand", type: "integer", meta: { sort: 3 } as never, schema: {} as never },
    { collection: "posts", field: "tags", type: "alias", meta: { sort: 4 } as never, schema: null },
    { collection: "posts", field: "status", type: "string", meta: { sort: 5 } as never, schema: {} as never },
    { collection: "tags", field: "id", type: "integer", meta: null, schema: { is_primary_key: true } as never },
    { collection: "tags", field: "name", type: "string", meta: null, schema: {} as never },
  ],
  relations: [
    { collection: "posts", field: "brand", related_collection: "brands", meta: null, schema: null },
    { collection: "posts_tags", field: "posts_id", related_collection: "posts", meta: { one_field: "tags", junction_field: "tags_id" } as never, schema: null },
    { collection: "posts_tags", field: "tags_id", related_collection: "tags", meta: { junction_field: "posts_id" } as never, schema: null },
  ],
};

test("default view skips hidden fields and aliases", () => {
  assert.deepEqual(defaultView(schema, "posts").fields, ["title", "brand", "status"]);
});

test("relational columns request their template fields", () => {
  assert.deepEqual(columnPaths(schema, "posts", "brand"), ["brand.name", "brand.id"]);
  assert.deepEqual(columnPaths(schema, "posts", "tags"), ["tags.tags_id.name"]);
});

test("list query: fields, archive filter, sort tiebreaker, search", () => {
  const posts = schema.collections[0];
  const v = { ...defaultView(schema, "posts"), fields: ["title", "brand"], sort: ["-title"], search: " hood ", filter: { title: { _nnull: true } } };
  const q = listQuery(schema, posts, v);
  assert.equal(q.fields, "id,title,brand.name,brand.id,sort,status");
  assert.equal(q.sort, "-title,id");
  assert.equal(q.search, "hood");
  assert.deepEqual(JSON.parse(q.filter as string), { _and: [{ title: { _nnull: true } }, { status: { _neq: "archived" } }] });
  assert.equal(q.meta, "filter_count");
  // No user sort: the manual sort field.
  assert.equal(listQuery(schema, posts, { ...v, sort: [] }).sort, "sort,id");
  assert.deepEqual(archiveFilter(posts, true), { status: { _eq: "archived" } });
});

test("ranges and manual sort", () => {
  assert.deepEqual(rangeText(2, 25, 25, 60), { from: 26, to: 50, total: 60 });
  assert.deepEqual(rangeText(1, 25, 0, 0), { from: 0, to: 0, total: 0 });
  const rows = [{ id: 1, sort: 1 }, { id: 2, sort: 2 }];
  assert.deepEqual(swapSort(rows, 1, -1, "id", "sort"), [{ id: 2, sort: 1 }, { id: 1, sort: 2 }]);
  assert.deepEqual(swapSort(rows, 0, -1, "id", "sort"), []);
  assert.deepEqual(swapSort([{ id: 1, sort: null }, { id: 2, sort: null }], 0, 1, "id", "sort"), [{ id: 1, sort: 2 }, { id: 2, sort: 1 }]);
});

test("drag reorder hands the page's sort values out in the new order", () => {
  const rows = [{ id: 1, sort: 10 }, { id: 2, sort: 20 }, { id: 3, sort: 30 }];
  assert.deepEqual(moveSort(rows, 2, 0, "id", "sort"), [{ id: 3, sort: 10 }, { id: 1, sort: 20 }, { id: 2, sort: 30 }]);
  assert.deepEqual(moveSort(rows, 0, 1, "id", "sort"), [{ id: 2, sort: 10 }, { id: 1, sort: 20 }]);
  assert.deepEqual(moveSort(rows, 1, 1, "id", "sort"), []);
  assert.deepEqual(moveSort([{ id: 1, sort: null }, { id: 2, sort: null }], 1, 0, "id", "sort"), [{ id: 2, sort: 1 }, { id: 1, sort: 2 }]);
});
