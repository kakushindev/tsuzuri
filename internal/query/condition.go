package query

import (
	"database/sql/driver"
	"fmt"
	"strings"
)

// Condition compiles permission rules for a write (update, delete) into a SQL
// condition on table alias ta, binding values after the args already in
// use. "" means every row qualifies. Rule filters may use any field.
func (e *Engine) Condition(collection, ta string, rules []ReadRule, args []any) (string, []any, error) {
	c := e.Model.Collections[collection]
	if c == nil {
		return "", nil, forbidden("collection %q doesn't exist or isn't permitted", collection)
	}
	b := &builder{m: e.Model, lim: e.Limits, args: args, trusted: 1, n: 1000}
	cond, err := b.rulesCond(c, ta, rules)
	return cond, b.args, err
}

// IsGeometry reports whether a field type is a PostGIS geometry: "geometry"
// or one of its shapes, such as "geometry.Point".
func IsGeometry(typ string) bool {
	return typ == "geometry" || strings.HasPrefix(typ, "geometry.")
}

// GeoJSON is a geometry written as GeoJSON text; other geometry input
// (WKT, EWKT, hex WKB) is bound as a plain string.
type GeoJSON string

// Value hands pgx the GeoJSON text.
func (g GeoJSON) Value() (driver.Value, error) { return string(g), nil }

// Bind is the SQL expression that takes the bound value n for f. Geometry
// sent as GeoJSON is parsed by PostGIS and stored in WGS 84 (SRID 4326),
// the coordinate system GeoJSON uses.
func Bind(f *Field, n int, v any) string {
	if f != nil && IsGeometry(f.Type) {
		if _, ok := v.(GeoJSON); ok {
			return fmt.Sprintf("ST_SetSRID(ST_GeomFromGeoJSON($%d::text), 4326)", n)
		}
		return fmt.Sprintf("$%d::geometry", n)
	}
	return fmt.Sprintf("$%d::%s", n, CastFor(f))
}

// CastFor is the SQL type a value for f is bound with.
func CastFor(f *Field) string {
	switch f.DataType {
	case "character varying", "character", "text":
		return "text"
	case "json", "jsonb":
		return f.DataType
	case "":
		return castFor(f)
	}
	return f.DataType
}

// Ident quotes an identifier; Table quotes public.<name>.
func Ident(s string) string { return ident(s) }
func Table(s string) string { return table(s) }
