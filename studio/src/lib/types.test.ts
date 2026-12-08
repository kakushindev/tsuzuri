import assert from "node:assert/strict";
import { test } from "node:test";
import { dataTypeIds, dataTypes, filterKind, isGeometry, previewValue, typeInfo } from "./types.ts";

test("every data type is described once", () => {
  assert.deepEqual(dataTypes.map(x => x.id).sort(), [...dataTypeIds].sort());
  for (const x of dataTypes) { assert.ok(x.name()); assert.ok(x.about()); }
});

test("unrecognised types are treated as unknown", () => {
  assert.equal(typeInfo("tsvector").id, "unknown");
  assert.equal(typeInfo(null).id, "unknown");
  assert.equal(filterKind("tsvector"), "none");
});

test("filter kinds follow the type", () => {
  assert.equal(filterKind("string"), "text");
  assert.equal(filterKind("csv"), "text");
  assert.equal(filterKind("bigInteger"), "number");
  assert.equal(filterKind("timestamp"), "date");
  assert.equal(filterKind("uuid"), "equality");
  assert.equal(filterKind("json"), "none");
  assert.equal(filterKind("geometry.Point"), "none");
});

test("values without a display get a short preview", () => {
  assert.ok(isGeometry("geometry.MultiPolygon"));
  assert.ok(!isGeometry("json"));
  assert.equal(previewValue("binary", "\\x00ff10"), "3 bytes");
  assert.equal(previewValue("geometry.Point", { type: "Point", coordinates: [106.8, -6.2] }), "Point (106.80000, -6.20000)");
  assert.equal(previewValue("geometry", "0101000020E6100000"), "Geometry");
  assert.equal(previewValue("json", [1, 2, 3]), "3 entries");
  assert.equal(previewValue("json", { a: 1, b: 2 }), "a, b");
  assert.equal(previewValue("csv", ["a", "b"]), "a, b");
  assert.equal(previewValue("string", "x"), undefined);
  assert.equal(previewValue("json", null), undefined);
});
