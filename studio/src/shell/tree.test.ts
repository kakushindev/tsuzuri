import assert from "node:assert/strict";
import { test } from "node:test";
import type { CollectionInfo } from "../lib/session.ts";
import { buildTree, label } from "./treeLogic.ts";

const c = (collection: string, opts: { group?: string; sort?: number; hidden?: boolean; folder?: boolean } = {}): CollectionInfo => ({
  collection,
  meta: { icon: null, note: null, hidden: !!opts.hidden, singleton: false, group: opts.group ?? null, sort: opts.sort ?? null, collapse: "open", color: null, translations: null },
  schema: opts.folder ? null : { name: collection },
});

test("folders group collections, sorted by sort then name", () => {
  const tree = buildTree([
    c("store", { folder: true, sort: 2 }),
    c("site", { folder: true, sort: 1 }),
    c("news_posts", { group: "site", sort: 2 }),
    c("news_digests", { group: "site", sort: 1 }),
    c("store_products", { group: "store" }),
    c("languages"),
    c("internal", { hidden: true }),
    c("empty", { folder: true }),
  ]);
  assert.deepEqual(tree.map(n => n.info.collection), ["site", "store", "languages"]);
  assert.deepEqual(tree[0].children.map(n => n.info.collection), ["news_digests", "news_posts"]);
});

test("search keeps matching collections and their folders", () => {
  const tree = buildTree([c("site", { folder: true }), c("news_posts", { group: "site" }), c("languages")], "posts");
  assert.equal(tree.length, 1);
  assert.equal(tree[0].children[0].info.collection, "news_posts");
});

test("labels", () => {
  assert.equal(label("news_posts_translations"), "News posts translations");
});
