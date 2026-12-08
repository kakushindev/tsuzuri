// The data types a field can have, in one place: their names for people,
// what they store, how they filter and how a bare value is listed. Pages ask
// this registry instead of comparing type strings themselves.
import { t } from "./i18n.ts";

export const geometryTypes = [
  "geometry", "geometry.Point", "geometry.LineString", "geometry.Polygon",
  "geometry.MultiPoint", "geometry.MultiLineString", "geometry.MultiPolygon",
] as const;

export const dataTypeIds = [
  "string", "text", "uuid", "hash",
  "integer", "bigInteger", "float", "decimal",
  "boolean",
  "dateTime", "timestamp", "date", "time",
  "json", "csv",
  ...geometryTypes,
  "binary", "alias", "unknown",
] as const;

export type DataType = (typeof dataTypeIds)[number];
export type GeometryType = (typeof geometryTypes)[number];
export type TypeGroup = "text" | "number" | "boolean" | "date" | "structured" | "geometry" | "other";
/** Which filter operators fit: none means the type can't be filtered on. */
export type FilterKind = "text" | "number" | "date" | "boolean" | "equality" | "none";

export type TypeInfo = {
  id: DataType;
  group: TypeGroup;
  icon: string;
  name: () => string;
  /** One line on what it stores, shown under the type picker. */
  about: () => string;
  filter: FilterKind;
  /** Sorting a list by this type makes sense. */
  sortable: boolean;
};

const info = (id: DataType, group: TypeGroup, icon: string, name: () => string, about: () => string, filter: FilterKind, sortable = true): TypeInfo =>
  ({ id, group, icon, name, about, filter, sortable });

const shape = (id: GeometryType, name: () => string, about: () => string) => info(id, "geometry", "map", name, about, "none", false);

export const dataTypes: readonly TypeInfo[] = [
  info("string", "text", "text_fields", () => t("String"), () => t("Short text with a maximum length, 255 characters by default."), "text"),
  info("text", "text", "notes", () => t("Text"), () => t("Text of any length."), "text"),
  info("uuid", "text", "fingerprint", () => t("UUID"), () => t("A universally unique identifier, such as an item or file key."), "equality"),
  info("hash", "text", "password", () => t("Hash"), () => t("A value stored only as a one-way hash, such as a password. It is never shown again."), "none", false),
  info("integer", "number", "pin", () => t("Integer"), () => t("Whole numbers up to about ±2.1 billion."), "number"),
  info("bigInteger", "number", "pin", () => t("Big integer"), () => t("Whole numbers beyond the integer range. Sent as text so no digits are lost."), "number"),
  info("float", "number", "decimal_increase", () => t("Float"), () => t("Approximate numbers with a fraction. Not for money."), "number"),
  info("decimal", "number", "decimal_increase", () => t("Decimal"), () => t("Exact numbers with a fixed precision and scale. Use it for money."), "number"),
  info("boolean", "boolean", "toggle_on", () => t("Boolean"), () => t("Yes or no."), "boolean"),
  info("dateTime", "date", "today", () => t("Date and time"), () => t("A date and time with no time zone: the same clock time everywhere."), "date"),
  info("timestamp", "date", "schedule", () => t("Timestamp"), () => t("A moment in time, stored in UTC and shown in each person's time zone."), "date"),
  info("date", "date", "calendar_today", () => t("Date"), () => t("A calendar day."), "date"),
  info("time", "date", "schedule", () => t("Time"), () => t("A time of day."), "date"),
  info("json", "structured", "data_object", () => t("JSON"), () => t("Structured data: an object or a list."), "none", false),
  info("csv", "structured", "list", () => t("List (CSV)"), () => t("A list of short values, stored as comma-separated text."), "text", false),
  shape("geometry", () => t("Geometry"), () => t("Any shape on a map.")),
  shape("geometry.Point", () => t("Point"), () => t("One position on a map.")),
  shape("geometry.LineString", () => t("Line"), () => t("A path of connected positions.")),
  shape("geometry.Polygon", () => t("Polygon"), () => t("A closed area.")),
  shape("geometry.MultiPoint", () => t("Points"), () => t("Several positions.")),
  shape("geometry.MultiLineString", () => t("Lines"), () => t("Several paths.")),
  shape("geometry.MultiPolygon", () => t("Polygons"), () => t("Several areas.")),
  info("binary", "other", "memory", () => t("Binary"), () => t("Raw bytes. Listed by size, not shown."), "none", false),
  info("alias", "other", "link", () => t("Alias"), () => t("No column of its own: a relation, a group or a note on the form."), "none", false),
  info("unknown", "other", "help", () => t("Unknown"), () => t("A column type the studio can't edit. It is shown as text and left unchanged."), "none", false),
];

const byId = new Map<string, TypeInfo>(dataTypes.map(x => [x.id, x]));

export const isDataType = (type: string): type is DataType => byId.has(type);
export const isGeometry = (type: string): type is GeometryType => type === "geometry" || type.startsWith("geometry.");

/** What is known about a type; an unrecognised one is treated as "unknown". */
export function typeInfo(type: string | null | undefined): TypeInfo {
  return byId.get(type ?? "") ?? byId.get("unknown")!;
}

export const typeName = (type: string | null | undefined): string => typeInfo(type).name();
export const filterKind = (type: string | null | undefined): FilterKind => typeInfo(type).filter;

export const typeGroups: ReadonlyArray<{ id: TypeGroup; name: () => string }> = [
  { id: "text", name: () => t("Text") },
  { id: "number", name: () => t("Numbers") },
  { id: "boolean", name: () => t("Yes or no") },
  { id: "date", name: () => t("Dates and times") },
  { id: "structured", name: () => t("Structured") },
  { id: "geometry", name: () => t("Maps") },
  { id: "other", name: () => t("Other") },
];

/** A one-line preview of a value that has no display of its own. */
export function previewValue(type: string, value: unknown): string | undefined {
  if (value === null || value === undefined || value === "") return undefined;
  if (type === "binary") {
    // Bytes arrive as "\x…" hex: two characters a byte.
    const hex = typeof value === "string" ? value.replace(/^\\x/, "") : "";
    return hex ? t("{n} bytes", { n: Math.floor(hex.length / 2) }) : t("Binary data");
  }
  if (isGeometry(type)) {
    if (typeof value === "object") {
      const g = value as { type?: string; coordinates?: unknown };
      if (g.type === "Point" && Array.isArray(g.coordinates)) return `${g.type} (${g.coordinates.slice(0, 2).map(n => Number(n).toFixed(5)).join(", ")})`;
      if (g.type) return g.type;
    }
    return typeName(type);
  }
  if (type === "json") {
    if (Array.isArray(value)) return t("{n} entries", { n: value.length });
    if (typeof value === "object") { const keys = Object.keys(value); return keys.length <= 3 ? keys.join(", ") || "{}" : t("{n} keys", { n: keys.length }); }
  }
  if (type === "csv" && Array.isArray(value)) return value.join(", ");
  return undefined;
}
