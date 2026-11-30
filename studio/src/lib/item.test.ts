import assert from "node:assert/strict";
import { test } from "node:test";
import { defaults, readPaths, toPayload } from "./item.ts";
import type { Field, Schema } from "./schema.ts";

const f = (collection: string, field: string, type: string, extra: Partial<Field> = {}): Field =>
  ({ collection, field, type, meta: { special: null } as never, schema: type === "alias" ? null : ({} as never), ...extra });
const pk = (collection: string, type = "integer") => f(collection, "id", type, { schema: { is_primary_key: true } as never });

const schema: Schema = {
  collections: ["posts", "brands", "comments", "tags", "posts_tags", "posts_translations", "languages"].map(c => ({ collection: c, meta: null, schema: { name: c } })),
  fields: [
    pk("posts"), f("posts", "title", "string"), f("posts", "brand", "integer"),
    f("posts", "comments", "alias", { meta: { special: ["o2m"] } as never }), f("posts", "tags", "alias", { meta: { special: ["m2m"] } as never }),
    f("posts", "translations", "alias", { meta: { special: ["translations"] } as never }),
    pk("brands"), f("brands", "name", "string"), pk("comments"), f("comments", "name", "string"), f("comments", "post", "integer"),
    pk("tags"), f("tags", "name", "string"), pk("posts_tags"), pk("posts_translations"),
    f("languages", "code", "string", { schema: { is_primary_key: true } as never }),
  ],
  relations: [
    { collection: "posts", field: "brand", related_collection: "brands", meta: null, schema: null },
    { collection: "comments", field: "post", related_collection: "posts", meta: { one_field: "comments" } as never, schema: null },
    { collection: "posts_tags", field: "posts_id", related_collection: "posts", meta: { one_field: "tags", junction_field: "tags_id" } as never, schema: null },
    { collection: "posts_tags", field: "tags_id", related_collection: "tags", meta: { junction_field: "posts_id" } as never, schema: null },
    { collection: "posts_translations", field: "posts_id", related_collection: "posts", meta: { one_field: "translations", junction_field: "languages_code" } as never, schema: null },
    { collection: "posts_translations", field: "languages_code", related_collection: "languages", meta: { junction_field: "posts_id" } as never, schema: null },
  ],
};
const fields = schema.fields.filter(x => x.collection === "posts");

test("read paths expand relations", () => {
  assert.deepEqual(readPaths(schema, "posts", fields),
    ["id", "title", "brand.id", "brand.name", "comments.id", "comments.name", "tags.id", "tags.tags_id.id", "tags.tags_id.name", "translations.*"]);
});

test("payload: only changes, relations in nested form", () => {
  const original = {
    id: 1, title: "A", brand: { id: 1, name: "Acme" },
    comments: [{ id: 1, name: "c1" }, { id: 2, name: "c2" }],
    tags: [{ id: 10, tags_id: { id: 5, name: "go" } }],
    translations: [{ id: 3, posts_id: 1, languages_code: "id-ID", title: "Halo" }],
  };
  const edited = {
    ...original, title: "A", brand: { id: 2, name: "Other" },
    comments: [{ id: 1, name: "c1!" }, { name: "new" }],
    tags: [{ id: 10, tags_id: { id: 5, name: "go" } }, { tags_id: { id: 6, name: "rust" } }, { tags_id: { name: "zig" } }],
    translations: [{ id: 3, posts_id: 1, languages_code: "id-ID", title: "Halo!" }, { languages_code: "en-US", title: "Hello" }],
  };
  assert.deepEqual(toPayload(schema, "posts", fields, original, edited), {
    brand: 2,
    comments: [{ id: 1, name: "c1!" }, { name: "new" }],
    tags: [{ id: 10 }, { tags_id: 6 }, { tags_id: { name: "zig" } }],
    translations: [{ id: 3, title: "Halo!" }, { languages_code: "en-US", title: "Hello" }],
  });
  assert.deepEqual(toPayload(schema, "posts", fields, original, { ...original }), {});
  assert.deepEqual(toPayload(schema, "posts", fields, original, { ...original, brand: { name: "Fresh" }, comments: [{ id: 2, name: "c2" }] }),
    { brand: { name: "Fresh" }, comments: [2] });
});

test("defaults", () => {
  assert.deepEqual(defaults([
    f("x", "status", "string", { schema: { default_value: "draft" } as never }),
    f("x", "active", "boolean", { schema: { default_value: "true" } as never }),
    f("x", "id", "integer", { schema: { is_primary_key: true, default_value: "nextval('x_id_seq')" } as never }),
    f("x", "created", "timestamp", { schema: { default_value: "now()" } as never }),
  ]), { status: "draft", active: true });
});
