// Interface and display catalogue (PRD §3.3, Appendix B). Interfaces are
// form widgets, displays render values; both carry typed options that the
// field drawer renders as a small form. Widgets themselves render in the
// item editor (step 11); this registry is what the data model studio
// configures.
import { t } from "../lib/i18n.ts";
import type { DataType } from "../lib/types.ts";

/** Every data type a field can have; the list itself lives in lib/types.ts. */
export type FieldType = DataType;

export type OptionDef = {
  field: string;
  name: () => string;
  type: "string" | "text" | "number" | "boolean" | "json" | "select" | "choices" | "icon" | "color" | "code" | "multi";
  choices?: Array<{ value: string; text: () => string }>;
  default?: unknown;
  width?: "half" | "full";
  hint?: () => string;
};

export type Group = "text" | "selection" | "relational" | "presentation" | "groups" | "other";

export const groups: Array<{ id: Group; name: () => string }> = [
  { id: "text", name: () => t("Text & Numbers") },
  { id: "selection", name: () => t("Selection") },
  { id: "relational", name: () => t("Relational") },
  { id: "presentation", name: () => t("Presentation") },
  { id: "groups", name: () => t("Groups") },
  { id: "other", name: () => t("Other") },
];

/** How a relational interface is wired (data model "Relationship" tab). */
export type Relational = "m2o" | "o2m" | "m2m" | "translations" | "file" | "files";

export type InterfaceDef = {
  id: string;
  name: () => string;
  icon: string;
  group: Group;
  /** Types the interface can edit; the first is the default. */
  types: FieldType[];
  /** Extra `special` flags the field gets. */
  special?: string[];
  relational?: Relational;
  options: OptionDef[];
  /** P1 interfaces are listed but marked as later. */
  later?: boolean;
};

const placeholder: OptionDef = { field: "placeholder", name: () => t("Placeholder"), type: "string" };
const iconLeft: OptionDef = { field: "iconLeft", name: () => t("Icon left"), type: "icon", width: "half" };
const iconRight: OptionDef = { field: "iconRight", name: () => t("Icon right"), type: "icon", width: "half" };
const choices: OptionDef = { field: "choices", name: () => t("Choices"), type: "choices" };
const template: OptionDef = { field: "template", name: () => t("Display template"), type: "string" };
const enableCreate: OptionDef = { field: "enableCreate", name: () => t("Allow creating items"), type: "boolean", default: true, width: "half" };
const enableSelect: OptionDef = { field: "enableSelect", name: () => t("Allow selecting items"), type: "boolean", default: true, width: "half" };
const filter: OptionDef = { field: "filter", name: () => t("Filter"), type: "json" };
const folder: OptionDef = { field: "folder", name: () => t("Folder"), type: "string" };
const color: OptionDef = { field: "color", name: () => t("Color"), type: "color", width: "half" };
const icon: OptionDef = { field: "icon", name: () => t("Icon"), type: "icon", width: "half" };
const textTypes: FieldType[] = ["string", "text"];
const numberTypes: FieldType[] = ["integer", "bigInteger", "float", "decimal"];
const dateTypes: FieldType[] = ["dateTime", "timestamp", "date", "time"];
const geoTypes: FieldType[] = ["geometry", "geometry.Point", "geometry.LineString", "geometry.Polygon", "geometry.MultiPoint", "geometry.MultiLineString", "geometry.MultiPolygon"];

export const interfaces: InterfaceDef[] = [
  { id: "input", name: () => t("Input"), icon: "text_fields", group: "text", types: ["string", "uuid", ...numberTypes, "text"], options: [
    placeholder, iconLeft, iconRight,
    { field: "min", name: () => t("Minimum value"), type: "number", width: "half" },
    { field: "max", name: () => t("Maximum value"), type: "number", width: "half" },
    { field: "step", name: () => t("Step interval"), type: "number", width: "half" },
    { field: "softLength", name: () => t("Soft length limit"), type: "number", width: "half" },
    { field: "trim", name: () => t("Trim whitespace"), type: "boolean", width: "half" },
    { field: "masked", name: () => t("Mask the value"), type: "boolean", width: "half" },
    { field: "clear", name: () => t("Save empty values as null"), type: "boolean", width: "half" },
    { field: "font", name: () => t("Font"), type: "select", width: "half", choices: [
      { value: "sans-serif", text: () => t("Sans serif") }, { value: "monospace", text: () => t("Monospace") }, { value: "serif", text: () => t("Serif") }] },
  ] },
  { id: "input-autocomplete-api", name: () => t("Autocomplete input (API)"), icon: "youtube_searched_for", group: "text", types: ["string"], options: [placeholder], later: true },
  { id: "input-multiline", name: () => t("Textarea"), icon: "notes", group: "text", types: textTypes, options: [placeholder,
    { field: "softLength", name: () => t("Soft length limit"), type: "number", width: "half" },
    { field: "trim", name: () => t("Trim whitespace"), type: "boolean", width: "half" }] },
  { id: "input-rich-text-html", name: () => t("WYSIWYG"), icon: "format_quote", group: "text", types: textTypes, options: [
    { field: "toolbar", name: () => t("Toolbar"), type: "json", default: ["bold", "italic", "underline", "h1", "h2", "h3", "numlist", "bullist", "link", "image", "code"] },
    { field: "folder", name: () => t("Folder for inserted images"), type: "string" }] },
  { id: "input-rich-text-md", name: () => t("Markdown"), icon: "functions", group: "text", types: textTypes, options: [placeholder,
    { field: "editorFont", name: () => t("Editor font"), type: "select", choices: [
      { value: "sans-serif", text: () => t("Sans serif") }, { value: "monospace", text: () => t("Monospace") }] }] },
  { id: "input-block-editor", name: () => t("Block editor"), icon: "view_agenda", group: "text", types: ["json"], options: [], later: true },
  { id: "input-code", name: () => t("Code"), icon: "code", group: "text", types: ["text", "string", "json", ...geoTypes], options: [
    { field: "language", name: () => t("Language"), type: "string", width: "half" },
    { field: "lineNumber", name: () => t("Show line numbers"), type: "boolean", default: true, width: "half" },
    { field: "template", name: () => t("Template"), type: "text" }] },
  { id: "tags", name: () => t("Tags"), icon: "local_offer", group: "text", types: ["json", "csv"], options: [placeholder,
    { field: "presets", name: () => t("Presets"), type: "json" },
    { field: "allowCustom", name: () => t("Allow other values"), type: "boolean", default: true, width: "half" },
    { field: "alphabetize", name: () => t("Alphabetize"), type: "boolean", width: "half" },
    { field: "whitespace", name: () => t("Whitespace"), type: "select", width: "half", choices: [
      { value: "", text: () => t("Keep") }, { value: "_", text: () => t("Replace with underscore") }, { value: "-", text: () => t("Replace with hyphen") }] },
    { field: "capitalization", name: () => t("Capitalization"), type: "select", width: "half", choices: [
      { value: "", text: () => t("Keep") }, { value: "lowercase", text: () => t("Lowercase") }, { value: "uppercase", text: () => t("Uppercase") }] }] },

  { id: "boolean", name: () => t("Toggle"), icon: "toggle_on", group: "selection", types: ["boolean"], special: ["cast-boolean"], options: [
    { field: "label", name: () => t("Label"), type: "string" }, { field: "iconOn", name: () => t("Icon on"), type: "icon", width: "half" },
    { field: "iconOff", name: () => t("Icon off"), type: "icon", width: "half" }, { field: "colorOn", name: () => t("Color on"), type: "color", width: "half" },
    { field: "colorOff", name: () => t("Color off"), type: "color", width: "half" }] },
  { id: "datetime", name: () => t("Datetime"), icon: "today", group: "selection", types: dateTypes, options: [
    { field: "includeSeconds", name: () => t("Include seconds"), type: "boolean", width: "half" },
    { field: "use24", name: () => t("Use 24-hour time"), type: "boolean", default: true, width: "half" }] },
  { id: "select-dropdown", name: () => t("Dropdown"), icon: "arrow_drop_down_circle", group: "selection", types: ["string", "integer", "bigInteger", "float", "decimal"], options: [
    choices, { field: "allowOther", name: () => t("Allow other values"), type: "boolean", width: "half" },
    { field: "allowNone", name: () => t("Allow none"), type: "boolean", width: "half" }, placeholder, icon] },
  { id: "select-multiple-dropdown", name: () => t("Dropdown (multiple)"), icon: "arrow_drop_down_circle", group: "selection", types: ["json", "csv"], options: [
    choices, { field: "allowOther", name: () => t("Allow other values"), type: "boolean", width: "half" },
    { field: "allowNone", name: () => t("Allow none"), type: "boolean", width: "half" }, placeholder] },
  { id: "select-radio", name: () => t("Radio buttons"), icon: "radio_button_checked", group: "selection", types: ["string", "integer", "bigInteger", "float", "decimal"], options: [
    choices, { field: "allowOther", name: () => t("Allow other values"), type: "boolean", width: "half" }, { field: "iconOn", name: () => t("Icon on"), type: "icon", width: "half" }] },
  { id: "select-multiple-checkbox", name: () => t("Checkboxes"), icon: "check_box", group: "selection", types: ["json", "csv"], options: [
    choices, { field: "allowOther", name: () => t("Allow other values"), type: "boolean", width: "half" }] },
  { id: "select-multiple-checkbox-tree", name: () => t("Checkboxes (tree)"), icon: "account_tree", group: "selection", types: ["json"], options: [choices], later: true },
  { id: "select-color", name: () => t("Color"), icon: "palette", group: "selection", types: ["string"], options: [
    { field: "presets", name: () => t("Preset colors"), type: "json" }, { field: "opacity", name: () => t("Allow opacity"), type: "boolean", width: "half" }] },
  { id: "select-icon", name: () => t("Icon"), icon: "insert_emoticon", group: "selection", types: ["string"], options: [] },
  { id: "slider", name: () => t("Slider"), icon: "linear_scale", group: "selection", types: numberTypes, options: [
    { field: "minValue", name: () => t("Minimum value"), type: "number", width: "half", default: 0 },
    { field: "maxValue", name: () => t("Maximum value"), type: "number", width: "half", default: 100 },
    { field: "stepInterval", name: () => t("Step interval"), type: "number", width: "half", default: 1 },
    { field: "alwaysShowValue", name: () => t("Always show the value"), type: "boolean", width: "half" }] },
  { id: "list", name: () => t("Repeater"), icon: "replay", group: "selection", types: ["json"], options: [
    { field: "fields", name: () => t("Fields"), type: "json" }, template,
    { field: "addLabel", name: () => t("Create button label"), type: "string", width: "half" },
    { field: "limit", name: () => t("Limit"), type: "number", width: "half" }] },
  { id: "map", name: () => t("Location"), icon: "location_on", group: "selection", types: geoTypes, options: [] },

  { id: "select-dropdown-m2o", name: () => t("Many to one"), icon: "call_merge", group: "relational", types: ["integer", "bigInteger", "uuid", "string"], special: ["m2o"], relational: "m2o",
    options: [template, enableCreate, enableSelect, filter, { field: "enableLink", name: () => t("Link to the item"), type: "boolean", width: "half" }] },
  { id: "list-o2m", name: () => t("One to many"), icon: "call_split", group: "relational", types: ["alias"], special: ["o2m"], relational: "o2m",
    options: [template, enableCreate, enableSelect, filter, { field: "layout", name: () => t("Layout"), type: "select", width: "half", choices: [
      { value: "list", text: () => t("List") }, { value: "table", text: () => t("Table") }] },
    { field: "limit", name: () => t("Items per page"), type: "number", width: "half", default: 15 }] },
  { id: "list-m2m", name: () => t("Many to many"), icon: "import_export", group: "relational", types: ["alias"], special: ["m2m"], relational: "m2m",
    options: [template, enableCreate, enableSelect, filter, { field: "layout", name: () => t("Layout"), type: "select", width: "half", choices: [
      { value: "list", text: () => t("List") }, { value: "table", text: () => t("Table") }] },
    { field: "limit", name: () => t("Items per page"), type: "number", width: "half", default: 15 }] },
  { id: "list-m2a", name: () => t("Builder (many to any)"), icon: "dashboard_customize", group: "relational", types: ["alias"], special: ["m2a"], options: [], later: true },
  { id: "list-o2m-tree-view", name: () => t("Tree view"), icon: "account_tree", group: "relational", types: ["alias"], special: ["o2m"], relational: "o2m", options: [template, enableCreate, enableSelect] },
  { id: "translations", name: () => t("Translations"), icon: "translate", group: "relational", types: ["alias"], special: ["translations"], relational: "translations", options: [
    { field: "languageField", name: () => t("Language name field"), type: "string", width: "half" },
    { field: "defaultLanguage", name: () => t("Default language"), type: "string", width: "half" },
    { field: "userLanguage", name: () => t("Use the user's language"), type: "boolean", width: "half" },
    { field: "defaultOpenSplitView", name: () => t("Open split view by default"), type: "boolean", width: "half" }] },
  { id: "file", name: () => t("File"), icon: "note_add", group: "relational", types: ["uuid"], special: ["file"], relational: "file", options: [folder] },
  { id: "file-image", name: () => t("Image"), icon: "insert_photo", group: "relational", types: ["uuid"], special: ["file"], relational: "file", options: [folder,
    { field: "crop", name: () => t("Crop to fit"), type: "boolean", default: true, width: "half" }] },
  { id: "files", name: () => t("Files"), icon: "folder_open", group: "relational", types: ["alias"], special: ["files"], relational: "files", options: [folder, template] },
  { id: "collection-item-dropdown", name: () => t("Collection item dropdown"), icon: "list_alt", group: "relational", types: ["json"], options: [
    { field: "selectedCollection", name: () => t("Collection"), type: "string" }, template, filter] },

  { id: "presentation-header", name: () => t("Header"), icon: "title", group: "presentation", types: ["alias"], special: ["alias", "no-data"], options: [
    { field: "title", name: () => t("Title"), type: "string" }, { field: "subtitle", name: () => t("Subtitle"), type: "string" }, icon, color] },
  { id: "presentation-divider", name: () => t("Divider"), icon: "remove", group: "presentation", types: ["alias"], special: ["alias", "no-data"], options: [
    { field: "title", name: () => t("Title"), type: "string" }, icon, color,
    { field: "inlineTitle", name: () => t("Inline title"), type: "boolean", width: "half" }] },
  { id: "presentation-notice", name: () => t("Notice"), icon: "info", group: "presentation", types: ["alias"], special: ["alias", "no-data"], options: [
    { field: "type", name: () => t("Type"), type: "select", width: "half", choices: [
      { value: "info", text: () => t("Info") }, { value: "success", text: () => t("Success") }, { value: "warning", text: () => t("Warning") }, { value: "danger", text: () => t("Danger") }] },
    icon, { field: "text", name: () => t("Text"), type: "text" }] },
  { id: "presentation-links", name: () => t("Buttons and links"), icon: "smart_button", group: "presentation", types: ["alias"], special: ["alias", "no-data"], options: [], later: true },

  { id: "group-accordion", name: () => t("Accordion"), icon: "horizontal_split", group: "groups", types: ["alias"], special: ["alias", "no-data", "group"], options: [
    { field: "accordionMode", name: () => t("One section open at a time"), type: "boolean", default: true, width: "half" },
    { field: "start", name: () => t("Start"), type: "select", width: "half", choices: [{ value: "closed", text: () => t("Closed") }, { value: "first", text: () => t("First open") }] }] },
  { id: "group-detail", name: () => t("Detail group"), icon: "menu_open", group: "groups", types: ["alias"], special: ["alias", "no-data", "group"], options: [
    { field: "start", name: () => t("Start"), type: "select", width: "half", choices: [{ value: "open", text: () => t("Open") }, { value: "closed", text: () => t("Closed") }] },
    { field: "headerIcon", name: () => t("Header icon"), type: "icon", width: "half" }, { field: "headerColor", name: () => t("Header color"), type: "color", width: "half" }] },
  { id: "group-raw", name: () => t("Raw group"), icon: "crop_free", group: "groups", types: ["alias"], special: ["alias", "no-data", "group"], options: [] },
  { id: "group-tabs", name: () => t("Tabs"), icon: "tab", group: "groups", types: ["alias"], special: ["alias", "no-data", "group"], options: [], later: true },

  { id: "input-hash", name: () => t("Hash"), icon: "fingerprint", group: "other", types: ["hash"], special: ["hash"], options: [placeholder,
    { field: "masked", name: () => t("Mask the value"), type: "boolean", default: true, width: "half" }] },
  { id: "select-dropdown-user", name: () => t("User"), icon: "person", group: "other", types: ["uuid"], special: ["m2o"], options: [] },
  { id: "system-language", name: () => t("Language"), icon: "language", group: "other", types: ["string"], options: [] },
];

export type DisplayDef = { id: string; name: () => string; icon: string; types: FieldType[] | "any"; options: OptionDef[] };

export const displays: DisplayDef[] = [
  { id: "raw", name: () => t("Raw value"), icon: "code", types: "any", options: [] },
  { id: "formatted-value", name: () => t("Formatted value"), icon: "text_format", types: ["string", "text", ...numberTypes], options: [
    { field: "format", name: () => t("Format numbers"), type: "boolean", width: "half" },
    { field: "prefix", name: () => t("Prefix"), type: "string", width: "half" }, { field: "suffix", name: () => t("Suffix"), type: "string", width: "half" },
    { field: "bold", name: () => t("Bold"), type: "boolean", width: "half" }, { field: "conditionalFormatting", name: () => t("Conditional colors"), type: "json" }] },
  { id: "formatted-json-value", name: () => t("Formatted JSON value"), icon: "data_object", types: ["json"], options: [{ field: "format", name: () => t("Display template"), type: "string" }] },
  { id: "hash", name: () => t("Hash"), icon: "fingerprint", types: ["hash"], options: [] },
  { id: "labels", name: () => t("Labels"), icon: "label", types: ["string", "json", "csv"], options: [choices, { field: "showAsDot", name: () => t("Show as a dot"), type: "boolean", width: "half" }] },
  { id: "boolean", name: () => t("Boolean"), icon: "check_box", types: ["boolean"], options: [
    { field: "labelOn", name: () => t("Label on"), type: "string", width: "half" }, { field: "labelOff", name: () => t("Label off"), type: "string", width: "half" },
    { field: "iconOn", name: () => t("Icon on"), type: "icon", width: "half" }, { field: "iconOff", name: () => t("Icon off"), type: "icon", width: "half" }] },
  { id: "color", name: () => t("Color"), icon: "palette", types: ["string"], options: [] },
  { id: "datetime", name: () => t("Datetime"), icon: "today", types: dateTypes, options: [
    { field: "relative", name: () => t("Relative time"), type: "boolean", width: "half" },
    { field: "format", name: () => t("Format"), type: "select", width: "half", choices: [
      { value: "long", text: () => t("Long") }, { value: "short", text: () => t("Short") }] }] },
  { id: "icon", name: () => t("Icon"), icon: "insert_emoticon", types: ["string"], options: [color] },
  { id: "image", name: () => t("Image"), icon: "insert_photo", types: ["uuid"], options: [{ field: "circle", name: () => t("Circle"), type: "boolean", width: "half" }] },
  { id: "file", name: () => t("File"), icon: "insert_drive_file", types: ["uuid"], options: [] },
  { id: "mime-type", name: () => t("MIME type"), icon: "description", types: ["string"], options: [{ field: "showAsExtension", name: () => t("Show as extension"), type: "boolean", width: "half" }] },
  { id: "filesize", name: () => t("File size"), icon: "data_usage", types: ["integer", "bigInteger"], options: [] },
  { id: "rating", name: () => t("Rating"), icon: "star", types: numberTypes, options: [] },
  { id: "related-values", name: () => t("Related values"), icon: "settings_ethernet", types: ["alias", "integer", "bigInteger", "uuid", "string"], options: [template] },
  { id: "user", name: () => t("User"), icon: "account_circle", types: ["uuid"], options: [{ field: "display", name: () => t("Show"), type: "select", choices: [
    { value: "both", text: () => t("Avatar and name") }, { value: "avatar", text: () => t("Avatar") }, { value: "name", text: () => t("Name") }] }] },
  { id: "translations", name: () => t("Translations"), icon: "translate", types: ["alias"], options: [template, { field: "languageField", name: () => t("Language field"), type: "string" }] },
  { id: "collection", name: () => t("Collection"), icon: "label", types: ["string"], options: [{ field: "icon", name: () => t("Show the icon"), type: "boolean", width: "half" }] },
];

export function interfaceById(id: string | null | undefined): InterfaceDef | undefined {
  return interfaces.find(i => i.id === id);
}

export function displayById(id: string | null | undefined): DisplayDef | undefined {
  return displays.find(d => d.id === id);
}

/** Interfaces that can edit a field of this type (and relation shape). */
export function interfacesFor(type: string, special: string[] = []): InterfaceDef[] {
  return interfaces.filter(i => i.types.includes(type as FieldType) && (type !== "alias" || (i.special ?? []).some(s => special.includes(s))));
}

export function displaysFor(type: string): DisplayDef[] {
  return displays.filter(d => d.types === "any" || d.types.includes(type as FieldType));
}

/** Option values with defaults filled in. */
export function withDefaults(defs: OptionDef[], values: Record<string, unknown> | null | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const d of defs) if (d.default !== undefined) out[d.field] = d.default;
  return { ...out, ...(values ?? {}) };
}
