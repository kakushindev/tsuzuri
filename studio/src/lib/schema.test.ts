import assert from "node:assert/strict";
import { test } from "node:test";
import { displayName, planCollection, planRelational, type Schema } from "./schema.ts";

const schema: Schema = {
  collections: [
    { collection: "articles", meta: null, schema: { name: "articles" } },
    { collection: "tags", meta: null, schema: { name: "tags" } },
  ],
  fields: [
    { collection: "articles", field: "id", type: "integer", meta: null, schema: { is_primary_key: true } as never },
    { collection: "tags", field: "id", type: "uuid", meta: null, schema: { is_primary_key: true } as never },
  ],
  relations: [],
};

test("collections get their key and system fields", () => {
  const steps = planCollection("posts", "uuid", ["status", "user_created", "date_created"], "blog");
  const body = steps[0].body as { fields: Array<{ field: string }>; meta: Record<string, unknown> };
  assert.deepEqual(body.fields.map(f => f.field), ["id", "status", "user_created", "date_created"]);
  assert.equal(body.meta.group, "blog");
  assert.equal(body.meta.archive_field, "status");
  assert.deepEqual(steps.slice(1).map(s => (s.body as { field: string }).field), ["user_created"]);
});

test("m2o uses the related key type", () => {
  const steps = planRelational(schema, { kind: "m2o", collection: "articles", field: "tag", related: "tags" });
  assert.deepEqual(steps.map(s => `${s.method} ${s.path}`), ["POST /fields/articles", "POST /relations"]);
  assert.equal((steps[0].body as { type: string }).type, "uuid");
});

test("o2m creates the foreign key on the related side when missing", () => {
  const steps = planRelational(schema, { kind: "o2m", collection: "articles", field: "tags", related: "tags", relatedField: "article" });
  assert.deepEqual(steps.map(s => `${s.method} ${s.path}`), ["POST /fields/tags", "POST /fields/articles", "POST /relations"]);
  assert.equal((steps[0].body as { type: string }).type, "integer");
  assert.deepEqual((steps[2].body as { meta: unknown }).meta, { one_field: "tags" });
});

test("m2m creates a hidden junction and two relations", () => {
  const steps = planRelational(schema, { kind: "m2m", collection: "articles", field: "tags", related: "tags" });
  assert.deepEqual(steps.map(s => `${s.method} ${s.path}`), ["POST /collections", "POST /fields/articles", "POST /relations", "POST /relations"]);
  const junction = steps[0].body as { collection: string; fields: Array<{ field: string; type: string }> };
  assert.equal(junction.collection, "articles_tags");
  assert.deepEqual(junction.fields.map(f => `${f.field}:${f.type}`), ["id:integer", "articles_id:integer", "tags_id:uuid"]);
});

test("translations create languages once and the _translations junction", () => {
  const steps = planRelational(schema, { kind: "translations", collection: "articles", field: "translations" });
  assert.equal((steps[0].body as { collection: string }).collection, "languages");
  assert.equal((steps[1].body as { collection: string }).collection, "articles_translations");
  const withLanguages = { ...schema, collections: [...schema.collections, { collection: "languages", meta: null, schema: { name: "languages" } }] };
  assert.equal((planRelational(withLanguages, { kind: "translations", collection: "articles", field: "translations" })[0].body as { collection: string }).collection, "articles_translations");
});

test("file fields relate to tsuzuri_files by uuid", () => {
  const steps = planRelational(schema, { kind: "file", collection: "articles", field: "cover" });
  assert.equal((steps[0].body as { type: string }).type, "uuid");
  assert.equal((steps[1].body as { related_collection: string }).related_collection, "tsuzuri_files");
});

test("labels from translations", () => {
  const tr = [{ language: "id-ID", translation: "Artikel" }];
  assert.equal(displayName("news_posts", tr, "id-ID"), "Artikel");
  assert.equal(displayName("news_posts", tr, "id"), "Artikel");
  assert.equal(displayName("news_posts", tr, "en-US"), "News posts");
});
