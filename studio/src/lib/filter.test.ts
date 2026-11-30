import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { applyConditions, matches } from "./filter.ts";

// The same vectors as the Go evaluator (internal/access TestFilterCases).
const cases: Array<{ filter: Record<string, unknown>; item: Record<string, unknown>; match: boolean }> =
  JSON.parse(readFileSync(new URL("../../../internal/access/testdata/filter-cases.json", import.meta.url), "utf8"));

test("filter vectors shared with the API", () => {
  cases.forEach((c, i) => assert.equal(matches(c.filter, c.item), c.match, `case ${i}: ${JSON.stringify(c)}`));
});

test("conditions apply in order", () => {
  const base = { readonly: false, hidden: false, required: false, options: { placeholder: "x" } };
  const conditions = [
    { rule: { kind: { _eq: "event" } }, required: true, options: { placeholder: "Date" } },
    { rule: { status: { _eq: "archived" } }, readonly: true },
  ];
  assert.deepEqual(applyConditions(base, conditions, { kind: "event", status: "archived" }),
    { readonly: true, hidden: false, required: true, options: { placeholder: "Date" } });
  assert.deepEqual(applyConditions(base, conditions, { kind: "news" }), base);
});
