package schema

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	collectionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	fieldName      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
)

// columnType returns the PostgreSQL column type for a field (PRD Appendix A).
// Auto-increment keys use serial types, as the reference CMS does, so their default is
// nextval(...) and snapshots round-trip.
func columnType(f Field) (string, bool) {
	s := f.Schema
	if s == nil {
		return "", false
	}
	auto := s.HasAutoIncrement && s.IsPrimaryKey
	// Keep an existing column's own type when it's a valid variant of the
	// field type (adopted tables: jsonb, unbounded varchar, double precision…).
	if alt, ok := variants[f.Type]; ok && !auto {
		for _, dt := range alt {
			if s.DataType == dt {
				switch dt {
				case "character varying":
					if s.MaxLength != nil && *s.MaxLength > 0 {
						return fmt.Sprintf("character varying(%d)", *s.MaxLength), true
					}
				case "numeric":
					if s.NumericPrecision != nil && *s.NumericPrecision > 0 && s.NumericScale != nil {
						return fmt.Sprintf("numeric(%d,%d)", *s.NumericPrecision, *s.NumericScale), true
					}
				}
				return dt, true
			}
		}
	}
	switch f.Type {
	case "string":
		n := 255
		if s.MaxLength != nil && *s.MaxLength > 0 {
			n = *s.MaxLength
		}
		return fmt.Sprintf("character varying(%d)", n), true
	case "hash":
		return "character varying(255)", true
	case "text", "csv":
		return "text", true
	case "integer":
		if auto {
			return "serial", true
		}
		return "integer", true
	case "bigInteger":
		if auto {
			return "bigserial", true
		}
		return "bigint", true
	case "float":
		return "real", true
	case "decimal":
		p, sc := 10, 5
		if s.NumericPrecision != nil && *s.NumericPrecision > 0 {
			p = *s.NumericPrecision
		}
		if s.NumericScale != nil {
			sc = *s.NumericScale
		}
		return fmt.Sprintf("numeric(%d,%d)", p, sc), true
	case "boolean":
		return "boolean", true
	case "date":
		return "date", true
	case "time":
		return "time without time zone", true
	case "dateTime":
		return "timestamp without time zone", true
	case "timestamp":
		return "timestamp with time zone", true
	case "json":
		return "json", true
	case "uuid":
		return "uuid", true
	case "binary":
		return "bytea", true
	case "geometry", "geometry.Point", "geometry.LineString", "geometry.Polygon",
		"geometry.MultiPoint", "geometry.MultiLineString", "geometry.MultiPolygon":
		sub := strings.TrimPrefix(strings.TrimPrefix(f.Type, "geometry"), ".")
		if sub == "" {
			return "geometry", true
		}
		return "geometry(" + sub + ", 4326)", true
	}
	return "", false
}

// variants lists the column types each field type accepts as-is.
var variants = map[string][]string{
	"string":     {"character varying", "character"},
	"text":       {"text"},
	"csv":        {"text"},
	"integer":    {"integer", "smallint"},
	"bigInteger": {"bigint"},
	"float":      {"real", "double precision"},
	"decimal":    {"numeric"},
	"time":       {"time without time zone", "time with time zone"},
	"json":       {"json", "jsonb"},
}

// typeFromCatalog derives the Tsuzuri field type for an existing column.
// Specials decide between types that share a column type (csv vs text,
// hash vs string). Unsupported types become "unknown" (read-only).
func typeFromCatalog(dataType string, special []string) string {
	switch {
	case slices.Contains(special, "cast-csv"):
		return "csv"
	case slices.Contains(special, "hash"):
		return "hash"
	}
	switch dataType {
	case "character varying", "character":
		return "string"
	case "text":
		return "text"
	case "integer", "smallint":
		return "integer"
	case "bigint":
		return "bigInteger"
	case "real", "double precision":
		return "float"
	case "numeric":
		return "decimal"
	case "boolean":
		return "boolean"
	case "date":
		return "date"
	case "time without time zone", "time with time zone":
		return "time"
	case "timestamp without time zone":
		return "dateTime"
	case "timestamp with time zone":
		return "timestamp"
	case "json", "jsonb":
		return "json"
	case "uuid":
		return "uuid"
	case "bytea":
		return "binary"
	case "geometry", "USER-DEFINED":
		return "geometry"
	}
	return "unknown"
}

// defaultSQL renders a snapshot default as a SQL literal. Expression defaults
// Tsuzuri recognises are passed through; anything else is quoted as text.
func defaultSQL(v any) (string, bool) {
	switch t := v.(type) {
	case nil:
		return "", false
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case string:
		switch {
		case strings.HasPrefix(t, "nextval("):
			return "", false // implied by serial
		case t == "CURRENT_TIMESTAMP", t == "now()", t == "gen_random_uuid()", t == "CURRENT_DATE":
			return t, true
		}
		return "'" + strings.ReplaceAll(t, "'", "''") + "'", true
	}
	return "", false
}

// parseDefault turns information_schema.columns.column_default into the
// value the reference CMS puts in snapshots: literals become JSON values, sequences
// and functions stay as their expression text.
func parseDefault(expr *string) any {
	if expr == nil {
		return nil
	}
	e := *expr
	if strings.HasPrefix(e, "'") {
		if end := strings.LastIndex(e, "'::"); end > 0 {
			e = e[1:end]
		} else {
			e = strings.TrimSuffix(e[1:], "'")
		}
		return strings.ReplaceAll(e, "''", "'")
	}
	switch strings.ToLower(e) {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	case "now()", "current_timestamp":
		return "CURRENT_TIMESTAMP"
	}
	if n, err := strconv.ParseFloat(strings.Trim(e, "()"), 64); err == nil {
		return n
	}
	return e
}
