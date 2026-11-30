package policy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"tsuzuri/internal/enrollment"
)

func field(name, typ, widget string) enrollment.ModelField {
	return enrollment.ModelField{Field: enrollment.Field{Name: name, Label: name, Type: typ, Widget: widget}}
}

func relation(name, typ, target string) enrollment.ModelField {
	f := field(name, typ, "relation")
	f.Relation, f.TargetCollection = true, target
	return f
}

func junctionField(name, target string) enrollment.ModelField {
	f := field(name, "relation-list", "multi-relation")
	f.Relation, f.Junction, f.TargetCollection = true, true, target
	return f
}

func fixtureModels() []enrollment.Model {
	return []enrollment.Model{
		{Name: "articles", Label: "Articles", PrimaryKey: "id", Fields: []enrollment.ModelField{
			field("id", "uuid", "text"), field("title", "string", "text"), field("body", "string", "textarea"),
			field("restricted", "boolean", "checkbox"), field("views", "integer", "number"),
			field("big", "bigint-string", "text"), field("price", "decimal-string", "text"), field("meta", "json", "json"),
			relation("author_id", "uuid", "authors"), junctionField("tags", "tags"),
		}},
		{Name: "authors", Label: "Authors", PrimaryKey: "id", Fields: []enrollment.ModelField{field("id", "uuid", "text"), field("name", "string", "text")}},
		{Name: "tags", Label: "Tags", PrimaryKey: "id", Fields: []enrollment.ModelField{field("id", "integer", "number"), field("label", "string", "text")}},
	}
}

func mustDecode(t *testing.T, doc string) definition {
	t.Helper()
	def, err := decodeDefinition([]byte(doc))
	if err != nil {
		t.Fatalf("decode %s: %v", doc, err)
	}
	return def
}

func mustBuild(t *testing.T, models []enrollment.Model, readOnly bool, docs ...string) Grants {
	t.Helper()
	defs := make([]definition, len(docs))
	for i, doc := range docs {
		defs[i] = mustDecode(t, doc)
	}
	g, err := build(models, defs, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const editorArticles = `{"role":"editor","collection":"articles",
 "read":{"fields":["id","title","body","restricted","author_id","tags"],"rows":[{"field":"restricted","op":"eq","value":false}]},
 "write":{"fields":["title","body","author_id"]},"publish":false}`

func TestPolicyDocumentIsStrict(t *testing.T) {
	def := mustDecode(t, editorArticles)
	if def.Role != "editor" || len(def.Read.Rows) != 1 || def.Write == nil || def.Publish {
		t.Fatalf("unexpected policy: %+v", def)
	}
	base := `{"role":"editor","collection":"articles","read":{"fields":["id"]}}`
	for _, input := range []string{
		base + `{}`,
		strings.Replace(base, `"role":"editor"`, `"role":"editor","role":"admin"`, 1),
		strings.Replace(base, `"role":"editor"`, `"Role":"editor"`, 1),
		strings.Replace(base, `"role":"editor"`, `"role":"root"`, 1),
		strings.Replace(base, `"role":"editor"`, `"role":null`, 1),
		strings.Replace(base, `"collection":"articles"`, `"collection":"articles","extra":1`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id","id"]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":null`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":[1]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id"],"rows":[{"field":"id","op":"like","value":"x"}]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id"],"rows":[{"field":"id","op":"eq"}]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id"],"rows":[{"field":"id","op":"is_null","value":true}]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id"],"rows":[{"field":"id","op":"eq","value":null}]`, 1),
		strings.Replace(base, `"fields":["id"]`, `"fields":["id"],"rows":[{"field":"id","op":"eq","value":[1]}]`, 1),
		`{"role":"editor","collection":"articles"}`,
		`{"role":"editor","collection":"articles","read":{"fields":["id"]},"write":{}}`,
		base + strings.Repeat(" ", maxFile),
	} {
		if _, err := decodeDefinition([]byte(input)); err == nil {
			t.Errorf("accepted invalid policy: %.200s", input)
		}
	}
}

func TestAnonymousWriteRejectedAtApply(t *testing.T) {
	for _, input := range []string{
		`{"role":"anonymous","collection":"articles","read":{"fields":["id","title"]},"write":{"fields":["title"]}}`,
		`{"role":"anonymous","collection":"articles","read":{"fields":["id","title"]},"write":{"fields":[]}}`,
		`{"role":"anonymous","collection":"articles","read":{"fields":["id","title"]},"publish":true}`,
	} {
		if _, err := decodeDefinition([]byte(input)); err == nil {
			t.Errorf("accepted anonymous write: %s", input)
		}
	}
	mustDecode(t, `{"role":"anonymous","collection":"articles","read":{"fields":["id","title"]},"publish":false}`)
}

func TestPolicyMustMatchMapping(t *testing.T) {
	m := fixtureModels()[0]
	for _, input := range []string{
		`{"role":"editor","collection":"articles","read":{"fields":["id","secret"]}}`,
		`{"role":"editor","collection":"articles","read":{"fields":["id","title"]},"write":{"fields":["body"]}}`,
		`{"role":"editor","collection":"articles","read":{"fields":["id","title"]},"write":{"fields":["id"]}}`,
		`{"role":"editor","collection":"authors","read":{"fields":["id"]}}`,
	} {
		def := mustDecode(t, input)
		if err := def.check(&m); err == nil {
			t.Errorf("accepted policy outside the mapping: %s", input)
		}
	}
	def := mustDecode(t, editorArticles)
	if err := def.check(&m); err != nil {
		t.Fatal(err)
	}
}

func TestRowPredicatesAreTypeChecked(t *testing.T) {
	m := fixtureModels()[0]
	rows := func(rule string) string {
		return `{"role":"editor","collection":"articles","read":{"fields":["id"],"rows":[` + rule + `]}}`
	}
	valid := map[string]any{
		`{"field":"restricted","op":"eq","value":false}`:                                 false,
		`{"field":"views","op":"ne","value":42}`:                                         int64(42),
		`{"field":"title","op":"eq","value":"Hello"}`:                                    "Hello",
		`{"field":"id","op":"eq","value":"0E8F7A43-2A84-4B1F-9C6D-9A0D2E4B5C6D"}`:        "0e8f7a43-2a84-4b1f-9c6d-9a0d2e4b5c6d",
		`{"field":"big","op":"eq","value":"9223372036854775807"}`:                        "9223372036854775807",
		`{"field":"price","op":"eq","value":"-12.50"}`:                                   "-12.50",
		`{"field":"author_id","op":"eq","value":"0e8f7a43-2a84-4b1f-9c6d-9a0d2e4b5c6d"}`: "0e8f7a43-2a84-4b1f-9c6d-9a0d2e4b5c6d",
		`{"field":"meta","op":"is_null"}`:                                                nil,
		`{"field":"body","op":"not_null"}`:                                               nil, // need not be readable
	}
	for rule, want := range valid {
		def := mustDecode(t, rows(rule))
		if err := def.check(&m); err != nil || def.Read.Rows[0].Value != want {
			t.Errorf("%s: got %#v, %v", rule, def.Read.Rows[0].Value, err)
		}
	}
	for _, rule := range []string{
		`{"field":"restricted","op":"eq","value":"false"}`,
		`{"field":"restricted","op":"eq","value":0}`,
		`{"field":"views","op":"eq","value":1.5}`,
		`{"field":"views","op":"eq","value":1e3}`,
		`{"field":"views","op":"eq","value":"42"}`,
		`{"field":"views","op":"eq","value":2147483648}`,
		`{"field":"title","op":"eq","value":7}`,
		`{"field":"title","op":"eq","value":"a\u0000b"}`,
		`{"field":"id","op":"eq","value":"not-a-uuid"}`,
		`{"field":"big","op":"eq","value":9}`,
		`{"field":"big","op":"eq","value":"9223372036854775808"}`,
		`{"field":"big","op":"eq","value":"+9"}`,
		`{"field":"price","op":"eq","value":"NaN"}`,
		`{"field":"price","op":"eq","value":12.5}`,
		`{"field":"meta","op":"eq","value":"{}"}`,
		`{"field":"tags","op":"is_null"}`,
		`{"field":"missing","op":"is_null"}`,
	} {
		def := mustDecode(t, rows(rule))
		if err := def.check(&m); err == nil {
			t.Errorf("accepted ill-typed predicate %s", rule)
		}
	}
	// Normalized values survive storage and reload unchanged.
	def := mustDecode(t, rows(`{"field":"views","op":"eq","value":42}`))
	if err := def.check(&m); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	again := mustDecode(t, string(data))
	if err := again.check(&m); err != nil || again.Read.Rows[0].Value != int64(42) {
		t.Fatalf("stored predicate changed: %s %v", data, err)
	}
}

func TestForbiddenFieldsCannotBeUsedIndirectly(t *testing.T) {
	g := mustBuild(t, fixtureModels()[:1], false,
		`{"role":"anonymous","collection":"articles","read":{"fields":["id","title"],"rows":[{"field":"restricted","op":"eq","value":false}]}}`)
	ok := []Query{
		{Collection: "articles"},
		{Collection: "articles", Fields: []string{"id", "title"}, Filter: []string{"title"}, Sort: []string{"-title", "id"}, Count: true},
	}
	for _, q := range ok {
		if err := g.Check(q); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	for _, q := range []Query{
		{Collection: "articles", Fields: []string{"id", "body"}},
		{Collection: "articles", Filter: []string{"restricted"}},
		{Collection: "articles", Filter: []string{"restricted"}, Count: true},
		{Collection: "articles", Sort: []string{"body"}},
		{Collection: "articles", Sort: []string{"-body"}},
		{Collection: "articles", Fields: []string{"missing"}},
		{Collection: "articles", Expand: []string{"title"}},
	} {
		if err := g.Check(q); !errors.Is(err, ErrForbidden) {
			t.Errorf("%+v: got %v, want ErrForbidden", q, err)
		}
	}
	if err := g.Check(Query{Collection: "authors", Count: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unreadable collection: %v", err)
	}
	grant, found := g.Collection("articles")
	if !found || len(grant.Rows) != 1 || grant.Rows[0].Field != "restricted" || grant.Rows[0].Value != false {
		t.Fatalf("row predicates not carried: %+v", grant)
	}
	grant.Read["body"] = true // copies cannot widen the snapshot
	if err := g.Check(Query{Collection: "articles", Fields: []string{"body"}}); !errors.Is(err, ErrForbidden) {
		t.Fatal("grant copy aliased the snapshot")
	}
}

func TestExpandRequiresReadableTargetAndPrimaryKey(t *testing.T) {
	editor := editorArticles
	// Target collection unreadable: both relations disappear.
	g := mustBuild(t, fixtureModels()[:1], false, editor)
	for _, q := range []Query{
		{Collection: "articles", Expand: []string{"author_id"}},
		{Collection: "articles", Expand: []string{"tags"}},
		{Collection: "articles", Fields: []string{"author_id"}},
		{Collection: "articles", Filter: []string{"tags"}},
	} {
		if err := g.Check(q); !errors.Is(err, ErrForbidden) {
			t.Errorf("%+v: got %v, want ErrForbidden", q, err)
		}
	}
	if grant, _ := g.Collection("articles"); grant.Write["author_id"] {
		t.Error("hidden relation stayed writable")
	}
	// Target readable but its primary key is not.
	g = mustBuild(t, fixtureModels(), false, editor,
		`{"role":"editor","collection":"authors","read":{"fields":["name"]}}`,
		`{"role":"editor","collection":"tags","read":{"fields":["id","label"]}}`)
	if err := g.Check(Query{Collection: "articles", Expand: []string{"author_id"}}); !errors.Is(err, ErrForbidden) {
		t.Errorf("expanded relation with unreadable target key: %v", err)
	}
	if err := g.Check(Query{Collection: "articles", Fields: []string{"tags"}, Expand: []string{"tags"}}); err != nil {
		t.Errorf("visible junction rejected: %v", err)
	}
	// Both targets fully identifiable.
	g = mustBuild(t, fixtureModels(), false, editor,
		`{"role":"editor","collection":"authors","read":{"fields":["id"]}}`,
		`{"role":"editor","collection":"tags","read":{"fields":["id"]}}`)
	if err := g.Check(Query{Collection: "articles", Expand: []string{"author_id", "tags"}, Filter: []string{"author_id"}}); err != nil {
		t.Errorf("visible relations rejected: %v", err)
	}
}

func TestRelationVisibilityFollowsIdentityChain(t *testing.T) {
	// tags.id is itself a FK to an unreadable collection.
	models := []enrollment.Model{
		{Name: "articles", PrimaryKey: "id", Fields: []enrollment.ModelField{field("id", "uuid", "text"), junctionField("tags", "tags")}},
		{Name: "tags", PrimaryKey: "id", Fields: []enrollment.ModelField{relation("id", "uuid", "hidden")}},
	}
	read := func(c string, fields string) string {
		return `{"role":"editor","collection":"` + c + `","read":{"fields":[` + fields + `]}}`
	}
	g := mustBuild(t, models, false, read("articles", `"id","tags"`), read("tags", `"id"`))
	s := g.Schema()
	if len(s.Collections[0].Fields) != 1 || len(s.Collections[1].Fields) != 0 {
		t.Fatalf("hidden relation escaped: %+v", s)
	}
	models[1].Fields[0] = field("id", "uuid", "text")
	s = mustBuild(t, models, false, read("articles", `"id","tags"`), read("tags", `"id"`)).Schema()
	if f := s.Collections[0].Fields; len(f) != 2 || f[1].TargetCollection != "tags" || f[1].Writable {
		t.Fatalf("missing read-only relation: %+v", s)
	}
	empty, err := json.Marshal(mustBuild(t, nil, false).Schema())
	if err != nil || string(empty) != `{"collections":[]}` {
		t.Fatalf("empty schema: %s, %v", empty, err)
	}
}

func TestReadOnlyPrincipalsNeverWrite(t *testing.T) {
	publisher := `{"role":"publisher","collection":"articles","read":{"fields":["id","title","body","restricted"]},
	 "write":{"fields":["title","body","restricted"]},"publish":true}`
	session := mustBuild(t, fixtureModels()[:1], false, publisher)
	token := mustBuild(t, fixtureModels()[:1], true, publisher)
	if grant, _ := session.Collection("articles"); !grant.Publish || !grant.Write["title"] {
		t.Fatalf("session lost its grant: %+v", grant)
	}
	grant, _ := token.Collection("articles")
	if grant.Publish || len(grant.Write) != 0 || !grant.Read["body"] {
		t.Fatalf("token grant: %+v", grant)
	}
	var writable []string
	for _, f := range session.Schema().Collections[0].Fields {
		if f.Writable {
			writable = append(writable, f.Name)
		}
	}
	if strings.Join(writable, ",") != "title,body,restricted" {
		t.Fatalf("session writable fields: %v", writable)
	}
	for _, f := range token.Schema().Collections[0].Fields {
		if f.Writable {
			t.Fatalf("token schema marks %q writable", f.Name)
		}
	}
	// Token collection scope removes everything outside it.
	defs := []definition{{Collection: "articles"}, {Collection: "authors"}}
	if got := scoped(defs, nil); len(got) != 2 {
		t.Fatalf("unscoped token restricted: %+v", got)
	}
	if got := scoped(defs, []string{"authors"}); len(got) != 1 || got[0].Collection != "authors" {
		t.Fatalf("scoped token: %+v", got)
	}
	if got := scoped([]definition{{Collection: "articles"}}, []string{}); len(got) != 0 {
		t.Fatalf("empty scope granted access: %+v", got)
	}
}

func TestEditorFixtureSchema(t *testing.T) {
	models := []enrollment.Model{{Name: "articles", Label: "Articles", PrimaryKey: "id", Fields: []enrollment.ModelField{
		field("id", "uuid", "text"), field("title", "string", "text"), field("body", "string", "textarea"), field("restricted", "boolean", "checkbox"),
	}}}
	g := mustBuild(t, models, false, `{"role":"editor","collection":"articles","read":{"fields":["id","title","body","restricted"],
	 "rows":[{"field":"restricted","op":"eq","value":false}]},"write":{"fields":["title","body"]}}`)
	data, err := json.Marshal(g.Schema())
	want := `{"collections":[{"name":"articles","label":"Articles","primaryKey":"id","editorial":false,"publish":false,"fields":[` +
		`{"name":"id","label":"id","widget":"text","type":"uuid","nullable":false,"writable":false},` +
		`{"name":"title","label":"title","widget":"text","type":"string","nullable":false,"writable":true},` +
		`{"name":"body","label":"body","widget":"textarea","type":"string","nullable":false,"writable":true},` +
		`{"name":"restricted","label":"restricted","widget":"checkbox","type":"boolean","nullable":false,"writable":false}]}]}`
	if err != nil || string(data) != want {
		t.Fatalf("schema:\n%s\nwant:\n%s", data, want)
	}
}

func TestSchemaPrimaryKeyOnlyWhenReadable(t *testing.T) {
	g := mustBuild(t, fixtureModels()[:1], true, `{"role":"anonymous","collection":"articles","read":{"fields":["title"]}}`)
	data, err := json.Marshal(g.Schema())
	if err != nil || strings.Contains(string(data), "primaryKey") {
		t.Fatalf("unreadable primary key exposed: %s %v", data, err)
	}
	if m, ok := g.Model("articles"); !ok || m.PrimaryKey != "id" {
		t.Fatalf("model accessor: %+v %v", m, ok)
	}
	if _, ok := g.Model("authors"); ok {
		t.Fatal("unreadable collection model exposed")
	}
}
