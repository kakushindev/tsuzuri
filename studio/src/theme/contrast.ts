// Color math for the contrast guard (BRAND.md §4.3): WCAG 2.x contrast and
// OKLCH lightness steps at a fixed hue and chroma.

export type RGB = [number, number, number]; // 0..255

export function parseHex(hex: string): RGB | undefined {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim());
  if (!m) return undefined;
  const n = Number.parseInt(m[1], 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

export function toHex([r, g, b]: RGB): string {
  return "#" + [r, g, b].map(v => Math.round(Math.min(255, Math.max(0, v))).toString(16).padStart(2, "0")).join("").toUpperCase();
}

const linear = (c: number) => {
  const s = c / 255;
  return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
};
const gamma = (l: number) => 255 * (l <= 0.0031308 ? 12.92 * l : 1.055 * l ** (1 / 2.4) - 0.055);

export function luminance([r, g, b]: RGB): number {
  return 0.2126 * linear(r) + 0.7152 * linear(g) + 0.0722 * linear(b);
}

/** WCAG 2.x contrast ratio between two colors. */
export function contrast(a: string | RGB, b: string | RGB): number {
  const x = luminance(typeof a === "string" ? parseHex(a)! : a);
  const y = luminance(typeof b === "string" ? parseHex(b)! : b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

export type OKLCH = [number, number, number]; // L 0..1, C, H degrees

export function toOKLCH([r, g, b]: RGB): OKLCH {
  const lr = linear(r), lg = linear(g), lb = linear(b);
  const l = Math.cbrt(0.4122214708 * lr + 0.5363325363 * lg + 0.0514459929 * lb);
  const m = Math.cbrt(0.2119034982 * lr + 0.6806995451 * lg + 0.1073969566 * lb);
  const s = Math.cbrt(0.0883024619 * lr + 0.2817188376 * lg + 0.6299787005 * lb);
  const L = 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s;
  const A = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
  const B = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
  return [L, Math.hypot(A, B), ((Math.atan2(B, A) * 180) / Math.PI + 360) % 360];
}

function fromOKLCHRaw([L, C, H]: OKLCH): [number, number, number] {
  const a = C * Math.cos((H * Math.PI) / 180), b = C * Math.sin((H * Math.PI) / 180);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
}

/** Converts back to sRGB, reducing chroma until the color is in gamut. */
export function fromOKLCH([L, C, H]: OKLCH): RGB {
  let c = C;
  for (let i = 0; i < 50; i++) {
    const lin = fromOKLCHRaw([L, c, H]);
    if (lin.every(v => v >= -1e-4 && v <= 1 + 1e-4)) return lin.map(v => gamma(Math.min(1, Math.max(0, v)))) as RGB;
    c *= 0.95;
  }
  return fromOKLCHRaw([L, 0, H]).map(v => gamma(Math.min(1, Math.max(0, v)))) as RGB;
}

/** Steps lightness by `step` (negative darkens) until `ok` passes. */
export function shade(hex: string, ok: (candidate: string) => boolean, step: number): string {
  if (ok(hex)) return hex;
  const [L, C, H] = toOKLCH(parseHex(hex)!);
  for (let l = L + step; l > 0 && l < 1; l += step) {
    const candidate = toHex(fromOKLCH([l, C, H]));
    if (ok(candidate)) return candidate;
  }
  return step < 0 ? "#000000" : "#FFFFFF";
}

export type Surfaces = { background: string; backgroundNormal: string; onFill: string; fallbackFocus: string };

export const lightSurfaces: Surfaces = { background: "#FFFFFF", backgroundNormal: "#F1F4F9", onFill: "#FFFFFF", fallbackFocus: "#121B2B" };
export const darkSurfaces: Surfaces = { background: "#0F1726", backgroundNormal: "#172033", onFill: "#0F1726", fallbackFocus: "#F1F4F9" };

export type Adjustment = { role: "fill" | "text" | "focus"; from: string; to: string; against: string; ratio: number };

export type Guarded = {
  /** The project color as chosen: icons, large decorative fills. */
  brand: string;
  /** Button fills: `onFill` text on it passes 4.5:1. */
  fill: string;
  /** Text and links on `background`: passes 4.5:1. */
  text: string;
  /** Focus ring: 3:1 against background and background-normal. */
  focus: string;
  adjusted: Adjustment[];
};

/**
 * The contrast guard: derives fill, text and focus shades from a project
 * color, darkening (light themes) or lightening (dark themes) in OKLCH steps
 * of 2% lightness, and reports every adjusted pair.
 */
export function guard(color: string, surfaces: Surfaces, dark = false): Guarded {
  const brand = toHex(parseHex(color) ?? parseHex("#2F5BEA")!);
  const step = dark ? 0.02 : -0.02;
  const adjusted: Adjustment[] = [];
  const fill = shade(brand, c => contrast(surfaces.onFill, c) >= 4.5, step);
  if (fill !== brand) adjusted.push({ role: "fill", from: brand, to: fill, against: surfaces.onFill, ratio: contrast(surfaces.onFill, fill) });
  const text = shade(brand, c => contrast(c, surfaces.background) >= 4.5, step);
  if (text !== brand) adjusted.push({ role: "text", from: brand, to: text, against: surfaces.background, ratio: contrast(text, surfaces.background) });
  const focusOK = (c: string) => contrast(c, surfaces.background) >= 3 && contrast(c, surfaces.backgroundNormal) >= 3;
  const focus = focusOK(brand) ? brand : surfaces.fallbackFocus;
  if (focus !== brand) adjusted.push({ role: "focus", from: brand, to: focus, against: surfaces.backgroundNormal, ratio: contrast(focus, surfaces.backgroundNormal) });
  return { brand, fill, text, focus, adjusted };
}

/** Unguarded values, used only when an admin switched the guard off. */
export function unguarded(color: string): Guarded {
  const brand = toHex(parseHex(color) ?? parseHex("#2F5BEA")!);
  return { brand, fill: brand, text: brand, focus: brand, adjusted: [] };
}
