import { createSignal, For, Show } from "solid-js";
import { collectionFields, fieldLabel } from "../lib/content.ts";
import type { Filter } from "../lib/filter.ts";
import { t } from "../lib/i18n.ts";
import type { Field, Schema } from "../lib/schema.ts";
import { Icon } from "./Icon.tsx";
import { SelectField, TextField } from "./Inputs.tsx";

type Operator = { value: string; text: () => string };
const comparisons: Operator[] = [
  { value: "_eq", text: () => t("Equals") },
  { value: "_neq", text: () => t("Does not equal") },
  { value: "_null", text: () => t("Is null") },
  { value: "_nnull", text: () => t("Is not null") },
  { value: "_in", text: () => t("Is one of") },
  { value: "_nin", text: () => t("Is none of") },
];
const ordering: Operator[] = [
  { value: "_lt", text: () => t("Is less than") },
  { value: "_lte", text: () => t("Is at most") },
  { value: "_gt", text: () => t("Is greater than") },
  { value: "_gte", text: () => t("Is at least") },
  { value: "_between", text: () => t("Is between") },
  { value: "_nbetween", text: () => t("Is outside the range") },
];
const textOperators: Operator[] = [
  { value: "_icontains", text: () => t("Contains") },
  { value: "_contains", text: () => t("Contains (case-sensitive)") },
  { value: "_ncontains", text: () => t("Does not contain") },
  { value: "_istarts_with", text: () => t("Starts with") },
  { value: "_starts_with", text: () => t("Starts with (case-sensitive)") },
  { value: "_iends_with", text: () => t("Ends with") },
  { value: "_ends_with", text: () => t("Ends with (case-sensitive)") },
  { value: "_empty", text: () => t("Is empty") },
  { value: "_nempty", text: () => t("Is not empty") },
];

type FieldOption = { value: string; text: string; field: Field };
const dataTypes = ["string", "text", "integer", "bigInteger", "float", "decimal", "boolean", "date", "dateTime", "timestamp", "time", "uuid"];
const numeric = ["integer", "bigInteger", "float", "decimal"];

function filterFields(schema: Schema, collection: string, depth = 0): FieldOption[] {
  return collectionFields(schema, collection).flatMap(field => {
    const choices: FieldOption[] = field.schema && dataTypes.includes(field.type) ? [{ value: field.field, text: fieldLabel(field), field }] : [];
    if (depth === 2) return choices;
    const direct = schema.relations.find(r => r.collection === collection && r.field === field.field);
    const reverse = schema.relations.find(r => r.related_collection === collection && r.meta?.one_field === field.field);
    const related = direct?.related_collection ?? reverse?.collection;
    if (related) {
      choices.push(...filterFields(schema, related, depth + 1).map(o => ({ ...o, value: field.field + "." + o.value, text: fieldLabel(field) + " › " + o.text })));
    }
    return choices;
  });
}

type Tree = { id: number; kind: "group"; mode: "_and" | "_or"; children: number[] } |
  { id: number; kind: "rule"; field: string; operator: string; value: string };
type Draft = Record<number, Tree>;
const unary = ["_null", "_nnull", "_empty", "_nempty"];
const lists = ["_in", "_nin", "_between", "_nbetween"];

function ruleFilter(node: Extract<Tree, { kind: "rule" }>, fields: FieldOption[]): Filter | undefined {
  const option = fields.find(f => f.value === node.field);
  if (!option) return;
  let value: unknown = true;
  if (!unary.includes(node.operator)) {
    const input = node.value.trim();
    if (!input) return;
    const parts = lists.includes(node.operator) ? input.split(",").map(s => s.trim()) : [input];
    if (parts.some(p => !p)) return;
    if (["_between", "_nbetween"].includes(node.operator) && parts.length !== 2) return;
    if (numeric.includes(option.field.type) && parts.some(p => !/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(p) && !p.startsWith("$"))) return;
    value = lists.includes(node.operator) ? parts : input;
  }
  return node.field.split(".").reduceRight<Filter>((result, key) => ({ [key]: result }), { [node.operator]: value });
}

function groupFilter(draft: Draft, id: number, fields: FieldOption[]): Filter | undefined {
  const node = draft[id];
  if (node.kind === "rule") return ruleFilter(node, fields);
  const children = node.children.map(child => groupFilter(draft, child, fields)).filter((rule): rule is Filter => !!rule);
  if (children.length) return { [node.mode]: children };
}

export function ContentFilters(props: { schema: Schema; collection: string; value?: Filter | null; onApply: (filter: Filter | undefined, count: number) => void }) {
  let nextId = 1;
  const empty = (): Draft => ({ 0: { id: 0, kind: "group", mode: "_and", children: [] } });
  const [draft, setDraft] = createSignal<Draft>(empty());
  const fields = () => filterFields(props.schema, props.collection);

  function add(parent: number, kind: Tree["kind"]) {
    const id = nextId++;
    setDraft(current => {
      const group = current[parent];
      if (group.kind !== "group") return current;
      const child: Tree = kind === "group" ? { id, kind, mode: "_and", children: [] } : { id, kind, field: "", operator: "_eq", value: "" };
      return { ...current, [parent]: { ...group, children: [...group.children, id] }, [id]: child };
    });
  }

  function remove(parent: number, id: number) {
    setDraft(current => {
      const group = current[parent];
      if (group.kind !== "group") return current;
      const next = { ...current, [parent]: { ...group, children: group.children.filter(x => x !== id) } };
      function drop(key: number) {
        const node = next[key];
        if (node.kind === "group") node.children.forEach(drop);
        delete next[key];
      }
      drop(id);
      return next;
    });
  }

  function update(id: number, patch: Partial<Tree>) {
    setDraft(current => ({ ...current, [id]: { ...current[id], ...patch } as Tree }));
  }

  function count(filter: Filter): number {
    const group = filter._and ?? filter._or;
    return Array.isArray(group) ? group.reduce<number>((sum, child) => sum + count(child as Filter), 0) : 1;
  }

  function FilterNode(nodeProps: { id: number; parent?: number }) {
    const node = () => draft()[nodeProps.id];
    const group = () => { const n = node(); return n.kind === "group" ? n : undefined; };
    const rule = () => { const n = node(); return n.kind === "rule" ? n : undefined; };
    const selectedField = () => fields().find(f => f.value === rule()?.field)?.field;
    const operators = () => {
      const type = selectedField()?.type ?? "";
      if (["string", "text"].includes(type)) return [...comparisons, ...textOperators];
      if ([...numeric, "date", "dateTime", "timestamp", "time"].includes(type)) return [...comparisons, ...ordering];
      return comparisons;
    };
    const deleteControl = () => <Show when={nodeProps.parent !== undefined}>
      <button type="button" class="btn-icon" aria-label={group() ? t("Remove group") : t("Remove filter")} onClick={() => remove(nodeProps.parent!, nodeProps.id)}><Icon name="close" /></button>
    </Show>;

    return <Show when={group()} fallback={
      <div class="filter-rule">
        <SelectField label={t("Field")} value={rule()?.field} onChange={field => update(nodeProps.id, { field, operator: "_eq", value: "" })}
          options={[{ value: "", text: t("Choose a field") }, ...fields()]} />
        <SelectField label={t("Operator")} value={rule()?.operator} disabled={!rule()?.field}
          onChange={operator => update(nodeProps.id, { operator, value: "" })}
          options={operators().map(o => ({ value: o.value, text: o.text() }))} />
        <Show when={rule()?.field && !unary.includes(rule()?.operator ?? "")}>
          <Show when={selectedField()?.type === "boolean" && !lists.includes(rule()?.operator ?? "")} fallback={
            <TextField label={t("Value")} value={rule()?.value} onInput={value => update(nodeProps.id, { value })}
              placeholder={lists.includes(rule()?.operator ?? "") ? t("Separate values with commas") : undefined} />
          }>
            <SelectField label={t("Value")} value={rule()?.value} onChange={value => update(nodeProps.id, { value })}
              options={[{ value: "", text: t("Choose a value") }, { value: "true", text: t("Yes") }, { value: "false", text: t("No") }]} />
          </Show>
        </Show>
        {deleteControl()}
      </div>
    }>
      {value => <fieldset class="filter-group">
        <legend class="sr-only">{t("Filter group")}</legend>
        <div class="filter-rule">
          <SelectField label={t("Match")} value={value().mode} onChange={mode => update(nodeProps.id, { mode: mode as "_and" | "_or" })}
            options={[{ value: "_and", text: t("All rules") }, { value: "_or", text: t("Any rule") }]} />
          <button type="button" class="btn btn-secondary" onClick={() => add(nodeProps.id, "rule")}><Icon name="add" />{t("Add filter")}</button>
          <button type="button" class="btn btn-secondary" onClick={() => add(nodeProps.id, "group")}><Icon name="add" />{t("Add group")}</button>
          {deleteControl()}
        </div>
        <For each={value().children}>{child => <FilterNode id={child} parent={nodeProps.id} />}</For>
      </fieldset>}
    </Show>;
  }

  const [open, setOpen] = createSignal(false);
  // The badge counts the rules of the filter in use, including one restored from a saved view.
  const applied = () => (props.value ? count(props.value) : 0);
  const apply = (filter: Filter | undefined) => props.onApply(filter, filter ? count(filter) : 0);
  return <>
    <button type="button" class="btn btn-secondary" aria-expanded={open() ? "true" : "false"} aria-controls="filter-panel" data-active={applied() ? "" : undefined}
      onClick={() => setOpen(o => !o)}>
      <Icon name="filter_list" />{t("Filter")}<Show when={applied()}><span class="count-badge">{applied()}</span></Show>
    </button>
    <div id="filter-panel" class="filter-panel" hidden={!open()}>
      <FilterNode id={0} />
      <div class="flex flex-wrap gap-2">
        <button type="button" class="btn btn-primary" onClick={() => apply(groupFilter(draft(), 0, fields()))}>{t("Apply filters")}</button>
        <button type="button" class="btn btn-secondary" onClick={() => { setDraft(empty()); apply(undefined); }}>{t("Clear filters")}</button>
      </div>
    </div>
  </>;
}
