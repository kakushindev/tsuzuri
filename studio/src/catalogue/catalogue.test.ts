import assert from "node:assert/strict";
import { test } from "node:test";
import { displays, displaysFor, groups, interfaces, interfacesFor, withDefaults } from "./catalogue.ts";

test("every interface and display is well formed", () => {
  const ids = new Set<string>();
  for (const i of interfaces) {
    assert.ok(!ids.has(i.id), `duplicate ${i.id}`);
    ids.add(i.id);
    assert.ok(i.types.length > 0, i.id);
    assert.ok(groups.some(g => g.id === i.group), i.id);
    assert.ok(i.name().length > 0 && i.icon.length > 0, i.id);
    const fields = i.options.map(o => o.field);
    assert.equal(new Set(fields).size, fields.length, `duplicate options in ${i.id}`);
    for (const o of i.options) if (o.type === "select") assert.ok(o.choices?.length, `${i.id}.${o.field} needs choices`);
    if (i.types.includes("alias")) assert.ok(i.special?.length, `${i.id}: alias interfaces need a special`);
  }
  for (const d of displays) assert.ok(d.name() && d.icon, d.id);
});

test("the PRD §3.3 P0 interfaces are all present and not marked later", () => {
  const p0 = ["input", "input-multiline", "input-rich-text-html", "input-rich-text-md", "input-code", "tags", "boolean", "datetime",
    "select-dropdown", "select-multiple-dropdown", "select-multiple-checkbox", "select-radio", "select-color", "select-icon", "slider", "list",
    "select-dropdown-m2o", "list-o2m", "list-m2m", "list-o2m-tree-view", "translations", "file", "file-image", "files", "collection-item-dropdown",
    "presentation-header", "presentation-divider", "presentation-notice", "group-accordion", "group-detail", "group-raw", "input-hash"];
  for (const id of p0) {
    const i = interfaces.find(x => x.id === id);
    assert.ok(i, id);
    assert.ok(!i!.later, `${id} is P0`);
  }
  for (const id of ["raw", "formatted-value", "formatted-json-value", "hash", "labels", "boolean", "color", "datetime", "icon", "image",
    "file", "mime-type", "filesize", "related-values", "user", "translations", "collection"]) {
    assert.ok(displays.some(d => d.id === id), id);
  }
});

test("interfaces and displays per type", () => {
  const ids = (l: { id: string }[]) => l.map(x => x.id);
  assert.ok(ids(interfacesFor("boolean")).includes("boolean"));
  assert.ok(!ids(interfacesFor("boolean")).includes("input"));
  assert.deepEqual(ids(interfacesFor("alias", ["o2m"])), ["list-o2m", "list-o2m-tree-view"]);
  assert.ok(ids(interfacesFor("alias", ["alias", "no-data"])).includes("presentation-divider"));
  assert.ok(ids(displaysFor("dateTime")).includes("datetime"));
  assert.ok(ids(displaysFor("json")).includes("raw"));
});

test("option defaults", () => {
  const slider = interfaces.find(i => i.id === "slider")!;
  assert.deepEqual(withDefaults(slider.options, { maxValue: 10 }), { minValue: 0, maxValue: 10, stepInterval: 1 });
});
