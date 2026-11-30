import assert from "node:assert/strict";
import { test } from "node:test";
import { contrast, darkSurfaces, fromOKLCH, guard, lightSurfaces, parseHex, toHex, toOKLCH } from "./contrast.ts";

test("contrast ratios match BRAND.md", () => {
  const near = (got: number, want: number) => assert.ok(Math.abs(got - want) < 0.01, `${got} vs ${want}`);
  near(contrast("#2F5BEA", "#FFFFFF"), 5.52);
  near(contrast("#121B2B", "#FFFFFF"), 17.25);
  near(contrast("#E5383B", "#FFFFFF"), 4.26);
  near(contrast("#5F6E84", "#FFFFFF"), 5.19);
  near(contrast("#6E8CFF", "#0F1726"), 5.86);
});

test("OKLCH round-trips sRGB", () => {
  for (const hex of ["#2F5BEA", "#E5383B", "#121B2B", "#F2A93B", "#FFFFFF", "#000000", "#12805C"]) {
    assert.equal(toHex(fromOKLCH(toOKLCH(parseHex(hex)!))), hex);
  }
});

test("the guard leaves Kakushin Blue alone", () => {
  const g = guard("#2F5BEA", lightSurfaces);
  assert.deepEqual([g.fill, g.text, g.focus, g.adjusted.length], ["#2F5BEA", "#2F5BEA", "#2F5BEA", 0]);
});

test("the guard turns Harbor Commons red into passing fill and text shades", () => {
  const g = guard("#E5383B", lightSurfaces);
  assert.equal(g.brand, "#E5383B");
  assert.ok(contrast("#FFFFFF", g.fill) >= 4.5);
  assert.ok(contrast(g.text, "#FFFFFF") >= 4.5);
  assert.ok(contrast("#FFFFFF", g.fill) < 5.5, "darkens only as far as needed");
  const [, , hueBefore] = toOKLCH(parseHex("#E5383B")!);
  const [, , hueAfter] = toOKLCH(parseHex(g.fill)!);
  assert.ok(Math.abs(hueBefore - hueAfter) < 3, "keeps the hue");
  assert.deepEqual(g.adjusted.map(a => a.role), ["fill", "text"]);
  assert.equal(g.focus, "#E5383B", "4.26:1 is enough for a focus ring");
});

test("a pale color falls back to the accent focus ring", () => {
  const g = guard("#F2A93B", lightSurfaces);
  assert.equal(g.focus, "#18181B");
  assert.ok(g.adjusted.some(a => a.role === "focus"));
  assert.ok(contrast(g.text, "#FFFFFF") >= 4.5);
});

test("dark themes lighten instead", () => {
  const g = guard("#2448C2", darkSurfaces, true);
  assert.ok(contrast(g.text, darkSurfaces.background) >= 4.5);
  assert.ok(contrast(darkSurfaces.onFill, g.fill) >= 4.5);
  const [lBefore] = toOKLCH(parseHex("#2448C2")!);
  const [lAfter] = toOKLCH(parseHex(g.text)!);
  assert.ok(lAfter > lBefore);
});

test("invalid colors fall back to the brand default", () => {
  assert.equal(guard("not a color", lightSurfaces).brand, "#2F5BEA");
});
