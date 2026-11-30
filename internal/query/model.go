// Package query compiles reference-style item queries (PRD API-2: fields,
// filter, search, sort, limit/offset/page, meta, aggregate, groupBy, deep,
// alias) into one parameterized PostgreSQL statement per request. Nested
// relations are shaped with correlated json_build_object / json_agg
// subqueries, so the database returns the final JSON document.
//
// Identifiers only ever come from the schema model; every value is bound.
package query

import (
	"slices"

	"tsuzuri/internal/schema"
)

// Kind is how a field relates to other collections.
type Kind int

const (
	Column       Kind = iota // a plain column
	ManyToOne                // a column holding the key of another collection
	OneToMany                // alias: rows of another collection pointing here
	Presentation             // alias without data (dividers, groups)
)

// Field is one field of a collection as the engine sees it.
type Field struct {
	Name      string
	Type      string // Tsuzuri field type (string, uuid, timestamp, alias, …)
	DataType  string // column type for casts; empty for aliases
	Kind      Kind
	Special   []string
	Related   string // ManyToOne: target collection. OneToMany: child collection
	RelatedOn string // OneToMany: child column pointing to this collection
	SortField string // OneToMany: child sort field, if any
	// OneToMany: what happens to children removed from the list: deleted
	// (one_deselect_action "delete", and junction rows of M2M, translations
	// and files) or unlinked (the foreign key is set to null).
	DeselectDelete bool

	// Write-side metadata.
	Required     bool
	Readonly     bool
	Validation   map[string]any
	ValidMessage string
	// Conditions override required/readonly when their rule matches the
	// item (MOD-10); evaluated in order, later matches win.
	Conditions []Condition
	Nullable   bool
	HasDefault bool
	AutoKey    bool // auto-increment primary key
	Unknown    bool // unsupported column type: never written
}

// Collection is a table-backed collection.
type Collection struct {
	Name       string
	PrimaryKey string
	Fields     map[string]*Field
	Order      []string // field order for "*": by meta sort, then name
	Singleton  bool
	// Accountability: "all" records activity and revisions, "activity"
	// activity only, "" nothing (PRD SET-9).
	Accountability string
}

// Condition is one field condition rule.
type Condition struct {
	Rule     map[string]any
	Readonly *bool
	Required *bool
}

// Permissions limit what a caller may read. A nil Permissions, or one whose
// Admin is true, reads everything.
type Permissions interface {
	Admin() bool
	// ReadRules returns the caller's read rules for a collection; ok is
	// false when the caller can't read it at all.
	ReadRules(collection string) (rules []ReadRule, ok bool)
}

// ReadRule is one read permission: rows matching Filter (nil: all rows) may
// show Fields ("*": all fields).
type ReadRule struct {
	Filter map[string]any
	Fields []string
}

func (r ReadRule) allows(field string) bool {
	for _, f := range r.Fields {
		if f == "*" || f == field {
			return true
		}
	}
	return false
}

// Model is the queryable schema.
type Model struct {
	Collections map[string]*Collection
}

// NewModel builds the engine's view of a schema snapshot. Folder
// collections are skipped; system tables referenced by relations are
// modelled with their key only.
func NewModel(s *schema.Snapshot) *Model {
	m := &Model{Collections: map[string]*Collection{}}
	sortKey := map[[2]string]int{}
	for _, c := range s.Collections {
		if c.Schema != nil {
			m.Collections[c.Collection] = &Collection{Name: c.Collection, Fields: map[string]*Field{}, Singleton: c.Meta != nil && c.Meta.Singleton}
			if c.Meta != nil && c.Meta.Accountability != nil {
				m.Collections[c.Collection].Accountability = *c.Meta.Accountability
			}
		}
	}
	for _, f := range s.Fields {
		c := m.Collections[f.Collection]
		if c == nil {
			continue
		}
		fd := &Field{Name: f.Field, Type: f.Type, Kind: Column}
		if f.Meta != nil {
			fd.Special = f.Meta.Special
			if f.Meta.Sort != nil {
				sortKey[[2]string{f.Collection, f.Field}] = *f.Meta.Sort
			}
			fd.Required, fd.Readonly = f.Meta.Required, f.Meta.Readonly
			if v, ok := f.Meta.Validation.(map[string]any); ok {
				fd.Validation = v
			}
			if list, ok := f.Meta.Conditions.([]any); ok {
				for _, x := range list {
					m, _ := x.(map[string]any)
					rule, _ := m["rule"].(map[string]any)
					cond := Condition{Rule: rule}
					if b, ok := m["readonly"].(bool); ok {
						cond.Readonly = &b
					}
					if b, ok := m["required"].(bool); ok {
						cond.Required = &b
					}
					if rule != nil {
						fd.Conditions = append(fd.Conditions, cond)
					}
				}
			}
			if f.Meta.ValidationMessage != nil {
				fd.ValidMessage = *f.Meta.ValidationMessage
			}
		}
		fd.Unknown = f.Type == "unknown"
		if f.Schema != nil {
			fd.DataType = f.Schema.DataType
			fd.Nullable = f.Schema.IsNullable
			fd.HasDefault = f.Schema.DefaultValue != nil
			fd.AutoKey = f.Schema.IsPrimaryKey && f.Schema.HasAutoIncrement
			if f.Schema.IsPrimaryKey {
				c.PrimaryKey = f.Field
			}
		} else {
			fd.Kind = Presentation // relational aliases are upgraded below
		}
		c.Fields[f.Field] = fd
	}
	for _, r := range s.Relations {
		if r.RelatedCollection == nil {
			continue // many-to-any isn't supported by the engine yet
		}
		target := *r.RelatedCollection
		if c := m.Collections[r.Collection]; c != nil {
			if f := c.Fields[r.Field]; f != nil && f.Kind == Column {
				f.Kind, f.Related = ManyToOne, target
			}
		}
		if m.Collections[target] == nil && len(target) > 8 && target[:8] == "tsuzuri_" {
			m.Collections[target] = &Collection{Name: target, PrimaryKey: "id",
				Fields: map[string]*Field{"id": {Name: "id", Type: "uuid", DataType: "uuid", Kind: Column}}}
		}
		if r.Meta != nil && r.Meta.OneField != nil {
			if one := m.Collections[target]; one != nil {
				if f := one.Fields[*r.Meta.OneField]; f != nil {
					f.Kind, f.Related, f.RelatedOn = OneToMany, r.Collection, r.Field
					f.DeselectDelete = r.Meta.OneDeselectAction == "delete" || r.Meta.JunctionField != nil
					if r.Meta.SortField != nil {
						f.SortField = *r.Meta.SortField
					}
				}
			}
		}
	}
	for _, c := range m.Collections {
		for name := range c.Fields {
			c.Order = append(c.Order, name)
		}
		slices.SortFunc(c.Order, func(a, b string) int {
			sa, oka := sortKey[[2]string{c.Name, a}]
			sb, okb := sortKey[[2]string{c.Name, b}]
			switch {
			case oka && okb && sa != sb:
				return sa - sb
			case oka != okb:
				if oka {
					return -1
				}
				return 1
			}
			if a < b {
				return -1
			}
			if a > b {
				return 1
			}
			return 0
		})
	}
	return m
}
