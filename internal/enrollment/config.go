// Package enrollment maps an explicit operator allowlist to live PostgreSQL catalogs.
package enrollment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxFile        = 64 << 10
	maxCollections = 128
	maxFields      = 128
	maxJunctions   = 16
)

type source struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
}

type config struct {
	source
	Name      string        `json:"name"`
	Label     string        `json:"label"`
	Editorial bool          `json:"editorial"`
	Fields    []fieldConfig `json:"fields"`
	Junctions []junction    `json:"junctions,omitempty"`
}

type fieldConfig struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Widget string `json:"widget,omitempty"`
}

type junction struct {
	source
	Name         string `json:"name"`
	Label        string `json:"label"`
	SourceColumn string `json:"sourceColumn"`
	TargetColumn string `json:"targetColumn"`
}

func identifier(s string) bool {
	return len(s) > 0 && len(s) <= 63 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func (s source) allowed() bool {
	return identifier(s.Schema) && identifier(s.Table) && !strings.HasPrefix(s.Schema, "pg_") &&
		s.Schema != "information_schema" && s.Schema != "cms" &&
		s != (source{"public", "tsuzuri_goose_version"})
}

var apiName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

func validLabel(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 256 && strings.IndexFunc(s, unicode.IsControl) == -1
}

func (c *config) validate() error {
	if !c.allowed() || !apiName.MatchString(c.Name) || !validLabel(c.Label) {
		return errors.New("invalid or reserved collection source, name, or label")
	}
	if len(c.Fields) == 0 || len(c.Fields) > maxFields || len(c.Junctions) > maxJunctions {
		return fmt.Errorf("enrollment requires 1–%d fields and at most %d junctions", maxFields, maxJunctions)
	}
	seen := make(map[string]bool, len(c.Fields)+len(c.Junctions))
	for _, f := range c.Fields {
		if !apiName.MatchString(f.Name) || !validLabel(f.Label) || seen[f.Name] {
			return fmt.Errorf("invalid or duplicate field %q", f.Name)
		}
		seen[f.Name] = true
	}
	for _, j := range c.Junctions {
		if !j.allowed() || !apiName.MatchString(j.Name) || !validLabel(j.Label) || seen[j.Name] ||
			!identifier(j.SourceColumn) || !identifier(j.TargetColumn) || j.SourceColumn == j.TargetColumn {
			return fmt.Errorf("invalid or duplicate junction %q", j.Name)
		}
		seen[j.Name] = true
	}
	return nil
}

// encoding/json alone accepts duplicate keys, case variants, null scalars and
// trailing values. Reject ambiguous operator input before a mapping is saved.
func decodeConfig(data []byte) (config, error) {
	var c config
	if !utf8.Valid(data) {
		return c, errors.New("configuration must be UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := readObject(d, "collection"); err != nil {
		return c, err
	}
	if _, err := d.Token(); err != io.EOF {
		return c, errors.New("unexpected data after configuration")
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	return c, c.validate()
}

func readObject(d *json.Decoder, kind string) error {
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("expected %s object", kind)
	}
	seen := make(map[string]bool)
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || seen[k] {
			return fmt.Errorf("invalid or duplicate %s property %q", kind, k)
		}
		seen[k] = true
		switch {
		case kind == "collection" && (k == "fields" || k == "junctions"):
			if t, err = d.Token(); err != nil || t != json.Delim('[') {
				return fmt.Errorf("%s must be an array", k)
			}
			limit := maxFields
			if k == "junctions" {
				limit = maxJunctions
			}
			for n := 0; d.More(); n++ {
				if n >= limit {
					return fmt.Errorf("too many %s", k)
				}
				if err := readObject(d, k); err != nil {
					return err
				}
			}
			if _, err := d.Token(); err != nil {
				return err
			}
		case k == "name" || k == "label" || kind != "fields" && (k == "schema" || k == "table") ||
			kind == "fields" && k == "widget" || kind == "junctions" && (k == "sourceColumn" || k == "targetColumn"):
			t, err = d.Token()
			if _, ok := t.(string); err != nil || !ok {
				return fmt.Errorf("%s must be a string", k)
			}
		case kind == "collection" && k == "editorial":
			t, err = d.Token()
			if _, ok := t.(bool); err != nil || !ok {
				return errors.New("editorial must be a boolean")
			}
		default:
			return fmt.Errorf("unknown %s property %q", kind, k)
		}
	}
	_, err := d.Token()
	return err
}
