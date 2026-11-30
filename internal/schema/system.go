package schema

import "strings"

// System collections (Directus directus_* → tsuzuri_*) that the query engine
// serves through their own endpoints (/users, /roles, /policies, /files,
// /folders) and that user collections relate to. They're defined in code,
// not in tsuzuri_collections, and never appear in snapshots.
//
// Secrets (password, tfa_secret, auth_data) and internal columns aren't
// listed, so no query can select, filter or sort on them.

type sysField struct {
	name, typ, dataType string
	special             []string
	nullable, readonly  bool
	hasDefault, autoKey bool
	related             string // many-to-one target
}

type sysCollection struct {
	name, icon, display string
	fields              []sysField
	// one-to-many aliases: alias field → many collection.field
	aliases map[string][2]string
}

func field(name, typ string, opts ...string) sysField {
	dt := map[string]string{"uuid": "uuid", "string": "text", "text": "text", "boolean": "boolean", "integer": "integer",
		"bigInteger": "bigint", "timestamp": "timestamp with time zone", "json": "jsonb", "csv": "text[]", "hash": "text"}[typ]
	sf := sysField{name: name, typ: typ, dataType: dt, nullable: true}
	for _, o := range opts {
		switch {
		case o == "required":
			sf.nullable = false
		case o == "readonly":
			sf.readonly = true
		case o == "default":
			sf.hasDefault = true
		case o == "autokey":
			sf.autoKey = true
		case strings.HasPrefix(o, "->"):
			sf.related = o[2:]
		default:
			sf.special = append(sf.special, o)
		}
	}
	return sf
}

var systemCollections = []sysCollection{
	{name: "tsuzuri_users", icon: "people_alt", display: "{{first_name}} {{last_name}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("first_name", "string"), field("last_name", "string"), field("email", "string"),
		field("location", "string"), field("title", "string"), field("description", "text"),
		field("tags", "json", "cast-json"), field("avatar", "uuid", "->tsuzuri_files"),
		field("language", "string"), field("text_direction", "string", "required", "default"),
		field("appearance", "string"), field("theme_light", "string"), field("theme_dark", "string"),
		field("theme_light_overrides", "json", "cast-json"), field("theme_dark_overrides", "json", "cast-json"),
		field("email_notifications", "boolean", "cast-boolean", "required", "default"),
		field("status", "string", "required", "default"), field("role", "uuid", "->tsuzuri_roles"),
		field("provider", "string", "required", "default"), field("external_identifier", "string"),
		field("last_access", "timestamp", "readonly"), field("last_page", "string"),
		field("created_at", "timestamp", "required", "default", "readonly"),
	}},
	{name: "tsuzuri_roles", icon: "supervised_user_circle", display: "{{name}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("name", "string", "required"), field("icon", "string", "required", "default"), field("description", "text"),
		field("parent", "uuid", "->tsuzuri_roles"),
	}, aliases: map[string][2]string{"users": {"tsuzuri_users", "role"}, "children": {"tsuzuri_roles", "parent"},
		"policies": {"tsuzuri_access", "role"}}},
	{name: "tsuzuri_policies", icon: "badge", display: "{{name}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("name", "string", "required"), field("icon", "string", "required", "default"), field("description", "text"),
		field("ip_access", "csv", "cast-csv"), field("enforce_tfa", "boolean", "cast-boolean", "required", "default"),
		field("admin_access", "boolean", "cast-boolean", "required", "default"),
		field("app_access", "boolean", "cast-boolean", "required", "default"),
	}, aliases: map[string][2]string{"permissions": {"tsuzuri_permissions", "policy"}, "roles": {"tsuzuri_access", "policy"}}},
	{name: "tsuzuri_access", icon: "admin_panel_settings", display: "{{policy}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("role", "uuid", "->tsuzuri_roles"), field("user", "uuid", "->tsuzuri_users"),
		field("policy", "uuid", "required", "->tsuzuri_policies"), field("sort", "integer"),
	}},
	{name: "tsuzuri_permissions", icon: "gpp_good", display: "{{collection}} {{action}}", fields: []sysField{
		field("id", "integer", "required", "default", "readonly", "autokey"),
		field("policy", "uuid", "required", "->tsuzuri_policies"), field("collection", "string", "required"),
		field("action", "string", "required"), field("permissions", "json", "cast-json"),
		field("validation", "json", "cast-json"), field("presets", "json", "cast-json"),
		field("fields", "csv", "cast-csv"),
	}},
	{name: "tsuzuri_translations", icon: "translate", display: "{{key}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("key", "string", "required"), field("language", "string", "required"), field("value", "text", "required"),
	}},
	{name: "tsuzuri_presets", icon: "bookmark", display: "{{bookmark}}", fields: []sysField{
		field("id", "integer", "required", "default", "readonly", "autokey"),
		field("bookmark", "string"), field("user", "uuid", "->tsuzuri_users"), field("role", "uuid", "->tsuzuri_roles"),
		field("collection", "string", "required"), field("search", "string"),
		field("layout", "string", "required", "default"), field("layout_query", "json", "cast-json"),
		field("layout_options", "json", "cast-json"), field("refresh_interval", "integer"),
		field("filter", "json", "cast-json"), field("icon", "string", "required", "default"), field("color", "string"),
	}},
	{name: "tsuzuri_folders", icon: "folder", display: "{{name}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("name", "string", "required"), field("parent", "uuid", "->tsuzuri_folders"),
	}},
	{name: "tsuzuri_files", icon: "folder", display: "{{title}}", fields: []sysField{
		field("id", "uuid", "uuid", "required", "default", "readonly"),
		field("storage", "string", "required", "default", "readonly"), field("filename_disk", "string", "readonly"),
		field("filename_download", "string", "required", "default"), field("title", "string"), field("type", "string", "readonly"),
		field("folder", "uuid", "->tsuzuri_folders"),
		field("uploaded_by", "uuid", "user-created", "readonly", "->tsuzuri_users"),
		field("created_on", "timestamp", "date-created", "required", "default", "readonly"),
		field("modified_by", "uuid", "user-updated", "readonly", "->tsuzuri_users"),
		field("modified_on", "timestamp", "date-updated", "required", "default", "readonly"),
		field("charset", "string", "readonly"), field("filesize", "bigInteger", "readonly"),
		field("width", "integer", "readonly"), field("height", "integer", "readonly"), field("duration", "integer", "readonly"),
		field("embed", "string"), field("description", "text"), field("location", "text"),
		field("tags", "json", "cast-json"), field("metadata", "json", "cast-json", "readonly"),
		field("focal_point_x", "integer"), field("focal_point_y", "integer"),
		field("tus_id", "string", "readonly"), field("tus_data", "json", "cast-json", "readonly"),
		field("uploaded_on", "timestamp", "readonly"), field("checksum", "string", "readonly"),
	}},
}

// SystemEndpoints maps system collections to their REST paths.
var SystemEndpoints = map[string]string{
	"tsuzuri_users": "users", "tsuzuri_roles": "roles", "tsuzuri_policies": "policies",
	"tsuzuri_files": "files", "tsuzuri_folders": "folders", "tsuzuri_access": "access",
	"tsuzuri_permissions": "permissions", "tsuzuri_translations": "translations",
	"tsuzuri_presets": "presets",
}

// IsSystem reports whether a collection name is reserved for the system.
func IsSystem(collection string) bool { return strings.HasPrefix(collection, "tsuzuri_") }

// WithSystem returns s plus the system collections, for the query engine.
// s itself isn't changed.
func WithSystem(s *Snapshot) *Snapshot {
	out := *s
	out.Collections = append([]Collection{}, s.Collections...)
	out.Fields = append([]Field{}, s.Fields...)
	out.Relations = append([]Relation{}, s.Relations...)
	for _, c := range systemCollections {
		icon, display := c.icon, c.display
		out.Collections = append(out.Collections, Collection{Collection: c.name,
			Meta:   &CollectionMeta{Collection: c.name, Icon: &icon, DisplayTemplate: &display, Hidden: true, Collapse: "open", Accountability: ptr("all")},
			Schema: &CollectionSchema{Name: c.name}})
		for i, sf := range c.fields {
			sort := i + 1
			fd := Field{Collection: c.name, Field: sf.name, Type: sf.typ,
				Meta: &FieldMeta{Collection: c.name, Field: sf.name, Special: sf.special, Readonly: sf.readonly, Sort: &sort, Searchable: true},
				Schema: &FieldSchema{Name: sf.name, Table: c.name, DataType: sf.dataType, IsNullable: sf.nullable,
					IsPrimaryKey: sf.name == "id", HasAutoIncrement: sf.autoKey}}
			if sf.hasDefault {
				fd.Schema.DefaultValue = "default"
			}
			out.Fields = append(out.Fields, fd)
			if sf.related != "" {
				rel := sf.related
				out.Relations = append(out.Relations, Relation{Collection: c.name, Field: sf.name, RelatedCollection: &rel,
					Meta: &RelationMeta{ManyCollection: c.name, ManyField: sf.name, OneCollection: &rel, OneDeselectAction: "nullify"}})
			}
		}
	}
	// Aliases after every relation exists: they can point at later collections.
	for _, c := range systemCollections {
		for alias, many := range c.aliases {
			out.Fields = append(out.Fields, Field{Collection: c.name, Field: alias, Type: "alias",
				Meta: &FieldMeta{Collection: c.name, Field: alias, Special: []string{"o2m"}}})
			for i := range out.Relations {
				r := &out.Relations[i]
				if r.Collection == many[0] && r.Field == many[1] && r.Meta != nil {
					a := alias
					r.Meta.OneField = &a
				}
			}
		}
	}
	return &out
}
