package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"tsuzuri/internal/content"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/views"
)

// fakeContent records requests and returns page/err.
type fakeContent struct {
	list   []content.ListRequest
	gets   []string
	page   content.Page
	item   json.RawMessage
	err    error
	caller identity.Principal
}

func (f *fakeContent) List(_ context.Context, p identity.Principal, r content.ListRequest) (content.Page, error) {
	f.list, f.caller = append(f.list, r), p
	return f.page, f.err
}

func (f *fakeContent) Get(_ context.Context, p identity.Principal, collection, id string, fields, expand []string) (json.RawMessage, error) {
	f.gets, f.caller = append(f.gets, collection+"/"+id+"?"+strings.Join(fields, ",")+"&"+strings.Join(expand, ",")), p
	return f.item, f.err
}

type fakeViews struct {
	calls []string
	err   error
}

var sampleView = views.View{ID: "7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f", Collection: "articles", Name: "Winter", Query: views.Query{Sort: []string{"-title"}}, Valid: true, CreatedAt: time.Unix(0, 0).UTC(), UpdatedAt: time.Unix(0, 0).UTC()}

func (f *fakeViews) List(_ context.Context, p identity.Principal, collection string, limit int, cursor string) ([]views.View, string, error) {
	f.calls = append(f.calls, "list "+p.AccountID+" "+collection+" "+cursor)
	if f.err != nil {
		return nil, "", f.err
	}
	invalid := sampleView
	invalid.Valid = false
	return []views.View{sampleView, invalid}, "", nil
}

func (f *fakeViews) Create(_ context.Context, p identity.Principal, collection, name string, q views.Query) (views.View, error) {
	f.calls = append(f.calls, "create "+p.AccountID+" "+collection+" "+name+" "+strings.Join(q.Sort, ","))
	return sampleView, f.err
}

func (f *fakeViews) Update(_ context.Context, p identity.Principal, id, name string, q views.Query) (views.View, error) {
	f.calls = append(f.calls, "update "+p.AccountID+" "+id+" "+name)
	return sampleView, f.err
}

func (f *fakeViews) Delete(_ context.Context, p identity.Principal, id string) error {
	f.calls = append(f.calls, "delete "+p.AccountID+" "+id)
	return f.err
}

func TestItemQueryParsing(t *testing.T) {
	a, _ := testAPI(t)
	fc := a.content.(*fakeContent)
	next := "c_next"
	total := int64(3)
	fc.page = content.Page{Items: []json.RawMessage{json.RawMessage(`{"id":1}`)}, NextCursor: &next, HasMore: true, Total: &total}

	e := expect(t, call(a, "GET", "/api/v1/items/articles?fields=id,title&sort=-title,id&expand=author&search=win&limit=2&cursor=abc&count=true"+
		"&filter%5Btitle%5D%5Bcontains%5D=w&filter[id][in]=1&filter[id][in]=2&filter[author][is_null]=&filter[body][not_null]=true", ""), 200, "")
	want := content.ListRequest{Collection: "articles", Fields: []string{"id", "title"}, Sort: []string{"-title", "id"}, Expand: []string{"author"},
		Filters: []content.Filter{{Field: "author", Op: "is_null"}, {Field: "body", Op: "not_null"}, {Field: "id", Op: "in", Values: []string{"1", "2"}}, {Field: "title", Op: "contains", Values: []string{"w"}}},
		Search:  "win", Limit: 2, Cursor: "abc", Count: true}
	if len(fc.list) != 1 || !reflect.DeepEqual(fc.list[0], want) {
		t.Fatalf("request:\n got %+v\nwant %+v", fc.list, want)
	}
	if p := e.Meta.Pagination; p == nil || p.Limit != 2 || !p.HasMore || p.NextCursor == nil || *p.NextCursor != next || p.Total == nil || *p.Total != 3 || string(e.Data) != `[{"id":1}]` {
		t.Fatalf("page envelope: %+v %s", e.Meta.Pagination, e.Data)
	}
	if fc.caller.Kind != identity.KindAnonymous {
		t.Fatalf("content called for %+v", fc.caller)
	}

	// Defaults; an empty page is [] with nextCursor null and no total.
	fc.list, fc.page = nil, content.Page{}
	w := call(a, "GET", "/api/v1/items/articles", "", "Authorization", "Bearer tsz_admin")
	e = expect(t, w, 200, "")
	if string(e.Data) != "[]" || fc.list[0].Limit != 50 || fc.list[0].Fields != nil || fc.caller.TokenID != adminToken.TokenID ||
		!strings.Contains(w.Body.String(), `"pagination":{"limit":50,"nextCursor":null,"hasMore":false}`) {
		t.Fatalf("defaults: %+v %s", fc.list, w.Body)
	}

	fc.list = nil
	for _, tc := range []struct{ target, field string }{
		{"/api/v1/items/articles?page=2", "page"},
		{"/api/v1/items/articles?limit=1&limit=2", "limit"},
		{"/api/v1/items/articles?sort=title&sort=id", "sort"},
		{"/api/v1/items/articles?limit=0", "limit"},
		{"/api/v1/items/articles?limit=01", "limit"},
		{"/api/v1/items/articles?limit=101", "limit"},
		{"/api/v1/items/articles?count=yes", "count"},
		{"/api/v1/items/articles?fields=", "fields"},
		{"/api/v1/items/articles?fields=id,,title", "fields"},
		{"/api/v1/items/articles?fields=id,id", "fields"},
		{"/api/v1/items/articles?sort=title,-title", "sort"},
		{"/api/v1/items/articles?sort=-", "sort"},
		{"/api/v1/items/articles?cursor=", "cursor"},
		{"/api/v1/items/articles?search=" + strings.Repeat("x", 201), "search"},
		{"/api/v1/items/articles?filter[title][like]=x", "filter[title][like]"},
		{"/api/v1/items/articles?filter[title][eq]=a&filter[title][eq]=b", "filter[title][eq]"},
		{"/api/v1/items/articles?filter[title][is_null]=false", "filter[title][is_null]"},
		{"/api/v1/items/articles?filter[title]=x", "filter[title]"},
		{"/api/v1/items/articles?filter[][eq]=x", "filter[][eq]"},
		{"/api/v1/items/articles?filter[a][eq][x]=1", "filter[a][eq][x]"},
		{"/api/v1/items/articles?" + strings.Repeat("filter[id][in]=1&", 101), "filter[id][in]"},
		{"/api/v1/items/articles/1?sort=title", "sort"},
		{"/api/v1/items/articles/1?filter[title][eq]=x", "filter[title][eq]"},
		{"/api/v1/items/articles/1?limit=5", "limit"},
		{"/api/v1/items/articles/1?fields=id&fields=title", "fields"},
	} {
		e := expect(t, call(a, "GET", tc.target, ""), 422, "validation_failed")
		if _, ok := e.Error.Details.Fields[tc.field]; !ok {
			t.Errorf("%s: fields %v", tc.target, e.Error.Details.Fields)
		}
	}
	expect(t, call(a, "GET", "/api/v1/items/articles?a=%zz", ""), 422, "validation_failed")
	if len(fc.list) != 0 || len(fc.gets) != 0 {
		t.Fatalf("invalid queries reached content: %v %v", fc.list, fc.gets)
	}

	fc.item = json.RawMessage(`{"id":7,"title":"x"}`)
	e = expect(t, call(a, "GET", "/api/v1/items/articles/7?fields=id,title&expand=author", "", "Cookie", editorCookie), 200, "")
	if string(e.Data) != `{"id":7,"title":"x"}` || e.Meta.Pagination != nil || !slices.Equal(fc.gets, []string{"articles/7?id,title&author"}) || fc.caller.AccountID != editorSession.AccountID {
		t.Fatalf("detail: %s %v", e.Data, fc.gets)
	}
	for _, target := range []string{"/api/v1/items/", "/api/v1/items/articles/", "/api/v1/items/articles/1/2", "/api/v1/items//1"} {
		expect(t, call(a, "GET", target, ""), 404, "not_found")
	}
	w = call(a, "POST", "/api/v1/items/articles", `{}`)
	if expect(t, w, 405, "method_not_allowed"); w.Header().Get("Allow") != "GET" {
		t.Fatalf("Allow: %q", w.Header().Get("Allow"))
	}
	if routeFor("/api/v1/items/secret_table/42") != itemRoute || routeFor("/api/v1/items/secret_table") != itemsRoute {
		t.Fatal("metrics route labels must not contain collection names or ids")
	}
}

func TestContentErrors(t *testing.T) {
	a, _ := testAPI(t)
	fc := a.content.(*fakeContent)
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{content.ErrNotFound, 404, "not_found"},
		{content.ErrForbidden, 403, "forbidden"},
		{content.ValidationError{Fields: map[string]string{"cursor": "Invalid cursor."}}, 422, "validation_failed"},
		{content.ErrSchemaUnavailable, 503, "schema_unavailable"},
		{content.ErrUnavailable, 503, "service_unavailable"},
		{errors.New(`relation "private_table" does not exist`), 503, "service_unavailable"},
	} {
		fc.err = tc.err
		for _, target := range []string{"/api/v1/items/articles", "/api/v1/items/articles/1"} {
			w := call(a, "GET", target, "")
			e := expect(t, w, tc.status, tc.code)
			if strings.Contains(w.Body.String(), "private_table") {
				t.Fatal("content error text leaked")
			}
			if tc.status == 422 && e.Error.Details.Fields["cursor"] == "" {
				t.Fatalf("validation details lost: %s", w.Body)
			}
		}
	}
}

func TestViewRoutes(t *testing.T) {
	a, _ := testAPI(t)
	fv := a.views.(*fakeViews)
	body := `{"collection":"articles","name":"Winter","query":{"sort":["-title"],"filters":[{"field":"title","op":"contains","values":["w"]}]}}`
	session := []string{"Cookie", editorCookie}
	withCSRF := []string{"Cookie", editorCookie, "X-CSRF-Token", editorCSRF}

	// Anonymous callers must sign in; read tokens never see views, even GET.
	expect(t, call(a, "GET", "/api/v1/views?collection=articles", ""), 401, "unauthorized")
	expect(t, call(a, "GET", "/api/v1/views?collection=articles", "", "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	expect(t, call(a, "POST", "/api/v1/views", body, "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	expect(t, call(a, "DELETE", "/api/v1/views/"+sampleView.ID, "", "Authorization", "Bearer tsz_admin"), 403, "forbidden")
	// Session mutations need the session's CSRF token.
	expect(t, call(a, "POST", "/api/v1/views", body, session...), 403, "csrf_failed")
	expect(t, call(a, "POST", "/api/v1/views", body, "Cookie", editorCookie, "X-CSRF-Token", adminCSRF), 403, "csrf_failed")
	expect(t, call(a, "PUT", "/api/v1/views/"+sampleView.ID, `{"name":"x","query":{}}`, session...), 403, "csrf_failed")
	expect(t, call(a, "DELETE", "/api/v1/views/"+sampleView.ID, "", session...), 403, "csrf_failed")
	if len(fv.calls) != 0 {
		t.Fatalf("rejected requests reached views: %v", fv.calls)
	}

	e := expect(t, call(a, "GET", "/api/v1/views?collection=articles&limit=10", "", session...), 200, "")
	var listed []map[string]any
	if json.Unmarshal(e.Data, &listed) != nil || len(listed) != 2 || listed[0]["valid"] != true || listed[1]["valid"] != false || e.Meta.Pagination == nil || e.Meta.Pagination.Limit != 10 {
		t.Fatalf("list: %s %+v", e.Data, e.Meta)
	}
	for _, target := range []string{"/api/v1/views", "/api/v1/views?collection=a&collection=b", "/api/v1/views?collection=a&sort=name", "/api/v1/views?collection=a&limit=0"} {
		expect(t, call(a, "GET", target, "", session...), 422, "validation_failed")
	}

	e = expect(t, call(a, "POST", "/api/v1/views", body, withCSRF...), 200, "")
	var created map[string]any
	if json.Unmarshal(e.Data, &created) != nil || created["valid"] != true || created["id"] != sampleView.ID {
		t.Fatalf("create: %s", e.Data)
	}
	for name, bad := range map[string]string{
		"query":      `{"collection":"articles","name":"x"}`,
		"unknown":    `{"collection":"articles","name":"x","query":{"order":["id"]}}`,
		"collection": `{"collection":null,"name":"x","query":{}}`,
		"sort":       `{"collection":"articles","name":"x","query":{"sort":"-title"}}`,
	} {
		expect(t, call(a, "POST", "/api/v1/views", bad, withCSRF...), 422, "validation_failed")
		_ = name
	}
	expect(t, call(a, "PUT", "/api/v1/views/"+sampleView.ID, `{"name":"Renamed","query":{}}`, withCSRF...), 200, "")
	expect(t, call(a, "PUT", "/api/v1/views/"+sampleView.ID, `{"collection":"other","name":"Renamed","query":{}}`, withCSRF...), 422, "validation_failed")
	e = expect(t, call(a, "DELETE", "/api/v1/views/"+sampleView.ID, "", withCSRF...), 200, "")
	if string(e.Data) != "null" {
		t.Fatalf("delete data: %s", e.Data)
	}
	want := []string{
		"list a-editor articles ",
		"create a-editor articles Winter -title",
		"update a-editor " + sampleView.ID + " Renamed",
		"delete a-editor " + sampleView.ID,
	}
	if !slices.Equal(fv.calls, want) {
		t.Fatalf("calls:\n got %q\nwant %q", fv.calls, want)
	}

	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{views.ErrNotFound, 404, "not_found"},
		{views.ErrConflict, 409, "conflict"},
		{views.ErrForbidden, 403, "forbidden"},
		{views.ValidationError{Fields: map[string]string{"query": "The query uses fields you cannot read."}}, 422, "validation_failed"},
		{errors.Join(views.ErrUnavailable, content.ErrSchemaUnavailable), 503, "schema_unavailable"},
		{errors.Join(views.ErrUnavailable, errors.New("pq: secret")), 503, "service_unavailable"},
	} {
		fv.err = tc.err
		w := call(a, "DELETE", "/api/v1/views/"+sampleView.ID, "", withCSRF...)
		if expect(t, w, tc.status, tc.code); strings.Contains(w.Body.String(), "secret") {
			t.Fatal("view error text leaked")
		}
	}
}

// specFor fetches the live document with headers.
func specFor(t *testing.T, a *api, headers ...string) (map[string]map[string]any, map[string]map[string]any, string) {
	t.Helper()
	w := call(a, "GET", "/api/v1/openapi.json", "", headers...)
	var doc struct {
		Paths      map[string]map[string]any `json:"paths"`
		Components map[string]map[string]any `json:"components"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
		t.Fatalf("openapi: %d %s", w.Code, w.Body)
	}
	return doc.Paths, doc.Components, w.Body.String()
}

func TestOpenAPIPerPrincipalCollections(t *testing.T) {
	a, _ := testAPI(t)
	field := func(name, typ string) enrollment.Field {
		return enrollment.Field{Name: name, Label: name, Type: typ, Widget: "text", Nullable: true}
	}
	authors := enrollment.Collection{Name: "authors", Label: "Authors", PrimaryKey: "id", Fields: []enrollment.Field{field("id", "integer"), field("name", "string"), field("salary", "decimal-string")}}
	editorArticles := enrollment.Collection{Name: "articles", Label: "Articles", PrimaryKey: "id", Fields: []enrollment.Field{
		field("id", "integer"), field("title", "string"), field("body", "string"), field("restricted", "boolean"), field("published_at", "datetime"), field("views", "bigint-string"),
		{Name: "author", Label: "Author", Type: "integer", Widget: "relation", TargetCollection: "authors"},
		{Name: "coauthors", Label: "Co-authors", Type: "relation-list", Widget: "multi-relation", TargetCollection: "authors"},
	}}
	// Anonymous reads two article fields only and no PK: no detail path.
	anonArticles := enrollment.Collection{Name: "articles", Label: "Articles", Fields: []enrollment.Field{field("title", "string"), field("restricted", "boolean")}}
	a.schema = func(_ context.Context, p identity.Principal) (enrollment.Schema, error) {
		switch p.Kind {
		case identity.KindSession:
			return enrollment.Schema{Collections: []enrollment.Collection{editorArticles, authors}}, nil
		case identity.KindToken:
			return enrollment.Schema{}, errors.New("catalog drift on private_table")
		}
		return enrollment.Schema{Collections: []enrollment.Collection{anonArticles}}, nil
	}

	paths, components, raw := specFor(t, a)
	if got := operations(paths); !slices.Equal(got, []string{"GET /api/v1/items/articles", "GET /api/v1/openapi.json", "GET /api/v1/schema", "POST /api/v1/session"}) {
		t.Fatalf("anonymous operations: %v", got)
	}
	for _, leak := range []string{"authors", "Item_authors", `"body"`, "salary", "coauthors", "published_at", "{collection}", "parameters/Collection"} {
		if strings.Contains(raw, leak) {
			t.Errorf("anonymous document leaks %q", leak)
		}
	}
	if _, ok := components["schemas"]["Item"]; ok {
		t.Error("template item schema served")
	}
	item, _ := components["schemas"]["Item_articles"].(map[string]any)
	props, _ := item["properties"].(map[string]any)
	if item["x-tsuzuri-collection"] != "articles" || len(props) != 2 || props["title"] == nil || props["restricted"] == nil || item["required"] != nil {
		t.Fatalf("anonymous item schema: %v", item)
	}
	list := paths["/api/v1/items/articles"]["get"].(map[string]any)
	if list["operationId"] != "listItems_articles" {
		t.Fatalf("operationId: %v", list["operationId"])
	}
	params := map[string]any{}
	for _, p := range list["parameters"].([]any) {
		m := p.(map[string]any)
		if ref, ok := m["$ref"].(string); ok {
			params[ref] = true
		} else {
			params[m["name"].(string)] = m
		}
	}
	enum := func(name string) []string {
		s := params[name].(map[string]any)["schema"].(map[string]any)["items"].(map[string]any)["enum"].([]any)
		out := make([]string, len(s))
		for i, v := range s {
			out[i] = v.(string)
		}
		return out
	}
	if !slices.Equal(enum("fields"), []string{"title", "restricted"}) || !slices.Equal(enum("sort"), []string{"title", "-title", "restricted", "-restricted"}) || params["expand"] != nil {
		t.Fatalf("anonymous parameters: %v", params)
	}
	if params["#/components/parameters/Search"] != true || params["#/components/parameters/Cursor"] != true {
		t.Fatalf("shared parameters missing: %v", params)
	}

	paths, components, raw = specFor(t, a, "Cookie", editorCookie)
	for _, op := range []string{"GET /api/v1/items/articles", "GET /api/v1/items/articles/{id}", "GET /api/v1/items/authors", "GET /api/v1/items/authors/{id}", "GET /api/v1/views"} {
		if !slices.Contains(operations(paths), op) {
			t.Errorf("editor misses %s", op)
		}
	}
	if strings.Contains(raw, "{collection}") || strings.Contains(raw, "private_table") {
		t.Error("templates served to editor")
	}
	item = components["schemas"]["Item_articles"].(map[string]any)
	props = item["properties"].(map[string]any)
	if len(props) != len(editorArticles.Fields) {
		t.Fatalf("editor item properties: %v", props)
	}
	author := props["author"].(map[string]any)
	if !reflect.DeepEqual(author["type"], []any{"integer", "object", "null"}) || len(author["oneOf"].([]any)) != 3 {
		t.Fatalf("relation schema: %v", author)
	}
	expanded := author["oneOf"].([]any)[1].(map[string]any)["properties"].(map[string]any)
	if len(expanded) != 3 || expanded["salary"].(map[string]any)["type"].([]any)[0] != "string" {
		t.Fatalf("expanded relation: %v", expanded)
	}
	junction := props["coauthors"].(map[string]any)
	if !reflect.DeepEqual(junction["required"], []any{"items", "hasMore"}) {
		t.Fatalf("junction schema: %v", junction)
	}
	if props["published_at"].(map[string]any)["format"] != "date-time" || props["views"].(map[string]any)["type"].([]any)[0] != "string" {
		t.Fatalf("scalar types: %v %v", props["published_at"], props["views"])
	}
	detail := paths["/api/v1/items/articles/{id}"]["get"].(map[string]any)
	var idType any
	for _, p := range detail["parameters"].([]any) {
		if m := p.(map[string]any); m["name"] == "id" {
			idType = m["schema"].(map[string]any)["type"]
		}
	}
	if idType != "integer" {
		t.Fatalf("detail id parameter: %v", detail["parameters"])
	}
	if components["schemas"]["Item_authors"].(map[string]any)["x-tsuzuri-collection"] != "authors" {
		t.Fatal("authors component missing")
	}

	// Metadata failure fails closed without details.
	w := call(a, "GET", "/api/v1/openapi.json", "", "Authorization", "Bearer tsz_admin")
	if expect(t, w, http.StatusServiceUnavailable, "schema_unavailable"); strings.Contains(w.Body.String(), "private_table") {
		t.Fatal("schema error leaked")
	}
}
