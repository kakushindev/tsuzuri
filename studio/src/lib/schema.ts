// Schema client for the data model studio: reference-shaped collections,
// fields and relations, plus the multi-request flows the reference studio runs
// for relational fields (M2O, O2M, M2M with a junction, translations,
// file/files). Flows are pure plans (lists of requests) so they can be
// tested without a server, then executed in order.
import { get, request } from "./api.ts";

export type CollectionMeta = {
  collection: string; icon: string | null; note: string | null; display_template: string | null; hidden: boolean; singleton: boolean;
  translations: Array<{ language: string; translation: string; singular?: string; plural?: string }> | null;
  archive_field: string | null; archive_app_filter: boolean; archive_value: string | null; unarchive_value: string | null;
  sort_field: string | null; accountability: "all" | "activity" | null; color: string | null; sort: number | null; group: string | null;
  collapse: "open" | "closed" | "locked"; preview_url: string | null; versioning: boolean;
};
export type Collection = { collection: string; meta: CollectionMeta | null; schema: { name: string } | null };

export type FieldMeta = {
  collection: string; field: string; special: string[] | null; interface: string | null; options: Record<string, unknown> | null;
  display: string | null; display_options: Record<string, unknown> | null; readonly: boolean; hidden: boolean; sort: number | null;
  width: "half" | "half-left" | "half-right" | "full" | "fill" | null; translations: Array<{ language: string; translation: string }> | null;
  note: string | null; conditions: unknown[] | null; required: boolean; group: string | null; validation: Record<string, unknown> | null;
  validation_message: string | null; searchable: boolean;
};
export type FieldSchema = {
  name: string; data_type: string; default_value: unknown; max_length: number | null; numeric_precision: number | null; numeric_scale: number | null;
  is_nullable: boolean; is_unique: boolean; is_indexed: boolean; is_primary_key: boolean; has_auto_increment: boolean;
  foreign_key_table: string | null; foreign_key_column: string | null;
};
export type Field = { collection: string; field: string; type: string; meta: FieldMeta | null; schema: FieldSchema | null };
export type Relation = {
  collection: string; field: string; related_collection: string | null;
  meta: { one_field: string | null; junction_field: string | null; sort_field: string | null; one_deselect_action: string } | null;
  schema: { on_delete: string; foreign_key_table: string } | null;
};

export type Schema = { collections: Collection[]; fields: Field[]; relations: Relation[] };

export async function loadSchema(): Promise<Schema> {
  const [collections, fields, relations] = await Promise.all([
    get<Collection[]>("/collections"), get<Field[]>("/fields"), get<Relation[]>("/relations"),
  ]);
  return { collections, fields, relations };
}

export type Step = { method: "POST" | "PATCH" | "DELETE"; path: string; body?: unknown };

export async function run(steps: Step[]) {
  for (const s of steps) await request(s.path, { method: s.method, body: s.body });
}

export const keyPattern = /^[a-z][a-z0-9_]{0,62}$/;

export type PrimaryKey = "integer" | "bigInteger" | "uuid" | "string";
export const systemFieldIds = ["status", "sort", "user_created", "date_created", "user_updated", "date_updated"] as const;
export type SystemField = (typeof systemFieldIds)[number];

export function primaryKeyField(kind: PrimaryKey): Record<string, unknown> {
  switch (kind) {
    case "integer":
    case "bigInteger":
      return { field: "id", type: kind, meta: { hidden: true, interface: "input", readonly: true }, schema: { is_primary_key: true, has_auto_increment: true } };
    case "uuid":
      return { field: "id", type: "uuid", meta: { hidden: true, interface: "input", readonly: true, special: ["uuid"] }, schema: { is_primary_key: true } };
    case "string":
      return { field: "id", type: "string", meta: { interface: "input", required: true }, schema: { is_primary_key: true, is_nullable: false } };
  }
}

const systemFieldDefs: Record<SystemField, Record<string, unknown>> = {
  status: { field: "status", type: "string", meta: { width: "full", interface: "select-dropdown", display: "labels",
    options: { choices: [{ text: "Published", value: "published" }, { text: "Draft", value: "draft" }, { text: "Archived", value: "archived" }] } },
    schema: { default_value: "draft", is_nullable: false } },
  sort: { field: "sort", type: "integer", meta: { interface: "input", hidden: true } },
  user_created: { field: "user_created", type: "uuid", meta: { special: ["user-created"], interface: "select-dropdown-m2o", readonly: true, hidden: true, width: "half", display: "user" } },
  date_created: { field: "date_created", type: "timestamp", meta: { special: ["date-created"], interface: "datetime", readonly: true, hidden: true, width: "half", display: "datetime", display_options: { relative: true } } },
  user_updated: { field: "user_updated", type: "uuid", meta: { special: ["user-updated"], interface: "select-dropdown-m2o", readonly: true, hidden: true, width: "half", display: "user" } },
  date_updated: { field: "date_updated", type: "timestamp", meta: { special: ["date-updated"], interface: "datetime", readonly: true, hidden: true, width: "half", display: "datetime", display_options: { relative: true } } },
};

/** Creating a collection: the table with its key and chosen system fields,
 *  then relations for user_created/user_updated and status archive meta. */
export function planCollection(name: string, pk: PrimaryKey, system: SystemField[], group: string | null): Step[] {
  const fields = [primaryKeyField(pk), ...system.map(s => systemFieldDefs[s])];
  const meta: Record<string, unknown> = { group, collapse: "open" };
  if (system.includes("status")) Object.assign(meta, { archive_field: "status", archive_value: "archived", unarchive_value: "draft" });
  if (system.includes("sort")) meta.sort_field = "sort";
  const steps: Step[] = [{ method: "POST", path: "/collections", body: { collection: name, meta, schema: {}, fields } }];
  for (const f of ["user_created", "user_updated"] as const) {
    if (system.includes(f)) steps.push({ method: "POST", path: "/relations", body: { collection: name, field: f, related_collection: "tsuzuri_users" } });
  }
  return steps;
}

export function planFolder(name: string, group: string | null, icon = "folder"): Step[] {
  return [{ method: "POST", path: "/collections", body: { collection: name, meta: { group, icon, collapse: "open" }, schema: null } }];
}

export function pkOf(schema: Schema, collection: string): Field | undefined {
  if (collection.startsWith("tsuzuri_")) return { collection, field: "id", type: "uuid", meta: null, schema: null };
  return schema.fields.find(f => f.collection === collection && f.schema?.is_primary_key);
}

function keyType(schema: Schema, collection: string): string {
  const pk = pkOf(schema, collection);
  if (!pk) throw new Error(`${collection} has no primary key`);
  return pk.type;
}

type FieldMetaInput = Partial<FieldMeta>;

export type RelationalInput =
  | { kind: "m2o"; collection: string; field: string; related: string; meta?: FieldMetaInput; onDelete?: string }
  | { kind: "o2m"; collection: string; field: string; related: string; relatedField: string; meta?: FieldMetaInput }
  | { kind: "m2m"; collection: string; field: string; related: string; meta?: FieldMetaInput }
  | { kind: "translations"; collection: string; field: string; meta?: FieldMetaInput }
  | { kind: "file"; collection: string; field: string; meta?: FieldMetaInput }
  | { kind: "files"; collection: string; field: string; meta?: FieldMetaInput };

const hiddenKey = (type: string) => ({ field: "id", type, meta: { hidden: true }, schema: { is_primary_key: true, has_auto_increment: true } });

/** The requests that create a relational field, in order. */
export function planRelational(schema: Schema, input: RelationalInput): Step[] {
  const { collection, field } = input;
  const exists = (c: string, f?: string) => f ? schema.fields.some(x => x.collection === c && x.field === f) : schema.collections.some(x => x.collection === c);
  switch (input.kind) {
    case "m2o":
    case "file": {
      const related = input.kind === "file" ? "tsuzuri_files" : input.related;
      const type = keyType(schema, related);
      const special = input.kind === "file" ? ["file"] : ["m2o"];
      return [
        { method: "POST", path: `/fields/${collection}`, body: { field, type, meta: { interface: input.kind === "file" ? "file" : "select-dropdown-m2o", special, ...input.meta }, schema: {} } },
        { method: "POST", path: "/relations", body: { collection, field, related_collection: related,
          schema: { on_delete: input.kind === "m2o" && input.onDelete ? input.onDelete : "SET NULL" } } },
      ];
    }
    case "o2m": {
      const steps: Step[] = [];
      if (!exists(input.related, input.relatedField)) {
        steps.push({ method: "POST", path: `/fields/${input.related}`, body: { field: input.relatedField, type: keyType(schema, collection), meta: { hidden: true }, schema: {} } });
      }
      steps.push(
        { method: "POST", path: `/fields/${collection}`, body: { field, type: "alias", meta: { interface: "list-o2m", special: ["o2m"], ...input.meta } } },
        { method: "POST", path: "/relations", body: { collection: input.related, field: input.relatedField, related_collection: collection, meta: { one_field: field } } },
      );
      return steps;
    }
    case "m2m":
    case "files":
    case "translations": {
      const related = input.kind === "files" ? "tsuzuri_files" : input.kind === "translations" ? "languages" : input.related;
      const junction = input.kind === "translations" ? `${collection}_translations` : `${collection}_${related.replace(/^tsuzuri_/, "")}`;
      const many = `${collection}_id`;
      const other = input.kind === "translations" ? "languages_code" : `${related}_id`;
      const steps: Step[] = [];
      if (input.kind === "translations" && !exists("languages")) {
        steps.push({ method: "POST", path: "/collections", body: { collection: "languages", meta: { icon: "translate", display_template: "{{name}}" }, schema: {}, fields: [
          { field: "code", type: "string", meta: { interface: "input" }, schema: { is_primary_key: true, is_nullable: false, max_length: 16 } },
          { field: "name", type: "string", meta: { interface: "input" }, schema: {} },
          { field: "direction", type: "string", meta: { interface: "select-dropdown", options: { choices: [{ text: "LTR", value: "ltr" }, { text: "RTL", value: "rtl" }] } }, schema: { default_value: "ltr" } },
        ] } });
      }
      if (exists(junction)) throw new Error(`${junction} already exists`);
      const relatedType = input.kind === "translations" ? "string" : keyType(schema, related);
      steps.push(
        { method: "POST", path: "/collections", body: { collection: junction, meta: { hidden: true, icon: "import_export" }, schema: {}, fields: [
          hiddenKey("integer"),
          { field: many, type: keyType(schema, collection), meta: { hidden: true }, schema: {} },
          { field: other, type: relatedType, meta: { hidden: true }, schema: {} },
        ] } },
        { method: "POST", path: `/fields/${collection}`, body: { field, type: "alias", meta: {
          interface: input.kind === "m2m" ? "list-m2m" : input.kind, special: [input.kind === "m2m" ? "m2m" : input.kind], ...input.meta } } },
        { method: "POST", path: "/relations", body: { collection: junction, field: many, related_collection: collection,
          meta: { one_field: field, junction_field: other }, schema: { on_delete: "CASCADE" } } },
        { method: "POST", path: "/relations", body: { collection: junction, field: other, related_collection: related,
          meta: { junction_field: many }, schema: { on_delete: "SET NULL" } } },
      );
      return steps;
    }
  }
}

/** Collection or field label in a language: meta translations, else the key
 *  in sentence case. */
export function displayName(key: string, translations: Array<{ language: string; translation: string }> | null | undefined, language: string): string {
  const exact = translations?.find(x => x.language === language) ?? translations?.find(x => x.language.split("-")[0] === language.split("-")[0]);
  if (exact?.translation) return exact.translation;
  return key.replace(/[_-]+/g, " ").replace(/^\w/, c => c.toUpperCase());
}
