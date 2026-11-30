// Package policy decides, per principal, which enrolled collections, fields,
// rows and relations are visible or writable. Deny by default.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tsuzuri/internal/enrollment"
)

const (
	maxFile        = 64 << 10
	maxFields      = 144 // enrollment: 128 fields + 16 junctions
	maxRows        = 16
	maxValue       = 1024
	maxCollections = 128
)

var (
	roles   = []string{"anonymous", "editor", "publisher", "admin"}
	apiName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	uuidRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	decimal = regexp.MustCompile(`^-?[0-9]{1,64}(\.[0-9]{1,64})?$`)
)

// Predicate is one row condition; a collection's predicates are ANDed.
// Value is bool, int64 or string (bigint, decimal and UUID values are strings).
type Predicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

// definition is the operator policy document, stored in canonical form.
type definition struct {
	Role       string     `json:"role"`
	Collection string     `json:"collection"`
	Read       readRule   `json:"read"`
	Write      *writeRule `json:"write,omitempty"`
	Publish    bool       `json:"publish"`
}

type readRule struct {
	Fields []string    `json:"fields"`
	Rows   []Predicate `json:"rows,omitempty"`
}

type writeRule struct {
	Fields []string `json:"fields"`
}

func validRole(role string) bool { return slices.Contains(roles, role) }

// encoding/json alone accepts duplicate keys, case variants, nulls and
// trailing values. Walk the exact shape first, then decode.
func decodeDefinition(data []byte) (definition, error) {
	var def definition
	if len(data) > maxFile {
		return def, fmt.Errorf("policy exceeds %d bytes", maxFile)
	}
	if !utf8.Valid(data) {
		return def, errors.New("policy must be UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := object(d, "policy", shape{
		"role":       str,
		"collection": str,
		"read": func(d *json.Decoder) error {
			return object(d, "read", shape{"fields": names, "rows": array("rows", maxRows, row)}, "fields")
		},
		"write": func(d *json.Decoder) error {
			return object(d, "write", shape{"fields": names}, "fields")
		},
		"publish": boolean,
	}, "role", "collection", "read"); err != nil {
		return def, err
	}
	if _, err := d.Token(); err != io.EOF {
		return def, errors.New("unexpected data after policy")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&def); err != nil {
		return def, err
	}
	if def.Read.Fields == nil {
		def.Read.Fields = []string{}
	}
	if def.Write != nil && def.Write.Fields == nil {
		def.Write.Fields = []string{}
	}
	return def, def.validate()
}

type shape map[string]func(*json.Decoder) error

func object(d *json.Decoder, kind string, s shape, required ...string) error {
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("%s must be an object", kind)
	}
	seen := make(map[string]bool, len(s))
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || seen[k] {
			return fmt.Errorf("invalid or duplicate %s property %q", kind, k)
		}
		seen[k] = true
		value, ok := s[k]
		if !ok {
			return fmt.Errorf("unknown %s property %q", kind, k)
		}
		if err := value(d); err != nil {
			return fmt.Errorf("%s.%s: %w", kind, k, err)
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	for _, k := range required {
		if !seen[k] {
			return fmt.Errorf("%s requires %q", kind, k)
		}
	}
	return nil
}

func array(kind string, limit int, item func(*json.Decoder) error) func(*json.Decoder) error {
	return func(d *json.Decoder) error {
		if t, err := d.Token(); err != nil || t != json.Delim('[') {
			return errors.New("must be an array")
		}
		for n := 0; d.More(); n++ {
			if n >= limit {
				return fmt.Errorf("too many %s", kind)
			}
			if err := item(d); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	}
}

var names = array("fields", maxFields, str)

func row(d *json.Decoder) error {
	return object(d, "row", shape{"field": str, "op": str, "value": value}, "field", "op")
}

func str(d *json.Decoder) error {
	if t, err := d.Token(); err != nil {
		return err
	} else if _, ok := t.(string); !ok {
		return errors.New("must be a string")
	}
	return nil
}

func boolean(d *json.Decoder) error {
	if t, err := d.Token(); err != nil {
		return err
	} else if _, ok := t.(bool); !ok {
		return errors.New("must be a boolean")
	}
	return nil
}

func value(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t.(type) {
	case bool, string, json.Number:
		return nil
	}
	return errors.New("must be a boolean, number or string")
}

// validate checks everything that does not depend on the mapping.
func (def *definition) validate() error {
	if !validRole(def.Role) {
		return fmt.Errorf("role must be one of %s", strings.Join(roles, ", "))
	}
	if !apiName.MatchString(def.Collection) {
		return errors.New("invalid collection name")
	}
	if def.Role == "anonymous" && (def.Write != nil || def.Publish) {
		return errors.New("anonymous policies cannot grant write or publish")
	}
	if err := distinct("read", def.Read.Fields); err != nil {
		return err
	}
	if def.Write != nil {
		if err := distinct("write", def.Write.Fields); err != nil {
			return err
		}
	}
	for _, p := range def.Read.Rows {
		switch p.Op {
		case "eq", "ne":
			if p.Value == nil {
				return fmt.Errorf("row rule on %q requires a value", p.Field)
			}
		case "is_null", "not_null":
			if p.Value != nil {
				return fmt.Errorf("row rule on %q must not have a value", p.Field)
			}
		default:
			return fmt.Errorf("row rule on %q: op must be eq, ne, is_null or not_null", p.Field)
		}
	}
	return nil
}

func distinct(kind string, fields []string) error {
	seen := make(map[string]bool, len(fields))
	for _, f := range fields {
		if !apiName.MatchString(f) || seen[f] {
			return fmt.Errorf("invalid or duplicate %s field %q", kind, f)
		}
		seen[f] = true
	}
	return nil
}

// check validates the policy against the current mapping and normalizes row
// values. It runs both at apply time and on every load (fail closed).
func (def *definition) check(m *enrollment.Model) error {
	if def.Collection != m.Name {
		return errors.New("policy does not match collection")
	}
	for _, f := range def.Read.Fields {
		if _, ok := m.Field(f); !ok {
			return fmt.Errorf("read field %q is not mapped", f)
		}
	}
	if def.Write != nil {
		for _, f := range def.Write.Fields {
			switch {
			case !slices.Contains(def.Read.Fields, f):
				return fmt.Errorf("write field %q must also be readable", f)
			case f == m.PrimaryKey:
				return fmt.Errorf("primary key %q cannot be writable", f)
			}
		}
	}
	for i := range def.Read.Rows {
		p := &def.Read.Rows[i]
		f, ok := m.Field(p.Field)
		if !ok || f.Junction {
			return fmt.Errorf("row rule field %q must be a mapped column", p.Field)
		}
		if p.Value == nil {
			continue
		}
		v, err := typed(f.Type, p.Value)
		if err != nil {
			return fmt.Errorf("row rule on %q: %w", p.Field, err)
		}
		p.Value = v
	}
	return nil
}

// typed accepts exactly the JSON type that represents the column type; there
// is no coercion between strings, numbers and booleans.
func typed(typ string, v any) (any, error) {
	switch typ {
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return nil, errors.New("value must be a boolean")
	case "integer":
		var s string
		switch n := v.(type) {
		case json.Number:
			s = string(n)
		case int64: // already normalized
			return n, nil
		}
		if i, err := strconv.ParseInt(s, 10, 32); err == nil {
			return i, nil
		}
		return nil, errors.New("value must be a 32-bit integer")
	case "string":
		if s, ok := v.(string); ok && len(s) <= maxValue && !strings.ContainsRune(s, 0) {
			return s, nil
		}
		return nil, fmt.Errorf("value must be a string of at most %d bytes", maxValue)
	case "uuid":
		if s, ok := v.(string); ok && uuidRe.MatchString(s) {
			return strings.ToLower(s), nil
		}
		return nil, errors.New("value must be a UUID string")
	case "bigint-string":
		if s, ok := v.(string); ok {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil && strconv.FormatInt(i, 10) == s {
				return s, nil
			}
		}
		return nil, errors.New("value must be a 64-bit integer string")
	case "decimal-string":
		if s, ok := v.(string); ok && decimal.MatchString(s) {
			return s, nil
		}
		return nil, errors.New("value must be a decimal string")
	}
	return nil, fmt.Errorf("fields of type %q only support is_null and not_null", typ)
}
