import assert from "node:assert/strict";
import { test } from "node:test";
import en from "../locales/en.json" with { type: "json" };
import { hash, interpolate, translate } from "./i18n.ts";

test("hash is stable and 14 hex digits", () => {
  assert.equal(hash("Sign in"), hash("Sign in"));
  assert.notEqual(hash("Sign in"), hash("Sign out"));
  assert.match(hash("Sign in"), /^[0-9a-f]{14}$/);
});

test("the catalog is keyed by the hash of its English text", () => {
  for (const [h, text] of Object.entries(en as Record<string, string>)) assert.equal(hash(text), h, text);
});

test("translate looks up by hash, falls back to English, interpolates", () => {
  assert.equal(translate("Sign in", "id-ID"), "Masuk");
  assert.equal(translate("Sign in with {provider}", "id", { provider: "Harbor Commons" }), "Masuk dengan Harbor Commons");
  assert.equal(translate("Not in any catalog", "id-ID"), "Not in any catalog");
  assert.equal(translate("Sign in", "fr-FR"), "Sign in");
  assert.equal(interpolate("{a} and {b}", { a: 1 }), "1 and {b}");
});
