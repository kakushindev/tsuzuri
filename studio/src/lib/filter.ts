// Evaluates a reference filter against one item's values, with the same
// semantics as the API (internal/access Matches): used for field conditions
// in the form. Relational paths can't be evaluated on a payload and fail.

export type Filter = Record<string, unknown>;

export function matches(filter: Filter | null | undefined, item: Record<string, unknown>): boolean {
  for (const key of Object.keys(filter ?? {}).sort()) {
    const value = (filter as Filter)[key];
    if (key === "_and" || key === "_or") {
      const list = Array.isArray(value) ? value : [];
      const results = list.map(sub => matches(sub as Filter, item));
      if (key === "_and" && results.includes(false)) return false;
      if (key === "_or" && list.length > 0 && !results.includes(true)) return false;
      continue;
    }
    if (!value || typeof value !== "object" || Array.isArray(value)) return false;
    for (const [op, want] of Object.entries(value as Record<string, unknown>)) {
      if (!op.startsWith("_")) return false; // relational path
      if (!compare(op, item[key], want)) return false;
    }
  }
  return true;
}

function num(v: unknown): number | undefined {
  if (typeof v === "number") return Number.isNaN(v) ? undefined : v;
  if (typeof v === "string" && v.trim() !== "") {
    const n = Number(v);
    return Number.isNaN(n) ? undefined : n;
  }
  return undefined;
}

function str(v: unknown): string {
  return v === null || v === undefined ? "<nil>" : String(v);
}

function equal(a: unknown, b: unknown): boolean {
  if (a === null || a === undefined || b === null || b === undefined) return (a ?? null) === (b ?? null);
  const x = num(a), y = num(b);
  if (x !== undefined && y !== undefined) return x === y;
  return str(a) === str(b);
}

function list(v: unknown): unknown[] {
  if (Array.isArray(v)) return v;
  if (typeof v === "string") return v.split(",");
  return [];
}

function truthy(v: unknown): boolean {
  if (typeof v === "boolean") return v;
  if (typeof v === "string") return v === "true" || v === "1";
  return v !== null && v !== undefined;
}

function compare(op: string, v: unknown, want: unknown): boolean {
  switch (op) {
    case "_null": return (v === null || v === undefined) === truthy(want);
    case "_nnull": return (v !== null && v !== undefined) === truthy(want);
    case "_empty":
    case "_nempty": {
      const empty = v === null || v === undefined || v === "" || (Array.isArray(v) && v.length === 0);
      return (empty === (op === "_empty")) === truthy(want);
    }
    case "_eq": return equal(v, want);
    case "_neq": return !equal(v, want);
    case "_in":
    case "_nin": return list(want).some(w => equal(v, w)) === (op === "_in");
    case "_lt": case "_lte": case "_gt": case "_gte": {
      if (v === null || v === undefined) return false;
      const a = num(v), b = num(want);
      const [x, y] = a !== undefined && b !== undefined ? [a, b] : [str(v), str(want)];
      return op === "_lt" ? x < y : op === "_lte" ? x <= y : op === "_gt" ? x > y : x >= y;
    }
    case "_between":
    case "_nbetween": {
      const pair = list(want);
      if (pair.length !== 2) return false;
      return (compare("_gte", v, pair[0]) && compare("_lte", v, pair[1])) === (op === "_between");
    }
    case "_regex": {
      if (typeof v !== "string") return false;
      try { return new RegExp(String(want).replace(/^\/|\/$/g, "")).test(v); } catch { return false; }
    }
  }
  const m = /^_(n)?(i)?(contains|starts_with|ends_with)$/.exec(op);
  if (m) {
    const negated = m[1] === "n";
    if (typeof v !== "string") return negated;
    let s = v, w = String(want);
    if (m[2]) { s = s.toLowerCase(); w = w.toLowerCase(); }
    const hit = m[3] === "contains" ? s.includes(w) : m[3] === "starts_with" ? s.startsWith(w) : s.endsWith(w);
    return hit !== negated;
  }
  return false; // unknown operators fail closed
}

export type Condition = { name?: string; rule: Filter; readonly?: boolean; hidden?: boolean; required?: boolean; options?: Record<string, unknown> };
export type FieldState = { readonly: boolean; hidden: boolean; required: boolean; options: Record<string, unknown> };

/** Applies a field's conditions in order: each matching rule overrides. */
export function applyConditions(base: FieldState, conditions: Condition[] | null | undefined, item: Record<string, unknown>): FieldState {
  let state = { ...base, options: { ...base.options } };
  for (const c of conditions ?? []) {
    if (!matches(c.rule, item)) continue;
    state = {
      readonly: c.readonly ?? state.readonly,
      hidden: c.hidden ?? state.hidden,
      required: c.required ?? state.required,
      options: { ...state.options, ...(c.options ?? {}) },
    };
  }
  return state;
}
