import assert from "node:assert/strict";
import { test } from "node:test";
import { requestSize } from "./files.ts";

test("preview sizes follow the screen and never exceed the original", () => {
  assert.equal(requestSize(220, {}, 1), 320);
  assert.equal(requestSize(220, {}, 2), 480);
  assert.equal(requestSize(220, {}, 3), 480);
  assert.equal(requestSize(720, { width: 4000, height: 6000 }, 2), 1440);
  assert.equal(requestSize(720, { width: 300, height: 200 }, 2), 300);
});
