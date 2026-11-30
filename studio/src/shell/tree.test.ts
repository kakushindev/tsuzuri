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
    c("newsroom", { folder: true, sort: 1 }),
    c("news_posts", { group: "newsroom", sort: 2 }),
    c("help_articles", { group: "newsroom", sort: 1 }),
    c("store_products", { group: "store" }),
    c("languages"),
    c("internal", { hidden: true }),
    c("empty", { folder: true }),
  ]);
  assert.deepEqual(tree.map(n => n.info.collection), ["newsroom", "store", "languages"]);
  assert.deepEqual(tree[0].children.map(n => n.info.collection), ["help_articles", "news_posts"]);
});

test("search keeps matching collections and their folders", () => {
  const tree = buildTree([c("newsroom", { folder: true }), c("news_posts", { group: "newsroom" }), c("languages")], "artic");
  assert.equal(tree.length, 1);
  assert.equal(tree[0].children[0].info.collection, "news_posts");
});

test("labels", () => {
  assert.equal(label("news_posts_translations"), "News posts translations");
});
