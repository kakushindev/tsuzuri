// Package schema is the metadata core (PRD MOD-1..13): reference-style
// collections, fields and relations backed by real tables in public, a DDL
// engine that plans and applies changes in one transaction, and snapshot
// export, diff and apply.
package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Snapshot is the portable schema document. Its shape follows the reference
// CMS's snapshot (`GET /schema/snapshot`) so its snapshots load unchanged;
// Tsuzuri writes its own producer version and leaves the reference one empty.
type Snapshot struct {
	Version     int          `json:"version"`
	Reference   string       `json:"directus,omitempty"` // producer version written by the reference CMS
	Tsuzuri     string       `json:"tsuzuri,omitempty"`
	Vendor      string       `json:"vendor"`
	Collections []Collection `json:"collections"`
	Fields      []Field      `json:"fields"`
	Relations   []Relation   `json:"relations"`
}

type Collection struct {
	Collection string            `json:"collection"`
	Meta       *CollectionMeta   `json:"meta"`
	Schema     *CollectionSchema `json:"schema"` // nil for folder collections
}

type CollectionSchema struct {
	Name string `json:"name"`
}

type CollectionMeta struct {
	Collection            string  `json:"collection"`
	Icon                  *string `json:"icon"`
	Note                  *string `json:"note"`
	DisplayTemplate       *string `json:"display_template"`
	Hidden                bool    `json:"hidden"`
	Singleton             bool    `json:"singleton"`
	Translations          any     `json:"translations"`
	ArchiveField          *string `json:"archive_field"`
	ArchiveAppFilter      bool    `json:"archive_app_filter"`
	ArchiveValue          *string `json:"archive_value"`
	UnarchiveValue        *string `json:"unarchive_value"`
	SortField             *string `json:"sort_field"`
	Accountability        *string `json:"accountability"`
	Color                 *string `json:"color"`
	ItemDuplicationFields any     `json:"item_duplication_fields"`
	Sort                  *int    `json:"sort"`
	Group                 *string `json:"group"`
	Collapse              string  `json:"collapse"`
	PreviewURL            *string `json:"preview_url"`
	Versioning            bool    `json:"versioning"`
}

type Field struct {
	Collection string       `json:"collection"`
	Field      string       `json:"field"`
	Type       string       `json:"type"`
	Meta       *FieldMeta   `json:"meta"`
	Schema     *FieldSchema `json:"schema"` // nil for alias fields
}

type FieldMeta struct {
	Collection        string   `json:"collection"`
	Field             string   `json:"field"`
	Special           []string `json:"special"`
	Interface         *string  `json:"interface"`
	Options           any      `json:"options"`
	Display           *string  `json:"display"`
	DisplayOptions    any      `json:"display_options"`
	Readonly          bool     `json:"readonly"`
	Hidden            bool     `json:"hidden"`
	Sort              *int     `json:"sort"`
	Width             *string  `json:"width"`
	Translations      any      `json:"translations"`
	Note              *string  `json:"note"`
	Conditions        any      `json:"conditions"`
	Required          bool     `json:"required"`
	Group             *string  `json:"group"`
	Validation        any      `json:"validation"`
	ValidationMessage *string  `json:"validation_message"`
	Searchable        bool     `json:"searchable"`
}

// FieldSchema describes the column. Export reads it from the catalog;
// apply uses it to build DDL.
type FieldSchema struct {
	Name                 string  `json:"name"`
	Table                string  `json:"table"`
	DataType             string  `json:"data_type"`
	DefaultValue         any     `json:"default_value"`
	MaxLength            *int    `json:"max_length"`
	NumericPrecision     *int    `json:"numeric_precision"`
	NumericScale         *int    `json:"numeric_scale"`
	IsNullable           bool    `json:"is_nullable"`
	IsUnique             bool    `json:"is_unique"`
	IsIndexed            bool    `json:"is_indexed"`
	IsPrimaryKey         bool    `json:"is_primary_key"`
	IsGenerated          bool    `json:"is_generated"`
	GenerationExpression *string `json:"generation_expression"`
	HasAutoIncrement     bool    `json:"has_auto_increment"`
	ForeignKeyTable      *string `json:"foreign_key_table"`
	ForeignKeyColumn     *string `json:"foreign_key_column"`
}

type Relation struct {
	Collection        string          `json:"collection"`
	Field             string          `json:"field"`
	RelatedCollection *string         `json:"related_collection"`
	Meta              *RelationMeta   `json:"meta"`
	Schema            *RelationSchema `json:"schema"` // nil when there is no FK constraint (M2A)
}

type RelationMeta struct {
	ManyCollection        string  `json:"many_collection"`
	ManyField             string  `json:"many_field"`
	OneCollection         *string `json:"one_collection"`
	OneField              *string `json:"one_field"`
	OneCollectionField    *string `json:"one_collection_field"`
	OneAllowedCollections any     `json:"one_allowed_collections"`
	JunctionField         *string `json:"junction_field"`
	SortField             *string `json:"sort_field"`
	OneDeselectAction     string  `json:"one_deselect_action"`
}

type RelationSchema struct {
	Table            string `json:"table"`
	Column           string `json:"column"`
	ForeignKeyTable  string `json:"foreign_key_table"`
	ForeignKeyColumn string `json:"foreign_key_column"`
	ConstraintName   string `json:"constraint_name"`
	OnUpdate         string `json:"on_update"`
	OnDelete         string `json:"on_delete"`
}

// Parse reads a Tsuzuri or reference snapshot, accepting the bare document or
// the `{"data": …}` API envelope. The reference CMS's system collection
// names are translated to their Tsuzuri equivalents (tsuzuri_users and so on).
func Parse(raw []byte) (*Snapshot, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("snapshot is not a JSON object: %w", err)
	}
	if d, ok := probe["data"]; ok {
		raw = d
	}
	var s Snapshot
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("invalid snapshot: %w", err)
	}
	if s.Version != 1 {
		return nil, fmt.Errorf("unsupported snapshot version %d", s.Version)
	}
	if s.Vendor != "" && s.Vendor != "postgres" {
		return nil, fmt.Errorf("snapshot vendor %q is not supported; Tsuzuri runs on PostgreSQL", s.Vendor)
	}
	translateSystem(&s)
	s.Sort()
	return &s, s.Validate()
}

// SystemName maps a reference system collection to Tsuzuri's name.
func SystemName(name string) string {
	if strings.HasPrefix(name, "directus_") {
		return "tsuzuri_" + strings.TrimPrefix(name, "directus_")
	}
	return name
}

func translateSystem(s *Snapshot) {
	ptr := func(p *string) {
		if p != nil {
			*p = SystemName(*p)
		}
	}
	for i := range s.Fields {
		if sc := s.Fields[i].Schema; sc != nil {
			ptr(sc.ForeignKeyTable)
		}
	}
	for i := range s.Relations {
		r := &s.Relations[i]
		ptr(r.RelatedCollection)
		if r.Schema != nil {
			r.Schema.ForeignKeyTable = SystemName(r.Schema.ForeignKeyTable)
		}
		if r.Meta != nil {
			ptr(r.Meta.OneCollection)
			if list, ok := r.Meta.OneAllowedCollections.([]any); ok {
				for j, v := range list {
					if s, ok := v.(string); ok {
						list[j] = SystemName(s)
					}
				}
			}
		}
	}
}

// Sort orders collections, fields and relations canonically so documents can
// be compared and hashed.
func (s *Snapshot) Sort() {
	sort.Slice(s.Collections, func(i, j int) bool { return s.Collections[i].Collection < s.Collections[j].Collection })
	sort.Slice(s.Fields, func(i, j int) bool {
		a, b := s.Fields[i], s.Fields[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		return a.Field < b.Field
	})
	sort.Slice(s.Relations, func(i, j int) bool {
		a, b := s.Relations[i], s.Relations[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		return a.Field < b.Field
	})
}

// Hash is the SHA-256 of the canonical document, ignoring producer versions.
func (s *Snapshot) Hash() string {
	c := *s
	c.Reference, c.Tsuzuri = "", ""
	c.Sort()
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Validate checks references inside the document before any DDL runs.
func (s *Snapshot) Validate() error {
	cols := map[string]*Collection{}
	for i := range s.Collections {
		c := &s.Collections[i]
		if !collectionName.MatchString(c.Collection) {
			return fmt.Errorf("collection %q: invalid name", c.Collection)
		}
		if strings.HasPrefix(c.Collection, "tsuzuri_") {
			return fmt.Errorf("collection %q: the tsuzuri_ prefix is reserved", c.Collection)
		}
		if cols[c.Collection] != nil {
			return fmt.Errorf("collection %q: duplicate", c.Collection)
		}
		cols[c.Collection] = c
	}
	pks := map[string]int{}
	seen := map[string]bool{}
	for _, f := range s.Fields {
		key := f.Collection + "." + f.Field
		c := cols[f.Collection]
		switch {
		case c == nil:
			return fmt.Errorf("field %s: unknown collection", key)
		case seen[key]:
			return fmt.Errorf("field %s: duplicate", key)
		case !fieldName.MatchString(f.Field):
			return fmt.Errorf("field %s: invalid name", key)
		case f.Type == "alias" && f.Schema != nil:
			return fmt.Errorf("field %s: alias fields have no column", key)
		case f.Type != "alias" && f.Schema == nil:
			return fmt.Errorf("field %s: type %s needs a column", key, f.Type)
		case f.Schema != nil && c.Schema == nil:
			return fmt.Errorf("field %s: folder collections have no columns", key)
		}
		if f.Schema != nil {
			if _, ok := columnType(f); !ok && f.Type != "unknown" {
				return fmt.Errorf("field %s: unsupported type %s", key, f.Type)
			}
			if f.Schema.IsPrimaryKey {
				pks[f.Collection]++
			}
			if strings.Contains(f.Field, "-") {
				return fmt.Errorf("field %s: column names can't contain '-'", key)
			}
		}
		seen[key] = true
	}
	for _, c := range s.Collections {
		if c.Schema != nil && pks[c.Collection] != 1 {
			return fmt.Errorf("collection %q: needs exactly one primary key field, has %d", c.Collection, pks[c.Collection])
		}
	}
	for _, r := range s.Relations {
		key := r.Collection + "." + r.Field
		if !seen[key] {
			return fmt.Errorf("relation %s: unknown field", key)
		}
		if r.Schema != nil && r.RelatedCollection == nil {
			return fmt.Errorf("relation %s: constraint without related collection", key)
		}
	}
	return nil
}
