package query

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
