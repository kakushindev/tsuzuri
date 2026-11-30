import assert from "node:assert/strict";
import { test } from "node:test";
import { match, safeRedirect } from "./router.ts";

test("routes", () => {
  assert.deepEqual(match("/"), { name: "content" });
  assert.deepEqual(match("/admin"), { name: "content" });
  assert.deepEqual(match("/admin/content/news_posts/12"), { name: "content", collection: "news_posts", id: "12" });
  assert.deepEqual(match("/admin/settings"), { name: "settings", page: "project" });
  assert.deepEqual(match("/admin/settings/appearance"), { name: "settings", page: "appearance" });
  assert.deepEqual(match("/admin/settings/data-model/news_posts"), { name: "settings", page: "data-model", sub: "news_posts" });
  assert.deepEqual(match("/admin/login?error=invalid_state&redirect=/admin/users"), { name: "login", error: "invalid_state", redirect: "/admin/users" });
  assert.deepEqual(match("/admin/nope"), { name: "not-found" });
});

test("post-login redirects stay inside the studio", () => {
  assert.equal(safeRedirect("/admin/users"), "/admin/users");
  for (const bad of [undefined, "https://evil.example/admin/x", "//evil.example", "/api/v1/auth/logout", "/admin/login"]) {
    assert.equal(safeRedirect(bad), "/admin/content", String(bad));
  }
});
