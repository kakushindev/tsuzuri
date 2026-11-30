package api

// GraphQL (PRD API-3): /graphql for collections and /graphql/system for
// system collections, generated from what the caller may read and write.
// Each root field becomes one query-engine call: the selection set is
// translated into fields and deep arguments, so permissions, limits and
// SQL are exactly those of REST. Type and field names follow Directus.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"

	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
)

var gqlName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

// ---------------------------------------------------------------- scalars

func anyLiteral(v ast.Value) any {
	switch t := v.(type) {
	case *ast.StringValue:
		return t.Value
	case *ast.IntValue:
		if n, err := strconv.ParseInt(t.Value, 10, 64); err == nil {
			return n
		}
		return t.Value
	case *ast.FloatValue:
		f, _ := strconv.ParseFloat(t.Value, 64)
		return f
	case *ast.BooleanValue:
		return t.Value
	case *ast.EnumValue:
		return t.Value
	case *ast.ListValue:
		out := make([]any, len(t.Values))
		for i, x := range t.Values {
			out[i] = anyLiteral(x)
		}
		return out
	case *ast.ObjectValue:
		out := map[string]any{}
		for _, f := range t.Fields {
			out[f.Name.Value] = anyLiteral(f.Value)
		}
		return out
	}
	return nil
}

var (
	gqlJSON = graphql.NewScalar(graphql.ScalarConfig{Name: "JSON", Description: "Any JSON value.",
		Serialize: func(v any) any { return v }, ParseValue: func(v any) any { return v }, ParseLiteral: anyLiteral})
	gqlDate = graphql.NewScalar(graphql.ScalarConfig{Name: "Date", Description: "An ISO 8601 date, time or timestamp.",
		Serialize: func(v any) any { return v }, ParseValue: func(v any) any { return v }, ParseLiteral: anyLiteral})
	gqlBigInt = graphql.NewScalar(graphql.ScalarConfig{Name: "GraphQLBigInt", Description: "A 64-bit integer, as a string or number.",
		Serialize: func(v any) any { return v }, ParseValue: func(v any) any { return v }, ParseLiteral: anyLiteral})
	gqlStringOrFloat = graphql.NewScalar(graphql.ScalarConfig{Name: "GraphQLStringOrFloat", Description: "A string or a number.",
		Serialize: func(v any) any { return v }, ParseValue: func(v any) any { return v }, ParseLiteral: anyLiteral})
)

// ---------------------------------------------------------------- shared types

var gqlShared = sync.OnceValue(func() map[string]graphql.Type {
	ops := func(name string, value graphql.Input, extra ...string) *graphql.InputObject {
		f := graphql.InputObjectConfigFieldMap{
			"_eq": {Type: value}, "_neq": {Type: value}, "_in": {Type: graphql.NewList(value)}, "_nin": {Type: graphql.NewList(value)},
			"_null": {Type: graphql.Boolean}, "_nnull": {Type: graphql.Boolean},
		}
		for _, e := range extra {
			switch e {
			case "text":
				for _, op := range []string{"_contains", "_icontains", "_ncontains", "_starts_with", "_nstarts_with", "_istarts_with",
					"_nistarts_with", "_ends_with", "_nends_with", "_iends_with", "_niends_with"} {
					f[op] = &graphql.InputObjectFieldConfig{Type: graphql.String}
				}
				f["_empty"] = &graphql.InputObjectFieldConfig{Type: graphql.Boolean}
				f["_nempty"] = &graphql.InputObjectFieldConfig{Type: graphql.Boolean}
			case "range":
				for _, op := range []string{"_gt", "_gte", "_lt", "_lte"} {
					f[op] = &graphql.InputObjectFieldConfig{Type: value}
				}
				f["_between"] = &graphql.InputObjectFieldConfig{Type: graphql.NewList(gqlStringOrFloat)}
				f["_nbetween"] = &graphql.InputObjectFieldConfig{Type: graphql.NewList(gqlStringOrFloat)}
			}
		}
		return graphql.NewInputObject(graphql.InputObjectConfig{Name: name, Fields: f})
	}
	number := ops("number_filter_operators", gqlStringOrFloat, "range")
	m := map[string]graphql.Type{
		"string":  ops("string_filter_operators", graphql.String, "text"),
		"id":      ops("id_filter_operators", graphql.ID, "text"),
		"number":  number,
		"bigint":  ops("big_int_filter_operators", gqlBigInt, "range"),
		"boolean": ops("boolean_filter_operators", graphql.Boolean),
		"date":    ops("date_filter_operators", graphql.String, "range"),
		"json":    ops("json_filter_operators", gqlJSON),
	}
	fnFields := graphql.InputObjectConfigFieldMap{}
	for _, fn := range dateFunctions {
		fnFields[fn] = &graphql.InputObjectFieldConfig{Type: number}
	}
	m["datetime_function_filter_operators"] = graphql.NewInputObject(graphql.InputObjectConfig{Name: "datetime_function_filter_operators", Fields: fnFields})
	m["count_function_filter_operators"] = graphql.NewInputObject(graphql.InputObjectConfig{Name: "count_function_filter_operators",
		Fields: graphql.InputObjectConfigFieldMap{"count": {Type: number}}})
	dt := graphql.Fields{}
	for _, fn := range dateFunctions {
		dt[fn] = &graphql.Field{Type: graphql.Int}
	}
	m["datetime_functions"] = graphql.NewObject(graphql.ObjectConfig{Name: "datetime_functions", Fields: dt})
	m["count_functions"] = graphql.NewObject(graphql.ObjectConfig{Name: "count_functions", Fields: graphql.Fields{"count": {Type: graphql.Int}}})
	m["delete_one"] = graphql.NewObject(graphql.ObjectConfig{Name: "delete_one", Fields: graphql.Fields{"id": {Type: graphql.NewNonNull(graphql.ID)}}})
	m["delete_many"] = graphql.NewObject(graphql.ObjectConfig{Name: "delete_many", Fields: graphql.Fields{"ids": {Type: graphql.NewNonNull(graphql.NewList(graphql.ID))}}})
	return m
})

var dateFunctions = []string{"year", "month", "week", "day", "weekday", "hour", "minute", "second"}

func isDateType(t string) bool {
	return t == "timestamp" || t == "dateTime" || t == "date" || t == "time"
}

func isNumberType(t string) bool {
	return t == "integer" || t == "bigInteger" || t == "float" || t == "decimal"
}

func gqlScalar(f *query.Field) graphql.Output {
	switch f.Type {
	case "uuid":
		return graphql.ID
	case "integer":
		return graphql.Int
	case "bigInteger":
		return gqlBigInt
	case "float", "decimal":
		return graphql.Float
	case "boolean":
		return graphql.Boolean
	case "json":
		return gqlJSON
	case "csv":
		return graphql.NewList(graphql.String)
	}
	if isDateType(f.Type) {
		return gqlDate
	}
	return graphql.String
}

func gqlInputScalar(f *query.Field) graphql.Input {
	switch f.Type {
	case "uuid":
		return graphql.ID
	case "integer":
		return graphql.Int
	case "bigInteger":
		return gqlBigInt
	case "float", "decimal":
		return graphql.Float
	case "boolean":
		return graphql.Boolean
	case "json":
		return gqlJSON
	case "csv":
		return graphql.NewList(graphql.String)
	}
	if isDateType(f.Type) {
		return gqlDate
	}
	return graphql.String
}

func filterOperators(f *query.Field, pk bool) graphql.Input {
	s := gqlShared()
	switch {
	case pk && (f.Type == "uuid" || f.Type == "string"):
		return s["id"].(graphql.Input)
	case f.Type == "uuid":
		return s["id"].(graphql.Input)
	case f.Type == "bigInteger":
		return s["bigint"].(graphql.Input)
	case isNumberType(f.Type):
		return s["number"].(graphql.Input)
	case f.Type == "boolean":
		return s["boolean"].(graphql.Input)
	case isDateType(f.Type):
		return s["date"].(graphql.Input)
	case f.Type == "json":
		return s["json"].(graphql.Input)
	}
	return s["string"].(graphql.Input)
}

// ---------------------------------------------------------------- builder

// gqlBuilder generates one caller's schema.
type gqlBuilder struct {
	a      *App
	e      *query.Engine
	c      *Caller
	system bool

	objects    map[string]*graphql.Object
	filters    map[string]*graphql.InputObject
	quantifier map[string]*graphql.InputObject
	creates    map[string]*graphql.InputObject
	updates    map[string]*graphql.InputObject
}

// typeName: collections keep their names; system collections use the
// Directus names (directus_users, directus_files…) so queries carry over.
func typeName(collection string) string {
	if schema.IsSystem(collection) {
		return "directus_" + strings.ReplaceAll(schema.SystemEndpoints[collection], "/", "_")
	}
	return collection
}

func rootName(collection string) string {
	if schema.IsSystem(collection) {
		return strings.ReplaceAll(schema.SystemEndpoints[collection], "/", "_")
	}
	return collection
}

func (b *gqlBuilder) readable(collection string) bool {
	if b.e.Model.Collections[collection] == nil {
		return false
	}
	if schema.IsSystem(collection) && schema.SystemEndpoints[collection] == "" {
		return false
	}
	if !gqlName.MatchString(collection) {
		return false
	}
	if b.c.Perms.Admin() {
		return true
	}
	_, ok := b.c.Perms.ReadRules(collection)
	return ok
}

func (b *gqlBuilder) fieldReadable(collection, field string) bool {
	if b.c.Perms.Admin() {
		return true
	}
	rules, _ := b.c.Perms.ReadRules(collection)
	for _, r := range rules {
		if slices.Contains(r.Fields, "*") || slices.Contains(r.Fields, field) {
			return true
		}
	}
	return false
}

// writeFields lists the fields an action may write; ok is false when the
// caller can't do the action at all.
func (b *gqlBuilder) writeFields(collection, action string) (func(string) bool, bool) {
	if b.c.Writer.Admin() {
		return func(string) bool { return true }, true
	}
	rules, ok := b.c.Writer.Rules(collection, action)
	if !ok {
		return nil, false
	}
	return func(f string) bool {
		for _, r := range rules {
			if r.AllowsField(f) {
				return true
			}
		}
		return false
	}, true
}

func orderedFields(c *query.Collection) []*query.Field {
	seen := map[string]bool{}
	var out []*query.Field
	for _, n := range c.Order {
		if f := c.Fields[n]; f != nil && !seen[n] {
			seen[n] = true
			out = append(out, f)
		}
	}
	rest := make([]string, 0)
	for n := range c.Fields {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	for _, n := range rest {
		out = append(out, c.Fields[n])
	}
	return out
}

func listArgs(filter graphql.Input) graphql.FieldConfigArgument {
	return graphql.FieldConfigArgument{
		"filter": {Type: filter}, "sort": {Type: graphql.NewList(graphql.String)}, "limit": {Type: graphql.Int},
		"offset": {Type: graphql.Int}, "page": {Type: graphql.Int}, "search": {Type: graphql.String},
	}
}

func (b *gqlBuilder) object(collection string) *graphql.Object {
	if o := b.objects[collection]; o != nil {
		return o
	}
	c := b.e.Model.Collections[collection]
	o := graphql.NewObject(graphql.ObjectConfig{Name: typeName(collection), Fields: graphql.FieldsThunk(func() graphql.Fields {
		out := graphql.Fields{}
		for _, f := range orderedFields(c) {
			if f.Kind == query.Presentation || !gqlName.MatchString(f.Name) || !b.fieldReadable(collection, f.Name) {
				continue
			}
			name := f.Name
			switch {
			case f.Name == c.PrimaryKey:
				out[name] = &graphql.Field{Type: graphql.NewNonNull(graphql.ID)}
			case f.Kind == query.ManyToOne && b.readable(f.Related):
				out[name] = &graphql.Field{Type: b.object(f.Related), Args: listArgs(b.filter(f.Related))}
			case f.Kind == query.OneToMany:
				if !b.readable(f.Related) {
					continue
				}
				out[name] = &graphql.Field{Type: graphql.NewList(b.object(f.Related)), Args: listArgs(b.filter(f.Related))}
				out[name+"_func"] = &graphql.Field{Type: gqlShared()["count_functions"].(graphql.Output), Resolve: countResolver(name)}
			default:
				t := gqlScalar(f)
				if !f.Nullable && f.Kind == query.Column {
					t = graphql.NewNonNull(t)
				}
				out[name] = &graphql.Field{Type: t}
				if isDateType(f.Type) {
					out[name+"_func"] = &graphql.Field{Type: gqlShared()["datetime_functions"].(graphql.Output), Resolve: dateResolver(name)}
				}
			}
		}
		return out
	})})
	b.objects[collection] = o
	return o
}

func numberOf(v any) any {
	switch t := v.(type) {
	case string:
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return f
		}
	}
	return v
}

func dateResolver(field string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		row, _ := p.Source.(map[string]any)
		out := map[string]any{}
		for _, fn := range dateFunctions {
			if v, ok := row[field+"_"+fn]; ok {
				out[fn] = numberOf(v)
			}
		}
		return out, nil
	}
}

func countResolver(field string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		row, _ := p.Source.(map[string]any)
		return map[string]any{"count": numberOf(row[field+"_count"])}, nil
	}
}

// filter and quantifier inputs share their fields.
func (b *gqlBuilder) filterFields(collection string, self func() *graphql.InputObject) graphql.InputObjectConfigFieldMapThunk {
	return func() graphql.InputObjectConfigFieldMap {
		c := b.e.Model.Collections[collection]
		out := graphql.InputObjectConfigFieldMap{}
		for _, f := range orderedFields(c) {
			if f.Kind == query.Presentation || !gqlName.MatchString(f.Name) || !b.fieldReadable(collection, f.Name) {
				continue
			}
			switch {
			case f.Kind == query.ManyToOne && b.readable(f.Related):
				out[f.Name] = &graphql.InputObjectFieldConfig{Type: b.filter(f.Related)}
			case f.Kind == query.OneToMany:
				if b.readable(f.Related) {
					out[f.Name] = &graphql.InputObjectFieldConfig{Type: b.quantifierFilter(f.Related)}
					out[f.Name+"_func"] = &graphql.InputObjectFieldConfig{Type: gqlShared()["count_function_filter_operators"].(graphql.Input)}
				}
			default:
				out[f.Name] = &graphql.InputObjectFieldConfig{Type: filterOperators(f, f.Name == c.PrimaryKey)}
				if isDateType(f.Type) {
					out[f.Name+"_func"] = &graphql.InputObjectFieldConfig{Type: gqlShared()["datetime_function_filter_operators"].(graphql.Input)}
				}
			}
		}
		out["_and"] = &graphql.InputObjectFieldConfig{Type: graphql.NewList(b.filter(collection))}
		out["_or"] = &graphql.InputObjectFieldConfig{Type: graphql.NewList(b.filter(collection))}
		if self != nil {
			out["_some"] = &graphql.InputObjectFieldConfig{Type: b.filter(collection)}
			out["_none"] = &graphql.InputObjectFieldConfig{Type: b.filter(collection)}
		}
		return out
	}
}

func (b *gqlBuilder) filter(collection string) *graphql.InputObject {
	if f := b.filters[collection]; f != nil {
		return f
	}
	f := graphql.NewInputObject(graphql.InputObjectConfig{Name: typeName(collection) + "_filter", Fields: b.filterFields(collection, nil)})
	b.filters[collection] = f
	return f
}

func (b *gqlBuilder) quantifierFilter(collection string) *graphql.InputObject {
	if f := b.quantifier[collection]; f != nil {
		return f
	}
	var q *graphql.InputObject
	q = graphql.NewInputObject(graphql.InputObjectConfig{Name: typeName(collection) + "_quantifier_filter",
		Fields: b.filterFields(collection, func() *graphql.InputObject { return q })})
	b.quantifier[collection] = q
	return q
}

// input builds create_<c>_input or update_<c>_input.
func (b *gqlBuilder) input(collection, action string) *graphql.InputObject {
	cache := b.creates
	if action == "update" {
		cache = b.updates
	}
	if in := cache[collection]; in != nil {
		return in
	}
	in := graphql.NewInputObject(graphql.InputObjectConfig{Name: action + "_" + typeName(collection) + "_input",
		Fields: graphql.InputObjectConfigFieldMapThunk(func() graphql.InputObjectConfigFieldMap {
			c := b.e.Model.Collections[collection]
			allowed, _ := b.writeFields(collection, action)
			out := graphql.InputObjectConfigFieldMap{}
			for _, f := range orderedFields(c) {
				if f.Kind == query.Presentation || !gqlName.MatchString(f.Name) {
					continue
				}
				if f.Name != c.PrimaryKey && (allowed == nil || !allowed(f.Name)) {
					continue
				}
				var t graphql.Input
				switch {
				case f.Name == c.PrimaryKey:
					t = graphql.ID
				case f.Kind == query.ManyToOne && b.readable(f.Related):
					t = b.input(f.Related, action)
				case f.Kind == query.OneToMany:
					if !b.readable(f.Related) {
						continue
					}
					t = graphql.NewList(b.input(f.Related, action))
				case f.Kind == query.ManyToOne:
					t = graphql.ID
					if f.Type != "uuid" {
						t = gqlInputScalar(f)
					}
				default:
					t = gqlInputScalar(f)
				}
				if action == "create" && f.Required && f.Kind != query.OneToMany && !(f.Kind == query.ManyToOne && b.readable(f.Related)) {
					t = graphql.NewNonNull(t)
				}
				out[f.Name] = &graphql.InputObjectFieldConfig{Type: t}
			}
			if len(out) == 0 {
				out["_"] = &graphql.InputObjectFieldConfig{Type: graphql.Boolean, Description: "Placeholder: nothing is writable."}
			}
			return out
		})})
	cache[collection] = in
	return in
}

func (b *gqlBuilder) aggregated(collection string) *graphql.Object {
	c := b.e.Model.Collections[collection]
	tn := typeName(collection)
	count := graphql.Fields{}
	numbers := graphql.Fields{}
	for _, f := range orderedFields(c) {
		if (f.Kind != query.Column && f.Kind != query.ManyToOne) || !gqlName.MatchString(f.Name) || !b.fieldReadable(collection, f.Name) {
			continue
		}
		count[f.Name] = &graphql.Field{Type: graphql.Int}
		if isNumberType(f.Type) && f.Name != c.PrimaryKey || (isNumberType(f.Type) && f.Name == c.PrimaryKey && !f.AutoKey) {
			numbers[f.Name] = &graphql.Field{Type: graphql.Float}
		}
	}
	fields := graphql.Fields{"group": {Type: gqlJSON}, "countAll": {Type: graphql.Int}}
	if len(count) > 0 {
		countType := graphql.NewObject(graphql.ObjectConfig{Name: tn + "_aggregated_count", Fields: count})
		fields["count"] = &graphql.Field{Type: countType}
		fields["countDistinct"] = &graphql.Field{Type: countType}
	}
	if len(numbers) > 0 {
		numType := graphql.NewObject(graphql.ObjectConfig{Name: tn + "_aggregated_fields", Fields: numbers})
		for _, fn := range []string{"avg", "sum", "avgDistinct", "sumDistinct", "min", "max"} {
			fields[fn] = &graphql.Field{Type: numType}
		}
	}
	return graphql.NewObject(graphql.ObjectConfig{Name: tn + "_aggregated", Fields: fields})
}

// build makes the schema: query fields for each readable collection of
// this endpoint (collections or system), mutations for what the caller
// may write.
func (b *gqlBuilder) build() (graphql.Schema, error) {
	b.objects, b.filters, b.quantifier = map[string]*graphql.Object{}, map[string]*graphql.InputObject{}, map[string]*graphql.InputObject{}
	b.creates, b.updates = map[string]*graphql.InputObject{}, map[string]*graphql.InputObject{}
	names := make([]string, 0, len(b.e.Model.Collections))
	for n := range b.e.Model.Collections {
		if schema.IsSystem(n) == b.system {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	queries := graphql.Fields{}
	mutations := graphql.Fields{}
	r := gqlResolvers{b: b}
	for _, n := range names {
		root := rootName(n)
		if !gqlName.MatchString(root) {
			continue
		}
		c := b.e.Model.Collections[n]
		if b.readable(n) {
			obj := b.object(n)
			if c.Singleton {
				queries[root] = &graphql.Field{Type: obj, Resolve: r.singleton(n)}
			} else {
				queries[root] = &graphql.Field{Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(obj))), Args: listArgs(b.filter(n)), Resolve: r.list(n)}
				queries[root+"_by_id"] = &graphql.Field{Type: obj, Args: graphql.FieldConfigArgument{"id": {Type: graphql.NewNonNull(graphql.ID)}, "version": {Type: graphql.String}},
					Resolve: r.byID(n)}
				aggArgs := listArgs(b.filter(n))
				aggArgs["groupBy"] = &graphql.ArgumentConfig{Type: graphql.NewList(graphql.String)}
				queries[root+"_aggregated"] = &graphql.Field{Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(b.aggregated(n)))), Args: aggArgs, Resolve: r.aggregate(n)}
			}
		}
		if b.system {
			continue // system writes stay on REST, which has their special rules
		}
		readable := b.readable(n)
		one := graphql.Output(graphql.Boolean)
		many := graphql.Output(graphql.Boolean)
		if readable {
			one = b.object(n)
			many = graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(b.object(n))))
		}
		if _, ok := b.writeFields(n, "create"); ok && !c.Singleton {
			args := graphql.FieldConfigArgument{}
			if readable {
				args = listArgs(b.filter(n))
			}
			args["data"] = &graphql.ArgumentConfig{Type: graphql.NewList(graphql.NewNonNull(b.input(n, "create")))}
			mutations["create_"+root+"_items"] = &graphql.Field{Type: many, Args: args, Resolve: r.create(n, true)}
			mutations["create_"+root+"_item"] = &graphql.Field{Type: one, Args: graphql.FieldConfigArgument{"data": {Type: graphql.NewNonNull(b.input(n, "create"))}},
				Resolve: r.create(n, false)}
		}
		if _, ok := b.writeFields(n, "update"); ok {
			if c.Singleton {
				mutations["update_"+root] = &graphql.Field{Type: one, Args: graphql.FieldConfigArgument{"data": {Type: graphql.NewNonNull(b.input(n, "update"))}}, Resolve: r.updateSingleton(n)}
			} else {
				args := graphql.FieldConfigArgument{}
				if readable {
					args = listArgs(b.filter(n))
				}
				args["ids"] = &graphql.ArgumentConfig{Type: graphql.NewNonNull(graphql.NewList(graphql.ID))}
				args["data"] = &graphql.ArgumentConfig{Type: graphql.NewNonNull(b.input(n, "update"))}
				mutations["update_"+root+"_items"] = &graphql.Field{Type: many, Args: args, Resolve: r.update(n, "items")}
				batch := graphql.FieldConfigArgument{}
				if readable {
					batch = listArgs(b.filter(n))
				}
				batch["data"] = &graphql.ArgumentConfig{Type: graphql.NewList(graphql.NewNonNull(b.input(n, "update")))}
				mutations["update_"+root+"_batch"] = &graphql.Field{Type: many, Args: batch, Resolve: r.update(n, "batch")}
				mutations["update_"+root+"_item"] = &graphql.Field{Type: one, Args: graphql.FieldConfigArgument{"id": {Type: graphql.NewNonNull(graphql.ID)},
					"data": {Type: graphql.NewNonNull(b.input(n, "update"))}}, Resolve: r.update(n, "item")}
			}
		}
		if _, ok := b.c.Writer.Rules(n, "delete"); (ok || b.c.Writer.Admin()) && !c.Singleton {
			mutations["delete_"+root+"_items"] = &graphql.Field{Type: gqlShared()["delete_many"].(graphql.Output),
				Args: graphql.FieldConfigArgument{"ids": {Type: graphql.NewNonNull(graphql.NewList(graphql.ID))}}, Resolve: r.delete(n, true)}
			mutations["delete_"+root+"_item"] = &graphql.Field{Type: gqlShared()["delete_one"].(graphql.Output),
				Args: graphql.FieldConfigArgument{"id": {Type: graphql.NewNonNull(graphql.ID)}}, Resolve: r.delete(n, false)}
		}
	}
	if b.system && b.c.Principal != nil && b.readable("tsuzuri_users") {
		queries["users_me"] = &graphql.Field{Type: b.object("tsuzuri_users"), Resolve: r.me()}
	}
	if len(queries) == 0 {
		queries["_empty"] = &graphql.Field{Type: graphql.Boolean, Description: "Nothing here is readable with these credentials."}
	}
	cfg := graphql.SchemaConfig{Query: graphql.NewObject(graphql.ObjectConfig{Name: "Query", Fields: queries})}
	if len(mutations) > 0 {
		cfg.Mutation = graphql.NewObject(graphql.ObjectConfig{Name: "Mutation", Fields: mutations})
	}
	if sub := b.subscriptions(names); len(sub) > 0 {
		cfg.Subscription = graphql.NewObject(graphql.ObjectConfig{Name: "Subscription", Fields: sub})
	}
	return graphql.NewSchema(cfg)
}

// fingerprint identifies a permission set's effect on the schema, so
// callers with the same access share a cached schema, and a permission
// change (even without new policies) builds a new one.
func (a *App) gqlFingerprint(e *query.Engine, c *Caller, system bool) string {
	h := sha256.New()
	fmt.Fprintf(h, "%p|%v|%v|%v\n", e, system, c.Perms.Admin(), c.Principal != nil)
	names := make([]string, 0, len(e.Model.Collections))
	for n := range e.Model.Collections {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if rules, ok := c.Perms.ReadRules(n); ok {
			for _, r := range rules {
				fmt.Fprintf(h, "r|%s|%v\n", n, r.Fields)
			}
		}
		for _, action := range []string{"create", "update", "delete"} {
			if rules, ok := c.Writer.Rules(n, action); ok {
				for _, r := range rules {
					fmt.Fprintf(h, "%s|%s|%v\n", action, n, r.Fields)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

type gqlCache struct {
	mu      sync.Mutex
	schemas map[string]*graphql.Schema
}

func (a *App) gqlSchema(e *query.Engine, c *Caller, system bool) (*graphql.Schema, error) {
	a.gqlOnce.Do(func() { a.gqlSchemas = &gqlCache{schemas: map[string]*graphql.Schema{}} })
	key := a.gqlFingerprint(e, c, system)
	cache := a.gqlSchemas
	cache.mu.Lock()
	s := cache.schemas[key]
	cache.mu.Unlock()
	if s != nil {
		return s, nil
	}
	built, err := (&gqlBuilder{a: a, e: e, c: c, system: system}).build()
	if err != nil {
		return nil, err
	}
	cache.mu.Lock()
	if len(cache.schemas) > 256 {
		cache.schemas = map[string]*graphql.Schema{}
	}
	cache.schemas[key] = &built
	cache.mu.Unlock()
	return &built, nil
}

func (b *gqlBuilder) subscriptions(names []string) graphql.Fields { return b.subscriptionsFor(names) }
