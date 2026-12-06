// Extracts t("…") literals from src into src/locales/en.json (hash → English)
// and syncs every other locale: new hashes are added with an empty value
// (untranslated: the English text is shown), stale ones are removed.
//
//   node --experimental-strip-types scripts/i18n.ts          # write
//   node --experimental-strip-types scripts/i18n.ts --check  # CI: fail if stale
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { hash } from "../src/lib/i18n.ts";

const root = fileURLToPath(new URL("..", import.meta.url)); // not .pathname: that is "/D:/…" on Windows
const src = join(root, "src");
const locales = join(src, "locales");
const check = process.argv.includes("--check");

function files(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap(e => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return e.name === "locales" ? [] : files(p);
    return /\.(ts|tsx)$/.test(e.name) && !/\.test\.ts$/.test(e.name) ? [p] : [];
  });
}

// A t( call: the first argument must be a single- or double-quoted literal.
const call = /(?<![\w.$])t\(\s*/g;
const literal = /^(["'])((?:\\.|(?!\1)[^\\\n])*)\1/;

const strings = new Map<string, string>(); // hash → text
const problems: string[] = [];
for (const file of files(src)) {
  const code = readFileSync(file, "utf8");
  for (const m of code.matchAll(call)) {
    const rest = code.slice(m.index! + m[0].length);
    const lit = literal.exec(rest);
    const before = code.slice(0, m.index);
    const line = before.split("\n").length;
    const lineStart = before.slice(before.lastIndexOf("\n") + 1);
    if (/\/\/|^\s*\*/.test(lineStart)) continue; // comments
    if (!lit) {
      if (!/^text\b/.test(rest)) problems.push(`${relative(root, file)}:${line}: t() needs a string literal`);
      continue;
    }
    const text = JSON.parse(lit[1] === '"' ? `"${lit[2]}"` : `"${lit[2].replace(/\\'/g, "'").replace(/"/g, '\\"')}"`);
    const h = hash(text);
    const prev = strings.get(h);
    if (prev !== undefined && prev !== text) problems.push(`hash collision ${h}: ${JSON.stringify(prev)} / ${JSON.stringify(text)}`);
    strings.set(h, text);
  }
}
if (problems.length) {
  console.error(problems.join("\n"));
  process.exit(1);
}

const sorted = (o: Record<string, string>) => Object.fromEntries(Object.entries(o).sort(([a], [b]) => a.localeCompare(b)));
const write = (name: string, data: Record<string, string>) => {
  const path = join(locales, name);
  const next = JSON.stringify(sorted(data), null, 2) + "\n";
  let current = "";
  try { current = readFileSync(path, "utf8"); } catch { /* new file */ }
  if (current === next) return false;
  if (!check) writeFileSync(path, next);
  return true;
};

let stale = write("en.json", Object.fromEntries(strings));
let untranslated = 0;
for (const name of readdirSync(locales).filter(n => n.endsWith(".json") && n !== "en.json")) {
  const current: Record<string, string> = JSON.parse(readFileSync(join(locales, name), "utf8"));
  const next: Record<string, string> = {};
  for (const h of strings.keys()) {
    next[h] = current[h] ?? "";
    if (!next[h]) untranslated++;
  }
  stale = write(name, next) || stale;
}
console.log(`${strings.size} strings, ${untranslated} untranslated entries across locales`);
if (check && stale) {
  console.error("Locale catalogs are out of date: run npm run i18n");
  process.exit(1);
}
