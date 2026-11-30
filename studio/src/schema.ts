import { object } from "./auth";

export type Field = { name: string; label: string; widget: string; type: string; nullable: boolean; writable?: boolean; targetCollection?: string };
/** `primaryKey` names the key field and is present only when the caller can read it. */
export type Collection = { name: string; label: string; primaryKey?: string; editorial: boolean; publish: boolean; fields: Field[] };

export function isField(value: unknown): value is Field {
  return object(value) && typeof value.name === "string" && typeof value.label === "string"
    && typeof value.type === "string" && typeof value.widget === "string" && typeof value.nullable === "boolean"
    && (value.writable === undefined || typeof value.writable === "boolean")
    && (value.targetCollection === undefined || typeof value.targetCollection === "string");
}

export function isCollection(value: unknown): value is Collection {
  return object(value) && typeof value.name === "string" && typeof value.label === "string"
    && typeof value.editorial === "boolean" && typeof value.publish === "boolean"
    && (value.primaryKey === undefined || typeof value.primaryKey === "string")
    && Array.isArray(value.fields) && value.fields.every(isField);
}

/** Parses a `GET /api/v1/schema` body; undefined when it is not a valid envelope. */
export function parseCollections(body: unknown): Collection[] | undefined {
  if (!object(body) || body.error !== null || !object(body.data) || !Array.isArray(body.data.collections)
    || !body.data.collections.every(isCollection)) return undefined;
  return body.data.collections;
}
