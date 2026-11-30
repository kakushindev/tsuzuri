package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/items"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
)

func (a *App) routes() {
	a.std("GET", "/server/info", func(w http.ResponseWriter, r *http.Request) {
		project, err := a.readSettings(r, publicSettings)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"project": project, "version": a.Version})
	}, fuego.OptionSummary("Server information and public project settings"), fuego.OptionTags("Server"))
	a.settingsRoutes()
	a.std("GET", "/server/health", func(w http.ResponseWriter, r *http.Request) {
		if err := a.DB.Ping(r.Context()); err != nil {
			writeError(w, r, &Error{Status: 503, Code: "service_unavailable", Message: "database unavailable"})
			return
		}
		WriteOK(w, r, 200, map[string]any{"status": "ok"})
	}, fuego.OptionSummary("Health"), fuego.OptionTags("Server"))
	a.authRoutes()
	a.meRoutes()
	a.schemaRoutes()
	a.schemaEditRoutes()
	items := itemsHandler{a}
	a.server.RegisterItems(items)
	fuego.PatchStd(a.server.F, BasePath+"/items/{collection}", items.updateBatch, fuego.OptionHide())
	fuego.DeleteStd(a.server.F, BasePath+"/items/{collection}", items.deleteBatch, fuego.OptionHide())
	a.systemRoutes()
	a.importRoutes()
	a.fileRoutes()
	a.collabRoutes()
	a.logRoutes()
	a.realtimeRoutes()
	a.flowRoutes()
	a.graphqlRoutes()
	a.mcpRoutes()
	a.oauthRoutes()
	a.aiRoutes()
	fuego.GetStd(a.server.F, BasePath+"/openapi.json", a.withCaller(a.server.SpecHandler(a.collectionDocs)).ServeHTTP, fuego.OptionHide())
}

// ---------------------------------------------------------------- items

type itemsHandler struct{ a *App }

func (h itemsHandler) engine(w http.ResponseWriter, r *http.Request) (*query.Engine, *Caller, bool) {
	c, err := h.a.caller(r)
	if err != nil {
		fail(w, r, err)
		return nil, nil, false
	}
	if c.Principal != nil && c.Principal.Via == "session" && !safeMethod(r.Method) && !h.a.sameOrigin(r) {
		writeError(w, r, &Error{Status: 403, Code: "csrf", Message: "Cross-site request refused."})
		return nil, nil, false
	}
	e, err := h.a.Engine(r.Context())
	if err != nil {
		fail(w, r, err)
		return nil, nil, false
	}
	return e, c, true
}

type systemKey struct{}

// coll is the request's collection: fixed by a system route (/users, /files…)
// or taken from /items/{collection}, where system collections are refused.
func (h itemsHandler) coll(w http.ResponseWriter, r *http.Request) (string, bool) {
	if c, ok := r.Context().Value(systemKey{}).(string); ok {
		return c, true
	}
	c := r.PathValue("collection")
	if schema.IsSystem(c) {
		writeError(w, r, &Error{Status: 403, Code: "forbidden", Message: "System collections are served by their own endpoints, e.g. /users or /files."})
		return "", false
	}
	return c, true
}

// systemRoutes serves system collections through the items handler at their
// Reference paths (/users, /roles, /policies, /files, /folders).
func (a *App) systemRoutes() {
	h := itemsHandler{a}
	for collection, path := range schema.SystemEndpoints {
		bind := func(next http.HandlerFunc) func(http.ResponseWriter, *http.Request) {
			return func(w http.ResponseWriter, r *http.Request) {
				next(w, r.WithContext(context.WithValue(r.Context(), systemKey{}, collection)))
			}
		}
		list, one := BasePath+"/"+path, BasePath+"/"+path+"/{id}"
		hide := fuego.OptionHide()
		fuego.GetStd(a.server.F, list, bind(h.List), hide)
		fuego.GetStd(a.server.F, one, bind(h.Read), hide)
		switch collection {
		case "tsuzuri_users":
			fuego.PostStd(a.server.F, list, bind(h.createUser), hide)
			fuego.PatchStd(a.server.F, one, bind(h.updateUser), hide)
		case "tsuzuri_files":
			// Uploads, replace and delete: fileRoutes.
			continue
		case "tsuzuri_activity", "tsuzuri_revisions", "tsuzuri_mcp_log":
			continue // written only by the system
		case "tsuzuri_flow_runs":
			fuego.DeleteStd(a.server.F, one, bind(h.Delete), hide) // runs are written by the engine
			continue
		case "tsuzuri_comments", "tsuzuri_shares":
			continue // writes through their own routes (accountability.go)
		default:
			fuego.PostStd(a.server.F, list, bind(h.Create), hide)
			fuego.PatchStd(a.server.F, one, bind(h.Update), hide)
		}
		fuego.DeleteStd(a.server.F, one, bind(h.Delete), hide)
	}
}

// cursorBinding ties a cursor to the collection, query and caller.
func cursorBinding(collection string, v url.Values, c *Caller) string {
	keep := url.Values{}
	for k, vals := range v {
		if k != "cursor" && k != "limit" {
			keep[k] = vals
		}
	}
	return collection + "\x00" + keep.Encode() + "\x00" + c.User()
}

func (h itemsHandler) List(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	q, err := query.Parse(v, query.DefaultLimits)
	if err != nil {
		fail(w, r, err)
		return
	}
	if q.WantCursor {
		if tok := v.Get("cursor"); tok != "" {
			vals, ok := h.a.openCursor(tok, cursorBinding(collection, v, c))
			if !ok {
				fail(w, r, &Error{Status: 400, Code: "invalid_query", Message: "cursor is invalid for this query"})
				return
			}
			q.Cursor = vals
		}
	}
	if format := v.Get("export"); format != "" {
		if _, ok := exportTypes[format]; !ok {
			fail(w, r, &Error{Status: 400, Code: "invalid_query", Message: "export must be csv, csv_excel, json, xml or yaml"})
			return
		}
		if v.Get("limit") == "" {
			q.Limit = -1
		}
		res, err := e.List(r.Context(), h.a.DB, collection, q, c.Perms)
		if err != nil {
			fail(w, r, err)
			return
		}
		if err := writeExport(w, collection, format, res.Data); err != nil {
			fail(w, r, err)
		}
		return
	}
	if col := e.Model.Collections[collection]; col != nil && col.Singleton && len(q.Aggregate) == 0 {
		h.singleton(w, r, e, c, collection, q)
		return
	}
	limit := q.Limit
	if limit >= 0 && !q.WantCursor && len(q.Aggregate) == 0 && len(q.GroupBy) == 0 {
		q.Limit++ // one extra row tells whether another page exists
	}
	res, err := e.List(r.Context(), h.a.DB, collection, q, c.Perms)
	if err != nil {
		fail(w, r, err)
		return
	}
	var rows []json.RawMessage
	_ = json.Unmarshal(res.Data, &rows)
	hasMore := false
	if limit >= 0 && len(rows) > limit {
		rows, hasMore = rows[:limit], true
	}
	p := Pagination{Limit: limit, Offset: q.Offset, HasMore: hasMore}
	if res.NextCursor != nil {
		tok := h.a.signCursor(res.NextCursor, cursorBinding(collection, v, c))
		p.NextCursor, p.HasMore = &tok, true
	}
	if n, ok := res.Meta["filter_count"].(int64); ok {
		p.Total = &n
	}
	if n, ok := res.Meta["total_count"].(int64); ok {
		p.CollectionTotal = &n
	}
	data := make([]any, len(rows))
	for i := range rows {
		data[i] = rows[i]
	}
	WritePage(w, r, data, p)
}

func (h itemsHandler) singleton(w http.ResponseWriter, r *http.Request, e *query.Engine, c *Caller, collection string, q *query.Query) {
	q.Limit = 1
	res, err := e.List(r.Context(), h.a.DB, collection, q, c.Perms)
	if err != nil {
		fail(w, r, err)
		return
	}
	var rows []json.RawMessage
	_ = json.Unmarshal(res.Data, &rows)
	if len(rows) == 0 {
		WriteOK(w, r, 200, nil)
		return
	}
	WriteOK(w, r, 200, rows[0])
}

func (h itemsHandler) Read(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	q, err := query.Parse(r.URL.Query(), query.DefaultLimits)
	if err != nil {
		fail(w, r, err)
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	key := r.PathValue("id")
	q.WithRevision = r.URL.Query().Get("revision") == "true"
	res, err := e.One(r.Context(), h.a.DB, collection, key, q, c.Perms)
	if err != nil {
		fail(w, r, err)
		return
	}
	h.writeItem(w, r, res, itemRevisionBinding(collection, key, c.User()))
}

func itemRevisionBinding(collection, key, user string) string {
	binding, _ := json.Marshal([3]string{collection, key, user})
	return "item-revision:" + string(binding)
}

func (h itemsHandler) writeItem(w http.ResponseWriter, r *http.Request, res *query.Result, binding string) {
	env := OK(r.Context(), res.Data)
	if res.Revision != "" {
		env.Meta.Revision = h.a.signCursor([]any{res.Revision}, binding)
	}
	writeJSON(w, http.StatusOK, env)
}

func (h itemsHandler) Create(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	var body any
	if err := readJSON(r, &body); err != nil {
		fail(w, r, err)
		return
	}
	var payloads []map[string]any
	batch := false
	switch t := body.(type) {
	case map[string]any:
		payloads = []map[string]any{t}
	case []any:
		batch = true
		for _, x := range t {
			m, ok := x.(map[string]any)
			if !ok {
				fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "batch create takes an array of objects"})
				return
			}
			payloads = append(payloads, m)
		}
	default:
		fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "body must be an object or an array of objects"})
		return
	}
	for i := range payloads {
		var err error
		if payloads[i], err = h.a.runFilters(r.Context(), c, collection, "create", nil, payloads[i]); err != nil {
			fail(w, r, err)
			return
		}
	}
	var keys []string
	err := pgx.BeginFunc(r.Context(), h.a.DB, func(tx pgx.Tx) error {
		for _, p := range payloads {
			k, err := h.a.Items.Create(r.Context(), tx, c.Writer, c.User(), collection, p, nil)
			if err != nil {
				return err
			}
			keys = append(keys, k)
		}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	h.respondKeys(w, r, e, c, collection, keys, batch)
}

// respondKeys reads written items back with the caller's read permissions.
// Items the caller can't read come back as null (the reference CMS answers 204).
func (h itemsHandler) respondKeys(w http.ResponseWriter, r *http.Request, e *query.Engine, c *Caller, collection string, keys []string, batch bool) {
	q, err := query.Parse(r.URL.Query(), query.DefaultLimits)
	if err != nil {
		fail(w, r, err)
		return
	}
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		res, err := e.One(r.Context(), h.a.DB, collection, k, q, c.Perms)
		if err != nil {
			out = append(out, nil)
			continue
		}
		out = append(out, res.Data)
	}
	if batch {
		WriteOK(w, r, 200, out)
		return
	}
	WriteOK(w, r, 200, out[0])
}

func (h itemsHandler) Update(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	key := r.PathValue("id")
	var payload map[string]any
	if err := readJSON(r, &payload); err != nil {
		fail(w, r, err)
		return
	}
	payload, err := h.a.runFilters(r.Context(), c, collection, "update", []string{key}, payload)
	if err != nil {
		fail(w, r, err)
		return
	}
	binding := itemRevisionBinding(collection, key, c.User())
	var expected string
	var q *query.Query
	if token := r.Header.Get("X-Item-Revision"); token != "" {
		values, valid := h.a.openCursor(token, binding)
		if valid && len(values) == 1 {
			expected, _ = values[0].(string)
		}
		if expected == "" {
			fail(w, r, BadRequest("invalid_revision", "The item revision is invalid.", nil))
			return
		}
		var err error
		q, err = query.Parse(r.URL.Query(), query.DefaultLimits)
		if err != nil {
			fail(w, r, err)
			return
		}
		q.WithRevision = true
	}
	var saved *query.Result
	err = pgx.BeginFunc(r.Context(), h.a.DB, func(tx pgx.Tx) error {
		err := h.a.Items.Update(r.Context(), tx, c.Writer, c.User(), collection, key, payload, expected, nil)
		if q == nil {
			return err
		}
		var refused *items.Error
		stale := errors.As(err, &refused) && refused.Code == "revision_conflict"
		if err != nil && !stale {
			return err
		}
		result, readErr := e.One(r.Context(), tx, collection, key, q, c.Perms)
		if stale {
			var details map[string]any
			if readErr == nil {
				details = map[string]any{"current": result.Data, "revision": h.a.signCursor([]any{result.Revision}, binding)}
			}
			return Conflict(refused.Code, refused.Msg, details)
		}
		if readErr != nil {
			var hidden *query.Error
			if errors.As(readErr, &hidden) && (hidden.Status == http.StatusForbidden || hidden.Status == http.StatusNotFound) {
				return nil
			}
			return readErr
		}
		saved = result
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	switch {
	case saved != nil:
		h.writeItem(w, r, saved, binding)
	case q != nil:
		WriteOK(w, r, http.StatusOK, nil)
	default:
		h.respondKeys(w, r, e, c, collection, []string{key}, false)
	}
}

func (h itemsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	_, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	if _, err := h.a.runFilters(r.Context(), c, collection, "delete", []string{r.PathValue("id")}, nil); err != nil {
		fail(w, r, err)
		return
	}
	err := pgx.BeginFunc(r.Context(), h.a.DB, func(tx pgx.Tx) error {
		return h.a.Items.Delete(r.Context(), tx, c.Writer, collection, r.PathValue("id"), nil)
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	WriteOK(w, r, 200, nil)
}

// ---------------------------------------------------------------- schema

func (a *App) schemaRoutes() {
	tag := fuego.OptionTags("Schema")
	a.std("GET", "/collections", func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.visibleSchema(w, r)
		if !ok {
			return
		}
		WriteOK(w, r, 200, s.Collections)
	}, fuego.OptionSummary("List collections you can read"), tag)
	a.std("GET", "/fields", func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.visibleSchema(w, r)
		if !ok {
			return
		}
		WriteOK(w, r, 200, s.Fields)
	}, fuego.OptionSummary("List fields you can read"), tag)
	a.std("GET", "/fields/{collection}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.visibleSchema(w, r)
		if !ok {
			return
		}
		var out []schema.Field
		for _, f := range s.Fields {
			if f.Collection == r.PathValue("collection") {
				out = append(out, f)
			}
		}
		if out == nil {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "collection doesn't exist or isn't permitted"})
			return
		}
		WriteOK(w, r, 200, out)
	}, fuego.OptionSummary("List a collection's fields"), tag)
	a.std("GET", "/relations", func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.visibleSchema(w, r)
		if !ok {
			return
		}
		WriteOK(w, r, 200, s.Relations)
	}, fuego.OptionSummary("List relations you can read"), tag)

	a.std("GET", "/schema/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if !a.requireAdmin(w, r) {
			return
		}
		s, drift, err := schema.Read(r.Context(), a.DB)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"snapshot": s, "drift": drift})
	}, fuego.OptionSummary("Export the schema snapshot (admin)"), tag)
	a.std("POST", "/schema/apply", func(w http.ResponseWriter, r *http.Request) {
		if !a.requireAdmin(w, r) {
			return
		}
		raw, err := readAll(r)
		if err != nil {
			fail(w, r, err)
			return
		}
		want, err := schema.Parse(raw)
		if err != nil {
			fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: err.Error()})
			return
		}
		q := r.URL.Query()
		dry, force := q.Get("dry_run") == "true", q.Get("force") == "true"
		if managed, err := schema.Managed(r.Context(), a.DB); err != nil || !managed {
			fail(w, r, &Error{Status: 403, Code: "schema_locked", Message: "Schema changes are locked on this instance; use `tsuzuri schema apply` with the owner credential."})
			return
		}
		var plan schema.Plan
		err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			var err error
			plan, err = schema.Apply(r.Context(), tx, want, schema.Options{Force: force || dry, Origin: "api"})
			if err == nil && dry {
				return errDry
			}
			return err
		})
		if err != nil && err != errDry {
			var de *schema.DestructiveError
			if asDestructive(err, &de) {
				writeError(w, r, &Error{Status: 409, Code: "destructive_change", Message: de.Error(), Details: map[string]any{"steps": de.Steps}})
				return
			}
			fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: err.Error()})
			return
		}
		WriteOK(w, r, 200, map[string]any{"applied": !dry, "steps": plan.Steps})
	}, fuego.OptionSummary("Apply a schema snapshot (admin, managed mode)"), tag)
}

var errDry = &Error{Status: 200, Code: "dry_run", Message: "dry run"}

func asDestructive(err error, target **schema.DestructiveError) bool {
	d, ok := err.(*schema.DestructiveError)
	if ok {
		*target = d
	}
	return ok
}

func readAll(r *http.Request) ([]byte, error) {
	var raw json.RawMessage
	if err := readJSON(r, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (a *App) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	c := callerOf(r)
	if c.Principal == nil {
		writeError(w, r, &Error{Status: 401, Code: "unauthorized", Message: "Sign in first."})
		return false
	}
	if !c.Perms.Admin() {
		writeError(w, r, &Error{Status: 403, Code: "forbidden", Message: "Administrators only."})
		return false
	}
	return true
}

// visibleSchema is the schema filtered to what the caller can read: whole
// collections they can read, and only their readable fields.
func (a *App) visibleSchema(w http.ResponseWriter, r *http.Request) (*schema.Snapshot, bool) {
	c := callerOf(r)
	s, _, err := schema.Read(r.Context(), a.DB)
	if err != nil {
		fail(w, r, err)
		return nil, false
	}
	s = schema.WithSystem(s)
	if c.Perms.Admin() {
		return s, true
	}
	readable := map[string][]query.ReadRule{}
	for _, col := range s.Collections {
		if col.Schema == nil {
			continue
		}
		if rules, ok := c.Perms.ReadRules(col.Collection); ok {
			readable[col.Collection] = rules
		}
	}
	allowed := func(coll, field string) bool {
		for _, rule := range readable[coll] {
			if slices.Contains(rule.Fields, "*") || slices.Contains(rule.Fields, field) {
				return true
			}
		}
		return false
	}
	out := &schema.Snapshot{Version: 1, Vendor: "postgres", Collections: []schema.Collection{}, Fields: []schema.Field{}, Relations: []schema.Relation{}}
	// Folders stay when they contain (at any depth) a readable collection.
	group := map[string]string{}
	for _, col := range s.Collections {
		if col.Meta != nil && col.Meta.Group != nil {
			group[col.Collection] = *col.Meta.Group
		}
	}
	keep := map[string]bool{}
	for name := range readable {
		keep[name] = true
		for g, ok := group[name]; ok && !keep[g]; g, ok = group[g] {
			keep[g] = true
		}
	}
	for _, col := range s.Collections {
		if keep[col.Collection] {
			out.Collections = append(out.Collections, col)
		}
	}
	for _, f := range s.Fields {
		if allowed(f.Collection, f.Field) {
			out.Fields = append(out.Fields, f)
		}
	}
	for _, rel := range s.Relations {
		if allowed(rel.Collection, rel.Field) {
			out.Relations = append(out.Relations, rel)
		}
	}
	return out, true
}

// ---------------------------------------------------------------- OpenAPI

// collectionDocs documents /items/<collection> for collections the caller
// can read, with only their readable fields (PRD API-5).
func (a *App) collectionDocs(r *http.Request) (map[string]any, map[string]any, error) {
	c, err := a.caller(r)
	if err != nil {
		return nil, nil, err
	}
	e, err := a.Engine(r.Context())
	if err != nil {
		return nil, nil, err
	}
	paths, schemas := map[string]any{}, map[string]any{}
	names := make([]string, 0, len(e.Model.Collections))
	for n := range e.Model.Collections {
		if !strings.HasPrefix(n, "tsuzuri_") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		col := e.Model.Collections[name]
		rules, ok := c.Perms.ReadRules(name)
		if !ok && !c.Perms.Admin() {
			continue
		}
		props := map[string]any{}
		for _, fname := range col.Order {
			f := col.Fields[fname]
			if f.Kind == query.Presentation {
				continue
			}
			if !c.Perms.Admin() && !slices.ContainsFunc(rules, func(rule query.ReadRule) bool {
				return slices.Contains(rule.Fields, "*") || slices.Contains(rule.Fields, fname)
			}) {
				continue
			}
			props[fname] = jsonSchema(f)
		}
		comp := "Item_" + name
		schemas[comp] = map[string]any{"type": "object", "properties": props}
		ref := map[string]any{"$ref": "#/components/schemas/" + comp}
		envelope := func(data any, page bool) map[string]any {
			meta := map[string]any{"type": "object", "properties": map[string]any{"requestId": map[string]any{"type": "string"}}, "required": []any{"requestId"}}
			if page {
				meta["properties"].(map[string]any)["pagination"] = map[string]any{"$ref": "#/components/schemas/Pagination"}
				meta["required"] = []any{"requestId", "pagination"}
			}
			return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"meta", "data", "error"},
				"properties": map[string]any{"meta": meta, "data": data, "error": map[string]any{"type": "null"}}}
		}
		respond := func(desc string, body map[string]any) map[string]any {
			return map[string]any{
				"200": map[string]any{"description": desc, "content": map[string]any{"application/json": map[string]any{"schema": body}}},
				"401": map[string]any{"description": "Missing, invalid or expired credentials", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/ErrorEnvelope"}}}},
				"403": map[string]any{"description": "Not permitted", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/ErrorEnvelope"}}}},
			}
		}
		params := []any{}
		for _, p := range []string{"fields", "filter", "search", "sort", "limit", "offset", "page", "cursor", "meta", "deep", "aggregate", "groupBy"} {
			params = append(params, map[string]any{"name": p, "in": "query", "required": false, "schema": map[string]any{"type": "string"}})
		}
		paths["/items/"+name] = map[string]any{"get": map[string]any{
			"operationId": "list_" + name, "summary": "List " + name, "tags": []any{"Items"}, "parameters": params,
			"responses": respond("Page of "+name, envelope(map[string]any{"type": "array", "items": ref}, true)),
		}}
		paths["/items/"+name+"/{id}"] = map[string]any{"get": map[string]any{
			"operationId": "read_" + name, "summary": "Read one " + name + " item", "tags": []any{"Items"},
			"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
				map[string]any{"name": "fields", "in": "query", "schema": map[string]any{"type": "string"}}},
			"responses": respond("One "+name+" item", envelope(ref, false)),
		}}
	}
	return paths, schemas, nil
}

func jsonSchema(f *query.Field) map[string]any {
	switch f.Kind {
	case query.OneToMany:
		return map[string]any{"type": "array", "items": map[string]any{}}
	}
	t := map[string]any{}
	switch f.Type {
	case "integer":
		t["type"] = "integer"
	case "float":
		t["type"] = "number"
	case "boolean":
		t["type"] = "boolean"
	case "json":
		return map[string]any{}
	case "csv":
		t["type"] = "array"
		t["items"] = map[string]any{"type": "string"}
	case "uuid":
		t["type"], t["format"] = "string", "uuid"
	case "timestamp", "dateTime":
		t["type"], t["format"] = "string", "date-time"
	case "date":
		t["type"], t["format"] = "string", "date"
	default:
		t["type"] = "string" // strings, text, bigInteger and decimal (exact, as strings)
	}
	if f.Nullable {
		t["type"] = []any{t["type"], "null"}
	}
	return t
}
