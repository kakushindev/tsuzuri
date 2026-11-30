import assert from "node:assert/strict";
import { test } from "node:test";
import { checkOverrides } from "./theme.ts";

test("overrides keep only theme tokens with plain values", () => {
  const { accepted, rejected } = checkOverrides({
    "--theme--border-radius": "4px",
    "--other": "1px",
    "--theme--background": "red; } body { display: none",
    "--theme--header--background": "url(https://evil.example/x.png)",
  }, false, true);
  assert.deepEqual(accepted, { "--theme--border-radius": "4px" });
  assert.deepEqual(rejected.map(r => r.token).sort(), ["--other", "--theme--background", "--theme--header--background"]);
});

test("the guard drops color overrides that fail a text pair", () => {
  const { accepted, rejected } = checkOverrides({ "--theme--foreground-subdued": "#B0B8C4", "--theme--foreground": "#222222" }, false, true);
  assert.deepEqual(accepted, { "--theme--foreground": "#222222" });
  assert.equal(rejected[0].token, "--theme--foreground-subdued");
  assert.match(rejected[0].reason, /below 4\.5:1/);
});

test("with the guard off, failing pairs are kept", () => {
  const { accepted } = checkOverrides({ "--theme--foreground-subdued": "#B0B8C4" }, false, false);
  assert.equal(accepted["--theme--foreground-subdued"], "#B0B8C4");
});

test("dark pairs are checked against dark surfaces", () => {
  const { rejected } = checkOverrides({ "--theme--foreground": "#2A3346" }, true, true);
  assert.equal(rejected.length, 1);
});
