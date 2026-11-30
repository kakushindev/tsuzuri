package schema

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Schema edits for the reference-style /collections, /fields and /relations
// endpoints (PRD MOD-1..3). Each edit changes a copy of the current
// snapshot; the caller applies the result with Apply and Options.Lenient,
// since column details the database derives (data_type, lengths) aren't
// part of the request.

// EditError is a request problem: Status is 400, 404 or 409.
type EditError struct {
	Status int
	Msg    string
}

func (e *EditError) Error() string { return e.Msg }

func bad(format string, a ...any) error      { return &EditError{400, fmt.Sprintf(format, a...)} }
func missing(format string, a ...any) error  { return &EditError{404, fmt.Sprintf(format, a...)} }
func conflict(format string, a ...any) error { return &EditError{409, fmt.Sprintf(format, a...)} }

func (s *Snapshot) collection(name string) *Collection {
	for i := range s.Collections {
		if s.Collections[i].Collection == name {
			return &s.Collections[i]
		}
	}
	return nil
}

func (s *Snapshot) field(collection, name string) *Field {
	for i := range s.Fields {
		if s.Fields[i].Collection == collection && s.Fields[i].Field == name {
			return &s.Fields[i]
		}
	}
	return nil
}

func (s *Snapshot) relation(collection, field string) *Relation {
	for i := range s.Relations {
		if s.Relations[i].Collection == collection && s.Relations[i].Field == field {
			return &s.Relations[i]
		}
	}
	return nil
}

// merge copies the keys present in patch (raw JSON object) onto dst.
func merge[T any](dst *T, patch json.RawMessage) error {
	if len(patch) == 0 || string(patch) == "null" {
		return nil
	}
	base, err := json.Marshal(dst)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(base, &m); err != nil || m == nil {
		m = map[string]any{}
	}
	var p map[string]any
	if err := json.Unmarshal(patch, &p); err != nil {
		return bad("expected an object: %v", err)
	}
	for k, v := range p {
		m[k] = v
	}
	out, _ := json.Marshal(m)
	return json.Unmarshal(out, dst)
}

// Defaults match the tsuzuri_collections and tsuzuri_fields column defaults.
func newCollectionMeta(name string) *CollectionMeta {
	return &CollectionMeta{Collection: name, Collapse: "open", ArchiveAppFilter: true, Accountability: ptr("all")}
}

func newFieldMeta(collection, field string) *FieldMeta {
	return &FieldMeta{Collection: collection, Field: field, Width: ptr("full"), Searchable: true}
}

func normalizeFieldMeta(m *FieldMeta) {
	if m.Width == nil {
		m.Width = ptr("full")
	}
}

// NewCollection is the body of POST /collections.
type NewCollection struct {
	Collection string          `json:"collection"`
	Meta       json.RawMessage `json:"meta"`
	Schema     json.RawMessage `json:"schema"` // null or absent: a folder
	Fields     []FieldInput    `json:"fields"`
}

// FieldInput is the body of POST /fields/{collection} (and PATCH).
type FieldInput struct {
	Field  string          `json:"field"`
	Type   string          `json:"type"`
	Meta   json.RawMessage `json:"meta"`
	Schema json.RawMessage `json:"schema"`
}

// AddCollection adds a collection. A table collection without fields gets
// The reference default primary key: an auto-increment integer "id".
func (s *Snapshot) AddCollection(in NewCollection) error {
	if s.collection(in.Collection) != nil {
		return conflict("collection %q already exists", in.Collection)
	}
	c := Collection{Collection: in.Collection, Meta: newCollectionMeta(in.Collection)}
	if err := merge(c.Meta, in.Meta); err != nil {
		return err
	}
	c.Meta.Collection = in.Collection
	folder := len(in.Schema) == 0 || string(in.Schema) == "null"
	if !folder {
		c.Schema = &CollectionSchema{Name: in.Collection}
	}
	if folder && len(in.Fields) > 0 {
		return bad("folder collections can't have fields")
	}
	if c.Meta.Group != nil && s.collection(*c.Meta.Group) == nil {
		return bad("group %q doesn't exist", *c.Meta.Group)
	}
	s.Collections = append(s.Collections, c)
	fields := in.Fields
	if !folder && len(fields) == 0 {
		fields = []FieldInput{{Field: "id", Type: "integer",
			Meta:   json.RawMessage(`{"hidden":true,"interface":"input","readonly":true}`),
			Schema: json.RawMessage(`{"is_primary_key":true,"has_auto_increment":true}`)}}
	}
	for _, f := range fields {
		if err := s.AddField(in.Collection, f); err != nil {
			return err
		}
	}
	return nil
}

// UpdateCollection merges meta changes.
func (s *Snapshot) UpdateCollection(name string, meta json.RawMessage) error {
	c := s.collection(name)
	if c == nil {
		return missing("collection %q doesn't exist", name)
	}
	if c.Meta == nil {
		c.Meta = newCollectionMeta(name)
	}
	if err := merge(c.Meta, meta); err != nil {
		return err
	}
	c.Meta.Collection = name
	if c.Meta.Group != nil && (*c.Meta.Group == name || s.collection(*c.Meta.Group) == nil) {
		return bad("group %q isn't a valid parent", *c.Meta.Group)
	}
	return nil
}

// DeleteCollection removes a collection with its fields and every relation
// from or to it (alias fields on the other side go too). Child collections
// move to the top level.
func (s *Snapshot) DeleteCollection(name string) error {
	if s.collection(name) == nil {
		return missing("collection %q doesn't exist", name)
	}
	var aliases [][2]string // o2m aliases on the other side
	s.Relations = slices.DeleteFunc(s.Relations, func(r Relation) bool {
		touches := r.Collection == name || (r.RelatedCollection != nil && *r.RelatedCollection == name)
		if !touches {
			return false
		}
		if r.Meta != nil && r.Meta.OneField != nil && r.RelatedCollection != nil {
			aliases = append(aliases, [2]string{*r.RelatedCollection, *r.Meta.OneField})
		}
		if r.Collection != name {
			// The many side keeps its column but loses the constraint.
			if f := s.field(r.Collection, r.Field); f != nil && f.Schema != nil {
				f.Schema.ForeignKeyTable, f.Schema.ForeignKeyColumn = nil, nil
			}
		}
		return true
	})
	s.Fields = slices.DeleteFunc(s.Fields, func(f Field) bool {
		return f.Collection == name || slices.Contains(aliases, [2]string{f.Collection, f.Field})
	})
	s.Collections = slices.DeleteFunc(s.Collections, func(c Collection) bool { return c.Collection == name })
	for i := range s.Collections {
		if m := s.Collections[i].Meta; m != nil && m.Group != nil && *m.Group == name {
			m.Group = nil
		}
	}
	return nil
}

// AddField adds a field. Alias types (alias, and presentation or relational
// aliases) have no column; everything else gets one.
func (s *Snapshot) AddField(collection string, in FieldInput) error {
	c := s.collection(collection)
	if c == nil {
		return missing("collection %q doesn't exist", collection)
	}
	if s.field(collection, in.Field) != nil {
		return conflict("field %s.%s already exists", collection, in.Field)
	}
	if in.Type == "" {
		return bad("field %s.%s needs a type", collection, in.Field)
	}
	f := Field{Collection: collection, Field: in.Field, Type: in.Type, Meta: newFieldMeta(collection, in.Field)}
	if err := merge(f.Meta, in.Meta); err != nil {
		return err
	}
	f.Meta.Collection, f.Meta.Field = collection, in.Field
	normalizeFieldMeta(f.Meta)
	if in.Type != "alias" {
		if c.Schema == nil {
			return bad("folder collections can't have fields")
		}
		f.Schema = &FieldSchema{IsNullable: true}
		if err := merge(f.Schema, in.Schema); err != nil {
			return err
		}
		f.Schema.Name, f.Schema.Table = in.Field, collection
		if f.Schema.IsPrimaryKey {
			f.Schema.IsNullable = false
		}
		if dt, ok := columnType(f); ok {
			f.Schema.DataType = dt
		} else if in.Type != "unknown" {
			return bad("field %s.%s: unsupported type %s", collection, in.Field, in.Type)
		}
	}
	if f.Meta.Sort == nil {
		n := 1
		for _, o := range s.Fields {
			if o.Collection == collection && o.Meta != nil && o.Meta.Sort != nil && *o.Meta.Sort >= n {
				n = *o.Meta.Sort + 1
			}
		}
		f.Meta.Sort = &n
	}
	s.Fields = append(s.Fields, f)
	return nil
}

// UpdateField merges meta and schema changes and may change the type.
func (s *Snapshot) UpdateField(collection, name string, in FieldInput) error {
	f := s.field(collection, name)
	if f == nil {
		return missing("field %s.%s doesn't exist", collection, name)
	}
	if in.Type != "" && in.Type != f.Type {
		if (in.Type == "alias") != (f.Type == "alias") {
			return bad("can't turn field %s.%s into or out of an alias", collection, name)
		}
		f.Type = in.Type
	}
	if f.Meta == nil {
		f.Meta = newFieldMeta(collection, name)
	}
	if err := merge(f.Meta, in.Meta); err != nil {
		return err
	}
	f.Meta.Collection, f.Meta.Field = collection, name
	normalizeFieldMeta(f.Meta)
	if f.Schema != nil {
		if err := merge(f.Schema, in.Schema); err != nil {
			return err
		}
		f.Schema.Name, f.Schema.Table = name, collection
		if dt, ok := columnType(*f); ok {
			f.Schema.DataType = dt
		}
	} else if len(in.Schema) > 0 && string(in.Schema) != "null" {
		return bad("alias field %s.%s has no column", collection, name)
	}
	return nil
}

// DeleteField removes a field and its relations (and the alias on the other
// side of a many-to-one).
func (s *Snapshot) DeleteField(collection, name string) error {
	f := s.field(collection, name)
	if f == nil {
		return missing("field %s.%s doesn't exist", collection, name)
	}
	if f.Schema != nil && f.Schema.IsPrimaryKey {
		return bad("the primary key can't be deleted; delete the collection instead")
	}
	var alias [2]string
	s.Relations = slices.DeleteFunc(s.Relations, func(r Relation) bool {
		if r.Collection == collection && r.Field == name {
			if r.Meta != nil && r.Meta.OneField != nil && r.RelatedCollection != nil {
				alias = [2]string{*r.RelatedCollection, *r.Meta.OneField}
			}
			return true
		}
		return false
	})
	// An o2m alias: unlink it from its relation.
	for i := range s.Relations {
		r := &s.Relations[i]
		if r.Meta != nil && r.Meta.OneField != nil && *r.Meta.OneField == name && r.RelatedCollection != nil && *r.RelatedCollection == collection {
			r.Meta.OneField = nil
		}
	}
	s.Fields = slices.DeleteFunc(s.Fields, func(x Field) bool {
		return (x.Collection == collection && x.Field == name) || (x.Collection == alias[0] && x.Field == alias[1])
	})
	return nil
}

// RelationInput is the body of POST /relations and PATCH /relations/{c}/{f}.
type RelationInput struct {
	Collection        string          `json:"collection"`
	Field             string          `json:"field"`
	RelatedCollection *string         `json:"related_collection"`
	Meta              json.RawMessage `json:"meta"`
	Schema            json.RawMessage `json:"schema"`
}

// AddRelation links collection.field to related_collection's primary key
// with a foreign key (ON DELETE SET NULL unless the schema says otherwise).
// Without related_collection it's a many-to-any relation, which has no
// constraint.
func (s *Snapshot) AddRelation(in RelationInput) error {
	f := s.field(in.Collection, in.Field)
	if f == nil {
		return missing("field %s.%s doesn't exist", in.Collection, in.Field)
	}
	if s.relation(in.Collection, in.Field) != nil {
		return conflict("field %s.%s already has a relation", in.Collection, in.Field)
	}
	r := Relation{Collection: in.Collection, Field: in.Field, RelatedCollection: in.RelatedCollection,
		Meta: &RelationMeta{ManyCollection: in.Collection, ManyField: in.Field, OneCollection: in.RelatedCollection, OneDeselectAction: "nullify"}}
	if err := merge(r.Meta, in.Meta); err != nil {
		return err
	}
	r.Meta.ManyCollection, r.Meta.ManyField, r.Meta.OneCollection = in.Collection, in.Field, in.RelatedCollection
	if in.RelatedCollection != nil {
		target := *in.RelatedCollection
		var pk *Field
		if IsSystem(target) {
			if SystemEndpoints[target] == "" {
				return bad("can't relate to %s", target)
			}
			pk = &Field{Field: "id", Type: "uuid"}
		} else {
			if c := s.collection(target); c == nil || c.Schema == nil {
				return bad("related collection %q doesn't exist or is a folder", target)
			}
			pk = primaryKey(s, target)
		}
		if f.Schema == nil {
			return bad("field %s.%s is an alias; a relation needs a column on the many side", in.Collection, in.Field)
		}
		if !compatibleKey(f.Type, pk.Type) {
			return bad("field %s.%s is %s but %s's primary key is %s", in.Collection, in.Field, f.Type, target, pk.Type)
		}
		r.Schema = &RelationSchema{OnDelete: "SET NULL", OnUpdate: "NO ACTION"}
		if err := merge(r.Schema, in.Schema); err != nil {
			return err
		}
		r.Schema.Table, r.Schema.Column = in.Collection, in.Field
		r.Schema.ForeignKeyTable, r.Schema.ForeignKeyColumn = target, pk.Field
		if r.Schema.OnDelete == "SET NULL" && !f.Schema.IsNullable {
			return bad("on_delete SET NULL needs a nullable field")
		}
		f.Schema.ForeignKeyTable, f.Schema.ForeignKeyColumn = &target, &pk.Field
	}
	if r.Meta.OneField != nil {
		if err := s.addOneField(r); err != nil {
			return err
		}
	}
	s.Relations = append(s.Relations, r)
	return nil
}

// addOneField checks the o2m alias the relation points at.
func (s *Snapshot) addOneField(r Relation) error {
	if r.RelatedCollection == nil {
		return bad("one_field needs a related collection")
	}
	alias := s.field(*r.RelatedCollection, *r.Meta.OneField)
	if alias == nil || alias.Type != "alias" {
		return bad("one_field %s.%s must be an existing alias field", *r.RelatedCollection, *r.Meta.OneField)
	}
	return nil
}

// UpdateRelation merges meta and schema (on_delete) changes.
func (s *Snapshot) UpdateRelation(collection, field string, in RelationInput) error {
	r := s.relation(collection, field)
	if r == nil {
		return missing("relation %s.%s doesn't exist", collection, field)
	}
	if r.Meta == nil {
		r.Meta = &RelationMeta{ManyCollection: collection, ManyField: field, OneCollection: r.RelatedCollection, OneDeselectAction: "nullify"}
	}
	if err := merge(r.Meta, in.Meta); err != nil {
		return err
	}
	r.Meta.ManyCollection, r.Meta.ManyField, r.Meta.OneCollection = collection, field, r.RelatedCollection
	if r.Meta.OneField != nil {
		if err := s.addOneField(*r); err != nil {
			return err
		}
	}
	if r.Schema != nil {
		keep := *r.Schema
		if err := merge(r.Schema, in.Schema); err != nil {
			return err
		}
		r.Schema.Table, r.Schema.Column, r.Schema.ForeignKeyTable, r.Schema.ForeignKeyColumn = keep.Table, keep.Column, keep.ForeignKeyTable, keep.ForeignKeyColumn
	}
	return nil
}

// DeleteRelation removes the relation (and its constraint), keeping the
// many-side column.
func (s *Snapshot) DeleteRelation(collection, field string) error {
	r := s.relation(collection, field)
	if r == nil {
		return missing("relation %s.%s doesn't exist", collection, field)
	}
	if f := s.field(collection, field); f != nil && f.Schema != nil {
		f.Schema.ForeignKeyTable, f.Schema.ForeignKeyColumn = nil, nil
	}
	s.Relations = slices.DeleteFunc(s.Relations, func(x Relation) bool { return x.Collection == collection && x.Field == field })
	return nil
}

func compatibleKey(field, pk string) bool {
	if field == pk {
		return true
	}
	ints := []string{"integer", "bigInteger"}
	strs := []string{"string", "uuid"}
	return (slices.Contains(ints, field) && slices.Contains(ints, pk)) || (field == "string" && slices.Contains(strs, pk))
}
