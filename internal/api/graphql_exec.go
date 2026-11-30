package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/graphql-go/graphql/language/parser"
	"github.com/graphql-go/graphql/language/source"
	"github.com/jackc/pgx/v5"

	"tsuzuri/internal/query"
)

// gqlError carries a reference-style code in extensions.
type gqlError struct {
	msg, code string
}

func (e *gqlError) Error() string              { return e.msg }
func (e *gqlError) Extensions() map[string]any { return map[string]any{"code": e.code} }
func gqlErr(code, msg string) *gqlError        { return &gqlError{msg: msg, code: code} }
func (e *gqlError) Is(target error) bool       { _, ok := target.(*gqlError); return ok }

var _ gqlerrors.ExtendedError = (*gqlError)(nil)

// asGQL maps API errors to GraphQL errors with the reference codes: hidden and
// missing items are FORBIDDEN, as in the reference CMS.
func asGQL(err error) error {
	if err == nil {
		return nil
	}
	var ge *gqlError
	if errors.As(err, &ge) {
		return ge
	}
	e := toError(err)
	code := strings.ToUpper(e.Code)
	if e.Status == 404 || e.Status == 403 {
		code = "FORBIDDEN"
	}
	return gqlErr(code, e.Message)
}

type gqlResolvers struct{ b *gqlBuilder }

func (r gqlResolvers) ctx(p graphql.ResolveParams) context.Context { return p.Context }

// gqlCallerKey carries the request's caller to resolvers. Schemas are
// cached and shared by callers with the same access shape, but row rules
// (such as $CURRENT_USER) differ per user, so resolvers must never use
// the caller the schema was built for.
type gqlCallerKey struct{}

func (r gqlResolvers) caller(p graphql.ResolveParams) *Caller {
	if c, ok := p.Context.Value(gqlCallerKey{}).(*Caller); ok {
		return c
	}
	return &Caller{Perms: denyAll{}, Writer: nil}
}

// denyAll reads nothing; used only if a resolver runs without a caller.
type denyAll struct{}

func (denyAll) Admin() bool                               { return false }
func (denyAll) ReadRules(string) ([]query.ReadRule, bool) { return nil, false }

// selection walks a field's selection set (fragments included) and
// collects engine field paths and deep arguments.
type selection struct {
	vars      map[string]any
	fragments map[string]ast.Definition
	e         *query.Engine
}

func argValue(v ast.Value, vars map[string]any) any {
	switch t := v.(type) {
	case *ast.Variable:
		return vars[t.Name.Value]
	case *ast.ListValue:
		out := make([]any, len(t.Values))
		for i, x := range t.Values {
			out[i] = argValue(x, vars)
		}
		return out
	case *ast.ObjectValue:
		out := map[string]any{}
		for _, f := range t.Fields {
			out[f.Name.Value] = argValue(f.Value, vars)
		}
		return out
	}
	return anyLiteral(v)
}

func (s *selection) fields(set *ast.SelectionSet, visit func(f *ast.Field)) {
	if set == nil {
		return
	}
	for _, sel := range set.Selections {
		switch t := sel.(type) {
		case *ast.Field:
			visit(t)
		case *ast.InlineFragment:
			s.fields(t.SelectionSet, visit)
		case *ast.FragmentSpread:
			if def, ok := s.fragments[t.Name.Value].(*ast.FragmentDefinition); ok {
				s.fields(def.SelectionSet, visit)
			}
		}
	}
}

// collect translates a selection into engine paths and deep arguments.
func (s *selection) collect(c *query.Collection, set *ast.SelectionSet, prefix string, out *[]string, deep map[string]any) {
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			*out = append(*out, p)
		}
	}
	before := len(*out)
	s.fields(set, func(f *ast.Field) {
		name := f.Name.Value
		if strings.HasPrefix(name, "__") {
			return
		}
		if base, ok := strings.CutSuffix(name, "_func"); ok && c.Fields[base] != nil {
			bf := c.Fields[base]
			if bf.Kind == query.OneToMany {
				add(prefix + "count(" + base + ")")
				return
			}
			s.fields(f.SelectionSet, func(sub *ast.Field) {
				if !strings.HasPrefix(sub.Name.Value, "__") {
					add(prefix + sub.Name.Value + "(" + base + ")")
				}
			})
			return
		}
		fd := c.Fields[name]
		if fd == nil {
			return
		}
		if (fd.Kind == query.ManyToOne || fd.Kind == query.OneToMany) && f.SelectionSet != nil {
			related := s.e.Model.Collections[fd.Related]
			if related == nil {
				return
			}
			child := map[string]any{}
			for _, arg := range f.Arguments {
				v := argValue(arg.Value, s.vars)
				if v == nil {
					continue
				}
				switch arg.Name.Value {
				case "filter":
					if m, ok := v.(map[string]any); ok {
						child["_filter"] = fixFilter(s.e, related, m)
					}
				case "sort", "limit", "offset", "page", "search":
					child["_"+arg.Name.Value] = v
				}
			}
			n := len(*out)
			s.collect(related, f.SelectionSet, prefix+name+".", out, child)
			if len(*out) == n {
				add(prefix + name + "." + related.PrimaryKey)
			}
			if len(child) > 0 {
				deep[name] = child
			}
			return
		}
		add(prefix + name)
	})
	if len(*out) == before && prefix == "" {
		add(c.PrimaryKey)
	}
}

// fixFilter renames GraphQL function filters (published_at_func: {year:
// …}, labels_func: {count: …}) to the engine's year(published_at) form.
func fixFilter(e *query.Engine, c *query.Collection, m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		switch {
		case k == "_and" || k == "_or":
			if list, ok := v.([]any); ok {
				fixed := make([]any, 0, len(list))
				for _, x := range list {
					if sub, ok := x.(map[string]any); ok {
						fixed = append(fixed, fixFilter(e, c, sub))
					}
				}
				out[k] = fixed
			}
		case k == "_some" || k == "_none":
			if sub, ok := v.(map[string]any); ok {
				out[k] = fixFilter(e, c, sub)
			}
		case strings.HasSuffix(k, "_func") && c.Fields[strings.TrimSuffix(k, "_func")] != nil:
			base := strings.TrimSuffix(k, "_func")
			if fns, ok := v.(map[string]any); ok {
				for fn, ops := range fns {
					out[fn+"("+base+")"] = ops
				}
			}
		default:
			f := c.Fields[k]
			sub, isMap := v.(map[string]any)
			if f != nil && (f.Kind == query.ManyToOne || f.Kind == query.OneToMany) && isMap && !isOperatorMap(sub) {
				if related := e.Model.Collections[f.Related]; related != nil {
					out[k] = fixFilter(e, related, sub)
					continue
				}
			}
			out[k] = v
		}
	}
	return out
}

func isOperatorMap(m map[string]any) bool {
	for k := range m {
		if !strings.HasPrefix(k, "_") || k == "_some" || k == "_none" {
			return false
		}
	}
	return len(m) > 0
}

func (r gqlResolvers) sel(p graphql.ResolveParams) *selection {
	return &selection{vars: p.Info.VariableValues, fragments: p.Info.Fragments, e: r.b.e}
}

// values builds REST-style query values for a root field.
func (r gqlResolvers) values(p graphql.ResolveParams, c *query.Collection) url.Values {
	s := r.sel(p)
	var fields []string
	deep := map[string]any{}
	for _, f := range p.Info.FieldASTs {
		s.collect(c, f.SelectionSet, "", &fields, deep)
	}
	v := url.Values{}
	v.Set("fields", strings.Join(fields, ","))
	if len(deep) > 0 {
		b, _ := json.Marshal(deep)
		v.Set("deep", string(b))
	}
	r.listValues(p, c, v)
	return v
}

func (r gqlResolvers) listValues(p graphql.ResolveParams, c *query.Collection, v url.Values) {
	if f, ok := p.Args["filter"].(map[string]any); ok {
		b, _ := json.Marshal(fixFilter(r.b.e, c, f))
		v.Set("filter", string(b))
	}
	if s, ok := p.Args["sort"].([]any); ok {
		parts := make([]string, 0, len(s))
		for _, x := range s {
			if str, ok := x.(string); ok {
				parts = append(parts, str)
			}
		}
		v.Set("sort", strings.Join(parts, ","))
	}
	for _, k := range []string{"limit", "offset", "page"} {
		if n, ok := p.Args[k].(int); ok {
			v.Set(k, strconv.Itoa(n))
		}
	}
	if s, ok := p.Args["search"].(string); ok {
		v.Set("search", s)
	}
}

func gqlRows(raw json.RawMessage) []any {
	var out []any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = []any{}
	}
	return out
}

func (r gqlResolvers) list(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		c := r.b.e.Model.Collections[collection]
		q, err := query.Parse(r.values(p, c), query.DefaultLimits)
		if err != nil {
			return nil, asGQL(err)
		}
		res, err := r.b.e.List(r.ctx(p), r.b.a.DB, collection, q, r.caller(p).Perms)
		if err != nil {
			return nil, asGQL(err)
		}
		return gqlRows(res.Data), nil
	}
}

func (r gqlResolvers) one(p graphql.ResolveParams, collection, id string) (any, error) {
	c := r.b.e.Model.Collections[collection]
	v := r.values(p, c)
	for _, k := range []string{"filter", "sort", "limit", "offset", "page", "search"} {
		v.Del(k)
	}
	q, err := query.Parse(v, query.DefaultLimits)
	if err != nil {
		return nil, asGQL(err)
	}
	res, err := r.b.e.One(r.ctx(p), r.b.a.DB, collection, id, q, r.caller(p).Perms)
	if err != nil {
		return nil, asGQL(err)
	}
	var out any
	_ = json.Unmarshal(res.Data, &out)
	return out, nil
}

func (r gqlResolvers) byID(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		id, _ := keyText(p.Args["id"])
		return r.one(p, collection, id)
	}
}

func (r gqlResolvers) me() graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		return r.one(p, "tsuzuri_users", r.caller(p).User())
	}
}

func (r gqlResolvers) singleton(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		c := r.b.e.Model.Collections[collection]
		v := r.values(p, c)
		v.Set("limit", "1")
		q, err := query.Parse(v, query.DefaultLimits)
		if err != nil {
			return nil, asGQL(err)
		}
		res, err := r.b.e.List(r.ctx(p), r.b.a.DB, collection, q, r.caller(p).Perms)
		if err != nil {
			return nil, asGQL(err)
		}
		rows := gqlRows(res.Data)
		if len(rows) == 0 {
			return nil, nil
		}
		return rows[0], nil
	}
}

var aggregateFunctions = []string{"count", "countDistinct", "avg", "sum", "avgDistinct", "sumDistinct", "min", "max"}

func (r gqlResolvers) aggregate(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		c := r.b.e.Model.Collections[collection]
		s := r.sel(p)
		fns := map[string][]string{}
		countAll := false
		for _, fa := range p.Info.FieldASTs {
			s.fields(fa.SelectionSet, func(f *ast.Field) {
				switch name := f.Name.Value; {
				case name == "countAll":
					countAll = true
				case strings.HasPrefix(name, "__") || name == "group":
				default:
					s.fields(f.SelectionSet, func(sub *ast.Field) {
						if !strings.HasPrefix(sub.Name.Value, "__") {
							fns[name] = append(fns[name], sub.Name.Value)
						}
					})
				}
			})
		}
		v := url.Values{}
		for fn, fields := range fns {
			v.Set("aggregate["+fn+"]", strings.Join(fields, ","))
		}
		if countAll {
			v.Set("aggregate[countAll]", "*")
		}
		var groups []string
		if g, ok := p.Args["groupBy"].([]any); ok {
			for _, x := range g {
				if str, ok := x.(string); ok {
					groups = append(groups, str)
				}
			}
			v.Set("groupBy", strings.Join(groups, ","))
		}
		if len(fns) == 0 && !countAll {
			v.Set("aggregate[countAll]", "*")
		}
		r.listValues(p, c, v)
		q, err := query.Parse(v, query.DefaultLimits)
		if err != nil {
			return nil, asGQL(err)
		}
		res, err := r.b.e.List(r.ctx(p), r.b.a.DB, collection, q, r.caller(p).Perms)
		if err != nil {
			return nil, asGQL(err)
		}
		rows := gqlRows(res.Data)
		out := make([]any, 0, len(rows))
		for _, x := range rows {
			row, _ := x.(map[string]any)
			item := map[string]any{}
			for _, fn := range aggregateFunctions {
				if m, ok := row[fn].(map[string]any); ok {
					conv := map[string]any{}
					for k, val := range m {
						conv[k] = numberOf(val)
					}
					item[fn] = conv
				}
			}
			if v, ok := row["countAll"]; ok {
				item["countAll"] = numberOf(v)
			}
			if len(groups) > 0 {
				group := map[string]any{}
				for _, g := range groups {
					key := g
					if open := strings.Index(g, "("); open > 0 && strings.HasSuffix(g, ")") {
						key = g[open+1:len(g)-1] + "_" + g[:open]
					}
					group[g] = row[key]
				}
				item["group"] = group
			}
			out = append(out, item)
		}
		return out, nil
	}
}

// ---------------------------------------------------------------- mutations

func (r gqlResolvers) readBack(p graphql.ResolveParams, collection string, keys []string) (any, error) {
	if !r.b.readable(collection) {
		return true, nil
	}
	c := r.b.e.Model.Collections[collection]
	v := r.values(p, c)
	b, _ := json.Marshal(map[string]any{c.PrimaryKey: map[string]any{"_in": keys}})
	if f := v.Get("filter"); f != "" {
		v.Set("filter", `{"_and":[`+string(b)+`,`+f+`]}`)
	} else {
		v.Set("filter", string(b))
	}
	if v.Get("limit") == "" {
		v.Set("limit", "-1")
	}
	q, err := query.Parse(v, query.DefaultLimits)
	if err != nil {
		return nil, asGQL(err)
	}
	res, err := r.b.e.List(r.ctx(p), r.b.a.DB, collection, q, r.caller(p).Perms)
	if err != nil {
		return nil, asGQL(err)
	}
	return gqlRows(res.Data), nil
}

func (r gqlResolvers) first(p graphql.ResolveParams, collection string, key string) (any, error) {
	if !r.b.readable(collection) {
		return true, nil
	}
	out, err := r.one(p, collection, key)
	if err != nil {
		return nil, nil // written but not readable back: null, like REST
	}
	return out, nil
}

func payloadOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	delete(m, "_")
	return m
}

func (r gqlResolvers) create(collection string, many bool) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		ctx, a, c := r.ctx(p), r.b.a, r.caller(p)
		var payloads []map[string]any
		if many {
			list, _ := p.Args["data"].([]any)
			for _, x := range list {
				payloads = append(payloads, payloadOf(x))
			}
		} else {
			payloads = []map[string]any{payloadOf(p.Args["data"])}
		}
		for i := range payloads {
			var err error
			if payloads[i], err = a.runFilters(ctx, c, collection, "create", nil, payloads[i]); err != nil {
				return nil, asGQL(err)
			}
		}
		var keys []string
		err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			for _, pl := range payloads {
				k, err := a.Items.Create(ctx, tx, c.Writer, c.User(), collection, pl, nil)
				if err != nil {
					return err
				}
				keys = append(keys, k)
			}
			return nil
		})
		if err != nil {
			return nil, asGQL(err)
		}
		if many {
			return r.readBack(p, collection, keys)
		}
		return r.first(p, collection, keys[0])
	}
}

func (r gqlResolvers) update(collection, mode string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		ctx, a, c := r.ctx(p), r.b.a, r.caller(p)
		col := r.b.e.Model.Collections[collection]
		type edit struct {
			key  string
			data map[string]any
		}
		var edits []edit
		switch mode {
		case "item":
			id, _ := keyText(p.Args["id"])
			edits = []edit{{id, payloadOf(p.Args["data"])}}
		case "items":
			ids, _ := p.Args["ids"].([]any)
			for _, x := range ids {
				id, _ := keyText(x)
				edits = append(edits, edit{id, payloadOf(p.Args["data"])})
			}
		case "batch":
			list, _ := p.Args["data"].([]any)
			for _, x := range list {
				d := payloadOf(x)
				id, ok := keyText(d[col.PrimaryKey])
				if !ok {
					return nil, gqlErr("INVALID_PAYLOAD", "Each batch item needs its "+col.PrimaryKey+".")
				}
				delete(d, col.PrimaryKey)
				edits = append(edits, edit{id, d})
			}
		}
		for i := range edits {
			// Each item gets its own copy: filters may rewrite it.
			cp := map[string]any{}
			for k, v := range edits[i].data {
				cp[k] = v
			}
			var err error
			if edits[i].data, err = a.runFilters(ctx, c, collection, "update", []string{edits[i].key}, cp); err != nil {
				return nil, asGQL(err)
			}
		}
		err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			for _, ed := range edits {
				if err := a.Items.Update(ctx, tx, c.Writer, c.User(), collection, ed.key, ed.data, "", nil); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, asGQL(err)
		}
		keys := make([]string, len(edits))
		for i, ed := range edits {
			keys[i] = ed.key
		}
		if mode == "item" {
			return r.first(p, collection, keys[0])
		}
		return r.readBack(p, collection, keys)
	}
}

func (r gqlResolvers) updateSingleton(collection string) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		ctx, a, c := r.ctx(p), r.b.a, r.caller(p)
		col := r.b.e.Model.Collections[collection]
		var key string
		if err := a.DB.QueryRow(ctx, `SELECT `+query.Ident(col.PrimaryKey)+`::text FROM `+query.Table(collection)+` LIMIT 1`).Scan(&key); err != nil {
			return nil, gqlErr("FORBIDDEN", "The singleton has no item yet.")
		}
		data, err := a.runFilters(ctx, c, collection, "update", []string{key}, payloadOf(p.Args["data"]))
		if err != nil {
			return nil, asGQL(err)
		}
		if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			return a.Items.Update(ctx, tx, c.Writer, c.User(), collection, key, data, "", nil)
		}); err != nil {
			return nil, asGQL(err)
		}
		return r.first(p, collection, key)
	}
}

func (r gqlResolvers) delete(collection string, many bool) graphql.FieldResolveFn {
	return func(p graphql.ResolveParams) (any, error) {
		ctx, a, c := r.ctx(p), r.b.a, r.caller(p)
		var keys []string
		if many {
			ids, _ := p.Args["ids"].([]any)
			for _, x := range ids {
				id, _ := keyText(x)
				keys = append(keys, id)
			}
		} else {
			id, _ := keyText(p.Args["id"])
			keys = []string{id}
		}
		if _, err := a.runFilters(ctx, c, collection, "delete", keys, nil); err != nil {
			return nil, asGQL(err)
		}
		if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			for _, k := range keys {
				if err := a.Items.Delete(ctx, tx, c.Writer, collection, k, nil); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return nil, asGQL(err)
		}
		if many {
			return map[string]any{"ids": stringsAny(keys)}, nil
		}
		return map[string]any{"id": keys[0]}, nil
	}
}

// ---------------------------------------------------------------- HTTP

type gqlRequest struct {
	Query         string         `json:"query"`
	Variables     map[string]any `json:"variables"`
	OperationName string         `json:"operationName"`
}

func (a *App) graphqlRoutes() {
	for _, system := range []bool{false, true} {
		path := "/graphql"
		if system {
			path = "/graphql/system"
		}
		h := a.graphqlHandler(system)
		a.std("GET", path, h)
		a.std("POST", path, h)
	}
}

func writeGraphQL(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func validationFailure(w http.ResponseWriter, errs []gqlerrors.FormattedError) {
	list := make([]map[string]any, 0, len(errs))
	for _, e := range errs {
		item := map[string]any{"message": e.Message}
		if len(e.Locations) > 0 {
			item["locations"] = e.Locations
		}
		list = append(list, item)
	}
	writeGraphQL(w, http.StatusBadRequest, map[string]any{"errors": []any{map[string]any{"message": "GraphQL validation error.",
		"extensions": map[string]any{"code": "GRAPHQL_VALIDATION", "errors": list}}}})
}

func (a *App) graphqlHandler(system bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isWebSocket(r) {
			a.graphqlWS(w, r, system)
			return
		}
		c := callerOf(r)
		var req gqlRequest
		if r.Method == http.MethodGet {
			req.Query, req.OperationName = r.URL.Query().Get("query"), r.URL.Query().Get("operationName")
			if v := r.URL.Query().Get("variables"); v != "" {
				if err := json.Unmarshal([]byte(v), &req.Variables); err != nil {
					writeGraphQL(w, 400, map[string]any{"errors": []any{map[string]any{"message": "variables must be a JSON object.", "extensions": map[string]any{"code": "INVALID_PAYLOAD"}}}})
					return
				}
			}
		} else if err := readJSON(r, &req); err != nil {
			writeGraphQL(w, 400, map[string]any{"errors": []any{map[string]any{"message": "The body must be a GraphQL request object.", "extensions": map[string]any{"code": "INVALID_PAYLOAD"}}}})
			return
		}
		if strings.TrimSpace(req.Query) == "" {
			writeGraphQL(w, 400, map[string]any{"errors": []any{map[string]any{"message": "Provide a query.", "extensions": map[string]any{"code": "INVALID_PAYLOAD"}}}})
			return
		}
		e, err := a.Engine(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		s, err := a.gqlSchema(e, c, system)
		if err != nil {
			fail(w, r, err)
			return
		}
		doc, err := parser.Parse(parser.ParseParams{Source: source.NewSource(&source.Source{Body: []byte(req.Query), Name: "GraphQL request"})})
		if err != nil {
			validationFailure(w, []gqlerrors.FormattedError{gqlerrors.FormatError(err)})
			return
		}
		if vr := graphql.ValidateDocument(s, doc, nil); !vr.IsValid {
			validationFailure(w, vr.Errors)
			return
		}
		if r.Method == http.MethodGet {
			for _, d := range doc.Definitions {
				if op, ok := d.(*ast.OperationDefinition); ok && op.Operation != ast.OperationTypeQuery &&
					(req.OperationName == "" || (op.Name != nil && op.Name.Value == req.OperationName)) {
					writeGraphQL(w, http.StatusMethodNotAllowed, map[string]any{"errors": []any{map[string]any{"message": "Send mutations with POST.", "extensions": map[string]any{"code": "INVALID_PAYLOAD"}}}})
					return
				}
			}
		}
		res := graphql.Execute(graphql.ExecuteParams{Schema: *s, AST: doc, OperationName: req.OperationName, Args: req.Variables, Context: context.WithValue(r.Context(), gqlCallerKey{}, c)})
		body := map[string]any{}
		if res.Data != nil {
			body["data"] = res.Data
		}
		if len(res.Errors) > 0 {
			list := make([]any, 0, len(res.Errors))
			for _, fe := range res.Errors {
				item := map[string]any{"message": fe.Message}
				ext := fe.Extensions
				if ext == nil || ext["code"] == nil {
					ext = map[string]any{"code": "INTERNAL_SERVER_ERROR"}
				}
				item["extensions"] = ext
				if len(fe.Locations) > 0 {
					item["locations"] = fe.Locations
				}
				if len(fe.Path) > 0 {
					item["path"] = fe.Path
				}
				list = append(list, item)
			}
			body["errors"] = list
		}
		writeGraphQL(w, http.StatusOK, body)
	}
}
