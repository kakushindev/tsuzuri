package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"tsuzuri/contracts"
	"tsuzuri/internal/content"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
)

// liveSpec builds contracts/live.json for one caller per request: the
// operations their credential may invoke, concrete item paths and schemas for
// exactly the collections and fields their policies make readable, and only
// the components those reference.
type liveSpec struct {
	raw    []byte
	access map[string]map[string]access // copy of the routes gate (routes itself refers to the spec handler)
}

// Representative principals: routes gate on credential kind and the admin role only.
var specClasses = []identity.Principal{
	{Kind: identity.KindAnonymous},
	{Kind: identity.KindToken, Role: identity.RoleAdmin},
	{Kind: identity.KindSession, Role: identity.RoleEditor},
	{Kind: identity.KindSession, Role: identity.RoleAdmin},
}

// specProbe exercises every field shape so a broken template fails at startup.
var specProbe = enrollment.Schema{Collections: []enrollment.Collection{
	{Name: "probe", PrimaryKey: "id", Fields: []enrollment.Field{
		{Name: "id", Type: "integer"}, {Name: "title", Type: "string"}, {Name: "at", Type: "datetime"},
		{Name: "owner", Type: "uuid", Widget: "relation", TargetCollection: "owner"},
		{Name: "tags", Type: "relation-list", Widget: "multi-relation", TargetCollection: "owner"},
	}},
	{Name: "owner", PrimaryKey: "id", Fields: []enrollment.Field{{Name: "id", Type: "uuid"}, {Name: "data", Type: "json"}}},
}}

func newLiveSpec() (*liveSpec, error) {
	s := &liveSpec{raw: contracts.Live(), access: make(map[string]map[string]access, len(routes))}
	for route, ops := range routes {
		s.access[route] = make(map[string]access, len(ops))
		for method, op := range ops {
			s.access[route][method] = op.access
		}
	}
	for _, p := range specClasses {
		for _, schema := range []enrollment.Schema{{}, specProbe} {
			if _, err := s.build(p, schema); err != nil {
				return nil, fmt.Errorf("live contract: %w", err)
			}
		}
	}
	return s, nil
}

const (
	itemsRoute = "/api/v1/items/{collection}"
	itemRoute  = "/api/v1/items/{collection}/{id}"
)

var operationKeys = map[string]bool{"get": true, "put": true, "post": true, "delete": true, "options": true, "head": true, "patch": true, "trace": true}

// build keeps the operations p may call (undocumented routes fail closed),
// replaces the item templates by one concrete path pair per readable
// collection, and prunes components no kept operation reaches.
func (s *liveSpec) build(p identity.Principal, schema enrollment.Schema) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(s.raw, &doc); err != nil {
		return nil, err
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return nil, errors.New("paths must be an object")
	}
	kept := map[string]any{}
	for route, raw := range paths {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("path %s must be an object", route)
		}
		out, visible := map[string]any{}, false
		for key, v := range item {
			if !operationKeys[key] {
				out[key] = v
				continue
			}
			if gate, ok := s.access[route][strings.ToUpper(key)]; ok && gate.permits(p) {
				out[key], visible = v, true
			}
		}
		if visible {
			kept[route] = out
		}
	}
	components, _ := doc["components"].(map[string]any)
	if err := expandItems(kept, components, schema); err != nil {
		return nil, err
	}
	if err := expandDrafts(kept, components, schema); err != nil {
		return nil, err
	}
	doc["paths"] = kept
	delete(doc, "components")
	refs, schemes := map[string]bool{}, map[string]bool{}
	collectRefs(doc, refs, schemes)
	reached := map[string]map[string]any{}
	for pending := true; pending; {
		pending = false
		for ref := range refs {
			kind, name, ok := strings.Cut(strings.TrimPrefix(ref, "#/components/"), "/")
			if !strings.HasPrefix(ref, "#/components/") || !ok || strings.Contains(name, "/") {
				return nil, fmt.Errorf("unsupported reference %q", ref)
			}
			if _, done := reached[kind][name]; done {
				continue
			}
			group, _ := components[kind].(map[string]any)
			target, ok := group[name]
			if !ok {
				return nil, fmt.Errorf("unresolved reference %q", ref)
			}
			if reached[kind] == nil {
				reached[kind] = map[string]any{}
			}
			reached[kind][name] = target
			collectRefs(target, refs, schemes)
			pending = true
		}
	}
	for name := range schemes {
		group, _ := components["securitySchemes"].(map[string]any)
		scheme, ok := group[name]
		if !ok {
			return nil, fmt.Errorf("unknown security scheme %q", name)
		}
		if reached["securitySchemes"] == nil {
			reached["securitySchemes"] = map[string]any{}
		}
		reached["securitySchemes"][name] = scheme
	}
	if len(reached) != 0 {
		doc["components"] = reached
	}
	return json.Marshal(doc)
}

// collectRefs records local $ref targets and names used in security requirements.
func collectRefs(v any, refs, schemes map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if s, ok := child.(string); ok && k == "$ref" {
				refs[s] = true
				continue
			}
			if list, ok := child.([]any); ok && k == "security" {
				for _, req := range list {
					if m, ok := req.(map[string]any); ok {
						for name := range m {
							schemes[name] = true
						}
					}
				}
				continue
			}
			collectRefs(child, refs, schemes)
		}
	case []any:
		for _, child := range t {
			collectRefs(child, refs, schemes)
		}
	}
}

const (
	itemSchemaRef = "#/components/schemas/Item"
	paramPrefix   = "#/components/parameters/"
)

// expandItems replaces the templated item routes in paths by concrete ones
// for each collection of schema and adds an Item_<name> schema per collection.
// The templates themselves are never served.
func expandItems(paths, components map[string]any, schema enrollment.Schema) error {
	list, _ := paths[itemsRoute].(map[string]any)
	detail, _ := paths[itemRoute].(map[string]any)
	delete(paths, itemsRoute)
	delete(paths, itemRoute)
	if list == nil && detail == nil {
		return nil
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		return errors.New("components.schemas must be an object")
	}
	byName := make(map[string]*enrollment.Collection, len(schema.Collections))
	for i := range schema.Collections {
		byName[schema.Collections[i].Name] = &schema.Collections[i]
	}
	for i := range schema.Collections {
		c := &schema.Collections[i]
		component := "Item_" + c.Name
		if _, clash := schemas[component]; clash {
			return fmt.Errorf("component %s already exists", component)
		}
		schemas[component] = itemSchema(c, byName)
		concrete := []struct {
			route string
			tmpl  map[string]any
		}{{"/api/v1/items/" + c.Name, list}}
		// Detail needs a readable primary key; without it content answers 403.
		if c.PrimaryKey != "" {
			concrete = append(concrete, struct {
				route string
				tmpl  map[string]any
			}{"/api/v1/items/" + c.Name + "/{id}", detail})
		}
		for _, x := range concrete {
			if x.tmpl == nil {
				continue
			}
			item, err := concretePath(x.tmpl, c, byName, "#/components/schemas/"+component)
			if err != nil {
				return fmt.Errorf("%s: %w", x.route, err)
			}
			if _, clash := paths[x.route]; clash {
				return fmt.Errorf("path %s already exists", x.route)
			}
			paths[x.route] = item
		}
	}
	return nil
}
func expandDrafts(paths, components map[string]any, schema enrollment.Schema) error {
	templates := []struct {
		key, suffix string
		publish     bool
	}{
		{draftsRoute, "/drafts", false},
		{draftRoute, "/drafts/{id}", false},
		{publishRoute, "/drafts/{id}/publish", true},
		{unpublishRoute, "/drafts/{id}/unpublish", true},
	}
	rawTemplates := make(map[string]map[string]any, len(templates))
	for _, template := range templates {
		rawTemplates[template.key], _ = paths[template.key].(map[string]any)
		delete(paths, template.key)
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		return errors.New("components.schemas must be an object")
	}
	baseDraft := schemas["Draft"]
	for i := range schema.Collections {
		c := &schema.Collections[i]
		if !c.Editorial {
			continue
		}
		props := map[string]any{}
		for _, f := range c.Fields {
			if !f.Writable || f.Type == "relation-list" {
				continue
			}
			props[f.Name] = nullable(scalarSchema(f.Type), f.Nullable)
		}
		if len(props) == 0 {
			continue
		}
		valuesName, draftName := "DraftValues_"+c.Name, "Draft_"+c.Name
		schemas[valuesName] = map[string]any{"type": "object", "additionalProperties": false, "properties": props}
		draftCopy, err := deepCopy(baseDraft)
		if err != nil {
			return err
		}
		replaceRef(draftCopy, "#/components/schemas/DraftValues", "#/components/schemas/"+valuesName)
		schemas[draftName] = draftCopy
		for _, template := range templates {
			if template.publish && !c.Publish {
				continue
			}
			raw := rawTemplates[template.key]
			if raw == nil {
				continue
			}
			copied, err := deepCopy(raw)
			if err != nil {
				return err
			}
			replaceRef(copied, "#/components/schemas/Draft", "#/components/schemas/"+draftName)
			replaceRef(copied, "#/components/schemas/DraftValues", "#/components/schemas/"+valuesName)
			item := copied.(map[string]any)
			for key, rawOperation := range item {
				if !operationKeys[key] {
					continue
				}
				op := rawOperation.(map[string]any)
				op["operationId"] = op["operationId"].(string) + "_" + c.Name
				params, _ := op["parameters"].([]any)
				filtered := make([]any, 0, len(params))
				for _, rawParam := range params {
					param, _ := rawParam.(map[string]any)
					if param["$ref"] != paramPrefix+"Collection" {
						filtered = append(filtered, rawParam)
					}
				}
				op["parameters"] = filtered
			}
			paths["/api/v1/studio/"+c.Name+template.suffix] = item
		}
	}
	return nil
}

func replaceRef(v any, from, to string) {
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "$ref" && child == from {
				value[key] = to
			} else {
				replaceRef(child, from, to)
			}
		}
	case []any:
		for _, child := range value {
			replaceRef(child, from, to)
		}
	}
}

// concretePath copies a template path item for one collection, enumerating
// its field-valued parameters and pointing item schemas at its component.
func concretePath(tmpl map[string]any, c *enrollment.Collection, byName map[string]*enrollment.Collection, component string) (map[string]any, error) {
	copied, err := deepCopy(tmpl)
	if err != nil {
		return nil, err
	}
	item := copied.(map[string]any)
	retarget(item, component)
	for key, raw := range item {
		if !operationKeys[key] {
			continue
		}
		op, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("operation must be an object")
		}
		id, _ := op["operationId"].(string)
		if id == "" {
			return nil, errors.New("operation without operationId")
		}
		op["operationId"] = id + "_" + c.Name
		params, _ := op["parameters"].([]any)
		out := make([]any, 0, len(params))
		for _, rawParam := range params {
			param, _ := rawParam.(map[string]any)
			ref, _ := param["$ref"].(string)
			name, isParam := strings.CutPrefix(ref, paramPrefix)
			if !isParam {
				out = append(out, rawParam)
				continue
			}
			replaced, keep := itemParameter(name, c, byName)
			switch {
			case replaced != nil:
				out = append(out, replaced)
			case keep:
				out = append(out, rawParam)
			}
		}
		op["parameters"] = out
	}
	return item, nil
}

// itemParameter returns an inline parameter for templated names, or keep for
// parameters that do not depend on the collection. Parameters the collection
// cannot use (nothing sortable, expandable, filterable or searchable) are dropped.
func itemParameter(name string, c *enrollment.Collection, byName map[string]*enrollment.Collection) (map[string]any, bool) {
	list := func(param string, values []string, max int, description string) map[string]any {
		if len(values) == 0 {
			return nil
		}
		s := map[string]any{"type": "array", "uniqueItems": true, "minItems": 1, "items": map[string]any{"type": "string", "enum": values}}
		if max > 0 {
			s["maxItems"] = max
		}
		return map[string]any{"name": param, "in": "query", "style": "form", "explode": false, "description": description, "schema": s}
	}
	var fields, sortable, expandable []string
	filters := map[string]any{}
	searchable := false
	for _, f := range c.Fields {
		fields = append(fields, f.Name)
		if f.TargetCollection != "" {
			expandable = append(expandable, f.Name)
		} else if sortableType(f.Type) {
			sortable = append(sortable, f.Name, "-"+f.Name)
		}
		if f.TargetCollection == "" && f.Type == "string" {
			searchable = true
		}
		if ops := content.Operators(f); len(ops) != 0 {
			props := map[string]any{}
			for _, op := range ops {
				switch op {
				case "in":
					props[op] = map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"type": "string"}}
				case "is_null", "not_null":
					props[op] = map[string]any{"type": "string", "enum": []any{"", "true"}}
				default:
					props[op] = map[string]any{"type": "string"}
				}
			}
			filters[f.Name] = map[string]any{"type": "object", "additionalProperties": false, "properties": props}
		}
	}
	switch name {
	case "Collection":
		return nil, false
	case "ItemId":
		return map[string]any{"name": "id", "in": "path", "required": true, "schema": idSchema(c)}, false
	case "Fields":
		return list("fields", fields, 0, "Readable fields to return; default all."), false
	case "Sort":
		return list("sort", sortable, 4, "Sort keys, '-' for descending; the primary key is always the final tiebreaker."), false
	case "Expand":
		return list("expand", expandable, 8, "Relations to expand one level deep."), false
	case "Filter":
		if len(filters) == 0 {
			return nil, false
		}
		return map[string]any{"name": "filter", "in": "query", "style": "deepObject", "explode": true,
			"description": "filter[field][op]=value; repeat for in.",
			"schema":      map[string]any{"type": "object", "additionalProperties": false, "properties": filters}}, false
	case "Search":
		return nil, searchable
	}
	return nil, true
}

func sortableType(t string) bool {
	switch t {
	case "integer", "number", "bigint-string", "decimal-string", "string", "uuid", "boolean", "date", "time", "datetime":
		return true
	}
	return false
}

// scalarSchema is the JSON Schema of a non-null value of a field type.
func scalarSchema(t string) map[string]any {
	switch t {
	case "integer":
		return map[string]any{"type": "integer"}
	case "number":
		return map[string]any{"type": "number"}
	case "bigint-string":
		return map[string]any{"type": "string", "pattern": "^-?[0-9]+$"}
	case "decimal-string", "string", "time":
		return map[string]any{"type": "string"}
	case "uuid":
		return map[string]any{"type": "string", "format": "uuid"}
	case "boolean":
		return map[string]any{"type": "boolean"}
	case "date":
		return map[string]any{"type": "string", "format": "date"}
	case "datetime":
		return map[string]any{"type": "string", "format": "date-time"}
	}
	return map[string]any{} // json: any value
}

// nullable widens a scalar schema with null when the column admits NULL.
func nullable(s map[string]any, admitsNull bool) map[string]any {
	if t, ok := s["type"].(string); ok && admitsNull {
		s["type"] = []any{t, "null"}
	}
	return s
}

// idSchema is the type of a collection's identity; an unreadable primary key
// is still addressable by its string form.
func idSchema(c *enrollment.Collection) map[string]any {
	if c != nil && c.PrimaryKey != "" {
		for _, f := range c.Fields {
			if f.Name == c.PrimaryKey {
				return scalarSchema(f.Type)
			}
		}
	}
	return map[string]any{"type": "string"}
}

// expandedSchema is a related row expanded one level: its readable non-relation fields.
func expandedSchema(target *enrollment.Collection) map[string]any {
	props := map[string]any{}
	if target != nil {
		for _, f := range target.Fields {
			if f.TargetCollection == "" {
				props[f.Name] = nullable(scalarSchema(f.Type), f.Nullable)
			}
		}
	}
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props}
}

func itemSchema(c *enrollment.Collection, byName map[string]*enrollment.Collection) map[string]any {
	props := make(map[string]any, len(c.Fields))
	for _, f := range c.Fields {
		target := byName[f.TargetCollection]
		switch {
		case f.TargetCollection != "" && f.Type == "relation-list":
			props[f.Name] = map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"items", "hasMore"},
				"description": "Visible related rows ordered by primary key, at most 20.",
				"properties": map[string]any{
					"items":   map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"oneOf": []any{idSchema(target), expandedSchema(target)}}},
					"hasMore": map[string]any{"type": "boolean"},
				},
			}
		case f.TargetCollection != "":
			id := scalarSchema(f.Type)
			props[f.Name] = map[string]any{
				"type":        []any{id["type"], "object", "null"},
				"description": "Related id, or the related row when expanded; null when unset or not visible.",
				"oneOf":       []any{id, expandedSchema(target), map[string]any{"type": "null"}},
			}
		default:
			props[f.Name] = nullable(scalarSchema(f.Type), f.Nullable)
		}
	}
	return map[string]any{"type": "object", "additionalProperties": false, "x-tsuzuri-collection": c.Name, "properties": props}
}

// retarget points generic item schema references at a collection's component.
func retarget(v any, component string) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if s, ok := child.(string); ok && k == "$ref" && s == itemSchemaRef {
				t[k] = component
				continue
			}
			retarget(child, component)
		}
	case []any:
		for _, child := range t {
			retarget(child, component)
		}
	}
}

func deepCopy(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	return out, json.Unmarshal(b, &out)
}
