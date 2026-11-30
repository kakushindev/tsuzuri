package content

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/doug-martin/goqu/v9"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
)

func scalar(name, typ, sqlType string) enrollment.ModelField {
	return enrollment.ModelField{Field: enrollment.Field{Name: name, Label: name, Type: typ}, SQLType: sqlType}
}

func fk(name, target string) enrollment.ModelField {
	f := scalar(name, "integer", "int4")
	f.Widget, f.Relation, f.TargetCollection = "relation", true, target
	return f
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// fixture builds a policy snapshot directly: articles (row rule
// restricted = false) with an author FK and a tag junction.
func fixture() *view {
	tags := enrollment.ModelField{Field: enrollment.Field{Name: "tags", Label: "tags", Type: "relation-list", Widget: "multi-relation", TargetCollection: "tags"},
		Relation: true, Junction: true, JunctionSchema: "reference", JunctionTable: "article_tags", SourceColumn: "article_id", TargetColumn: "tag_id"}
	v := newView(policy.Grants{})
	v.colls["articles"] = &coll{
		model: enrollment.Model{Name: "articles", Schema: "ref erence", Table: `art"icles`, PrimaryKey: "id", PrimaryKeyType: "integer", PrimaryKeySQL: "int4",
			Fields: []enrollment.ModelField{
				scalar("id", "integer", "int4"), scalar("title", "string", "text"), scalar("body", "string", "text"),
				scalar("restricted", "boolean", "bool"), scalar("views", "integer", "int2"), scalar("big", "bigint-string", "int8"),
				scalar("price", "decimal-string", "numeric"), scalar("ratio", "number", "float8"), scalar("meta", "json", "jsonb"),
				scalar("published_at", "datetime", "timestamptz"), scalar("day", "date", "date"), scalar("ref", "uuid", "uuid"),
				scalar("secret", "string", "text"), fk("author_id", "authors"), tags,
			}},
		grant: policy.Grant{
			Read: set("id", "title", "body", "restricted", "views", "big", "price", "ratio", "meta", "published_at", "day", "ref", "author_id", "tags"),
			Rows: []policy.Predicate{{Field: "restricted", Op: "eq", Value: false}},
		},
	}
	v.colls["authors"] = &coll{
		model: enrollment.Model{Name: "authors", Schema: "reference", Table: "authors", PrimaryKey: "id", PrimaryKeyType: "integer", PrimaryKeySQL: "int4",
			Fields: []enrollment.ModelField{scalar("id", "integer", "int4"), scalar("name", "string", "text"), scalar("email", "string", "text"), fk("mentor_id", "authors")}},
		grant: policy.Grant{Read: set("id", "name", "mentor_id"), Rows: []policy.Predicate{{Field: "name", Op: "not_null"}}},
	}
	v.colls["tags"] = &coll{
		model: enrollment.Model{Name: "tags", Schema: "reference", Table: "tags", PrimaryKey: "id", PrimaryKeyType: "integer", PrimaryKeySQL: "int4",
			Fields: []enrollment.ModelField{scalar("id", "integer", "int4"), scalar("label", "string", "text")}},
		grant: policy.Grant{Read: set("id", "label")},
	}
	return v
}

func validation(t *testing.T, err error) map[string]string {
	t.Helper()
	var v ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	return v.Fields
}

func list(r ListRequest) ListRequest {
	if r.Collection == "" {
		r.Collection = "articles"
	}
	return r
}

func TestCursorRoundTripTamperAndBinding(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	title, id := "Winter notes", "42"
	values := []*string{&title, nil, &id}
	editor := identity.Principal{Kind: identity.KindSession, AccountID: "a1", Role: identity.RoleEditor}
	aad := cursorAAD(editor, []byte(`{"c":"articles"}`))
	token, err := sealCursor(key, aad, values)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(token, "Winter") || strings.ContainsAny(token, "+/=") {
		t.Fatalf("cursor is not opaque base64url: %s", token)
	}
	got, err := openCursor(key, aad, token, 3)
	if err != nil || *got[0] != title || got[1] != nil || *got[2] != id {
		t.Fatalf("round trip: %v %v", got, err)
	}
	raw := []byte(token)
	for i := range raw {
		tampered := slices.Clone(raw)
		tampered[i] ^= 1
		if _, err := openCursor(key, aad, string(tampered), 3); err == nil {
			t.Fatalf("tampered byte %d accepted", i)
		}
	}
	other := identity.Principal{Kind: identity.KindSession, AccountID: "a2", Role: identity.RoleEditor}
	for name, bad := range map[string][]byte{
		"principal":  cursorAAD(other, []byte(`{"c":"articles"}`)),
		"anonymous":  cursorAAD(identity.Principal{Kind: identity.KindAnonymous}, []byte(`{"c":"articles"}`)),
		"role":       cursorAAD(identity.Principal{Kind: identity.KindSession, AccountID: "a1", Role: identity.RoleAdmin}, []byte(`{"c":"articles"}`)),
		"token":      cursorAAD(identity.Principal{Kind: identity.KindToken, TokenID: "a1", Role: identity.RoleEditor}, []byte(`{"c":"articles"}`)),
		"collection": cursorAAD(editor, []byte(`{"c":"authors"}`)),
	} {
		if _, err := openCursor(key, bad, token, 3); err == nil {
			t.Errorf("cursor accepted with foreign %s", name)
		}
	}
	if _, err := openCursor(bytes.Repeat([]byte{8}, 32), aad, token, 3); err == nil {
		t.Error("cursor accepted under another key")
	}
	if _, err := openCursor(key, aad, token, 2); err == nil {
		t.Error("cursor accepted for another sort shape")
	}
	if _, err := sealCursor(key[:31], aad, values); err == nil {
		t.Error("short key accepted")
	}
	for _, junk := range []string{"", "!!", "AAAA", strings.Repeat("A", maxCursor+4)} {
		if _, err := openCursor(key, aad, junk, 3); err == nil {
			t.Errorf("junk cursor %q accepted", junk[:min(len(junk), 8)])
		}
	}
	nullKey, err := sealCursor(key, aad, []*string{&title, nil, nil})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCursor(key, aad, nullKey, 3); err == nil {
		t.Error("cursor without primary key accepted")
	}
}

func TestCursorBindsNormalizedQuery(t *testing.T) {
	v := fixture()
	bind := func(r ListRequest) string {
		p, err := planList(v, list(r))
		if err != nil {
			t.Fatal(err)
		}
		return string(p.binding)
	}
	a := bind(ListRequest{Sort: []string{"-title"}, Filters: []Filter{{"views", "gt", []string{"3"}}, {"ref", "eq", []string{"AAAAAAAA-0000-4000-8000-000000000000"}}}})
	b := bind(ListRequest{Sort: []string{"-title"}, Filters: []Filter{{"ref", "eq", []string{"aaaaaaaa-0000-4000-8000-000000000000"}}, {"views", "gt", []string{"03"}}}})
	if a != b {
		t.Fatalf("equivalent queries bound differently:\n%s\n%s", a, b)
	}
	for _, r := range []ListRequest{
		{Sort: []string{"title"}, Filters: []Filter{{"views", "gt", []string{"3"}}, {"ref", "eq", []string{"aaaaaaaa-0000-4000-8000-000000000000"}}}},
		{Sort: []string{"-title"}, Filters: []Filter{{"views", "gt", []string{"4"}}, {"ref", "eq", []string{"aaaaaaaa-0000-4000-8000-000000000000"}}}},
		{Sort: []string{"-title"}, Filters: []Filter{{"views", "gt", []string{"3"}}, {"ref", "eq", []string{"aaaaaaaa-0000-4000-8000-000000000000"}}}, Search: "x"},
	} {
		if bind(r) == a {
			t.Errorf("different query shares cursor binding: %+v", r)
		}
	}
}

func TestTypedValues(t *testing.T) {
	for _, tt := range []struct {
		typ, sql, in, want string
		ok                 bool
	}{
		{"integer", "int4", "42", "42", true},
		{"integer", "int4", "-0042", "-42", true},
		{"integer", "int4", "2147483648", "", false},
		{"integer", "int2", "40000", "", false},
		{"integer", "int4", "1.5", "", false},
		{"integer", "int4", "", "", false},
		{"bigint-string", "int8", "9223372036854775807", "9223372036854775807", true},
		{"bigint-string", "int8", "9223372036854775808", "", false},
		{"number", "float8", "1.25", "1.25", true},
		{"number", "float8", "NaN", "", false},
		{"number", "float8", "inf", "", false},
		{"number", "float8", "0x1p-2", "", false},
		{"decimal-string", "numeric", "-12.3400", "-12.3400", true},
		{"decimal-string", "numeric", "1e5", "", false},
		{"decimal-string", "numeric", "NaN", "", false},
		{"string", "text", "it's", "it's", true},
		{"string", "text", "a\x00b", "", false},
		{"string", "text", strings.Repeat("x", maxValue+1), "", false},
		{"uuid", "uuid", "AAAAAAAA-0000-4000-8000-000000000000", "aaaaaaaa-0000-4000-8000-000000000000", true},
		{"uuid", "uuid", "not-a-uuid", "", false},
		{"boolean", "bool", "true", "true", true},
		{"boolean", "bool", "1", "", false},
		{"date", "date", "2026-11-30", "2026-11-30", true},
		{"date", "date", "2026-02-30", "", false},
		{"datetime", "timestamptz", "2026-11-30T10:00:00+02:00", "2026-11-30 08:00:00", true},
		{"datetime", "timestamptz", "2026-11-30T10:00:00.5Z", "2026-11-30 10:00:00.5", true},
		{"datetime", "timestamptz", "2026-11-30 10:00:00", "", false},
		{"time", "time", "10:30:00", "10:30:00", true},
		{"time", "time", "25:00:00", "", false},
		{"json", "jsonb", "{}", "", false},
	} {
		got, ok := typedValue(tt.typ, tt.sql, tt.in)
		if ok != tt.ok || ok && got != tt.want {
			t.Errorf("%s %q: got %q %v; want %q %v", tt.typ, tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestOperatorsByType(t *testing.T) {
	ops := func(f enrollment.Field) string { return strings.Join(Operators(f), ",") }
	for _, tt := range []struct {
		f    enrollment.Field
		want string
	}{
		{enrollment.Field{Type: "string", Widget: "text"}, "eq,ne,lt,lte,gt,gte,in,contains,is_null,not_null"},
		{enrollment.Field{Type: "integer", Widget: "number"}, "eq,ne,lt,lte,gt,gte,in,is_null,not_null"},
		{enrollment.Field{Type: "datetime", Widget: "datetime"}, "eq,ne,lt,lte,gt,gte,in,is_null,not_null"},
		{enrollment.Field{Type: "uuid", Widget: "text"}, "eq,ne,in,is_null,not_null"},
		{enrollment.Field{Type: "boolean", Widget: "checkbox"}, "eq,ne,is_null,not_null"},
		{enrollment.Field{Type: "json", Widget: "json"}, "is_null,not_null"},
		{enrollment.Field{Type: "integer", Widget: "relation"}, "eq,in,is_null,not_null"},
		{enrollment.Field{Type: "relation-list", Widget: "multi-relation"}, ""},
	} {
		if got := ops(tt.f); got != tt.want {
			t.Errorf("%+v: got %s; want %s", tt.f, got, tt.want)
		}
	}
}

func TestAuthorizationPrecedesValidation(t *testing.T) {
	v := fixture()
	if _, err := planList(v, ListRequest{Collection: "secrets", Limit: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown collection: %v", err)
	}
	for _, r := range []ListRequest{
		{Fields: []string{"secret"}},
		{Fields: []string{"nope"}},
		{Sort: []string{"-secret"}},
		{Expand: []string{"secret"}},
		{Filters: []Filter{{"secret", "eq", []string{"x"}}}},
		// An unreadable field wins over invalid values or operators elsewhere.
		{Filters: []Filter{{"views", "bogus", nil}, {"secret", "bogus", nil}}},
		{Sort: []string{""}},
	} {
		if _, err := planList(v, list(r)); !errors.Is(err, ErrForbidden) {
			t.Errorf("%+v: got %v; want ErrForbidden", r, err)
		}
	}
	if _, err := planGet(v, "articles", []string{"secret"}, nil); !errors.Is(err, ErrForbidden) {
		t.Errorf("get unreadable field: %v", err)
	}
	v.colls["articles"].grant.Read["id"] = false
	if _, err := planGet(v, "articles", nil, nil); !errors.Is(err, ErrForbidden) {
		t.Errorf("get without readable primary key: %v", err)
	}
}

func TestValidationKeys(t *testing.T) {
	v := fixture()
	many := make([]string, maxInValues+1)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	for _, tt := range []struct {
		r   ListRequest
		key string
	}{
		{ListRequest{Fields: []string{}}, "fields"},
		{ListRequest{Fields: []string{"id", "id"}}, "fields"},
		{ListRequest{Sort: []string{"author_id"}}, "sort"},
		{ListRequest{Sort: []string{"tags"}}, "sort"},
		{ListRequest{Sort: []string{"meta"}}, "sort"},
		{ListRequest{Sort: []string{"title", "-title"}}, "sort"},
		{ListRequest{Sort: []string{"id", "title", "body", "views", "big"}}, "sort"},
		{ListRequest{Expand: []string{"title"}}, "expand"},
		{ListRequest{Expand: []string{"author_id", "author_id"}}, "expand"},
		{ListRequest{Fields: []string{"title"}, Expand: []string{"author_id"}}, "expand"},
		{ListRequest{Filters: []Filter{{"views", "contains", []string{"1"}}}}, "filter[views][contains]"},
		{ListRequest{Filters: []Filter{{"views", "eq", []string{"x"}}}}, "filter[views][eq]"},
		{ListRequest{Filters: []Filter{{"views", "eq", []string{"1", "2"}}}}, "filter[views][eq]"},
		{ListRequest{Filters: []Filter{{"views", "in", many}}}, "filter[views][in]"},
		{ListRequest{Filters: []Filter{{"views", "in", nil}}}, "filter[views][in]"},
		{ListRequest{Filters: []Filter{{"views", "is_null", []string{"false"}}}}, "filter[views][is_null]"},
		{ListRequest{Filters: []Filter{{"ref", "lt", []string{"aaaaaaaa-0000-4000-8000-000000000000"}}}}, "filter[ref][lt]"},
		{ListRequest{Filters: []Filter{{"restricted", "in", []string{"true"}}}}, "filter[restricted][in]"},
		{ListRequest{Filters: []Filter{{"meta", "eq", []string{"{}"}}}}, "filter[meta][eq]"},
		{ListRequest{Filters: []Filter{{"tags", "eq", []string{"1"}}}}, "filter[tags][eq]"},
		{ListRequest{Filters: []Filter{{"author_id", "gt", []string{"1"}}}}, "filter[author_id][gt]"},
		{ListRequest{Filters: []Filter{{"title", "bogus", []string{"1"}}}}, "filter[title][bogus]"},
		{ListRequest{Filters: slices.Repeat([]Filter{{"views", "gt", []string{"1"}}}, maxFilters+1)}, "filter"},
		{ListRequest{Search: strings.Repeat("あ", maxSearch+1)}, "search"},
		{ListRequest{Search: "\xff"}, "search"},
	} {
		_, err := planList(v, list(tt.r))
		if fields := validation(t, err); fields[tt.key] == "" {
			t.Errorf("%+v: got %v; want key %s", tt.r, fields, tt.key)
		}
	}
	if _, err := planList(v, list(ListRequest{Search: strings.Repeat("あ", maxSearch), Filters: []Filter{{"views", "is_null", []string{"true"}}, {"title", "not_null", nil}}})); err != nil {
		t.Errorf("valid request rejected: %v", err)
	}
	v.colls["tags"].grant.Read = set("id")
	if fields := validation(t, func() error { _, err := planList(v, ListRequest{Collection: "tags", Search: "x"}); return err }()); fields["search"] == "" {
		t.Errorf("search without readable strings: %v", fields)
	}
}

func TestPrimaryKeyTiebreak(t *testing.T) {
	v := fixture()
	order := func(sort ...string) string {
		p, err := planList(v, list(ListRequest{Sort: sort}))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, k := range p.sort {
			s := k.column
			if k.desc {
				s = "-" + s
			}
			out = append(out, s)
		}
		return strings.Join(out, ",")
	}
	for in, want := range map[string]string{
		"":             "id",
		"-title":       "-title,-id",
		"title,-views": "title,-views,id",
		"-id":          "-id",
		"views,id":     "views,id",
	} {
		var sort []string
		if in != "" {
			sort = strings.Split(in, ",")
		}
		if got := order(sort...); got != want {
			t.Errorf("sort %q: got %s", in, got)
		}
	}
	// Unreadable primary key still breaks ties, but is not an API name.
	v.colls["articles"].grant.Read["id"] = false
	p, err := planList(v, list(ListRequest{Sort: []string{"title"}}))
	if err != nil || len(p.sort) != 2 || p.sort[1].column != "id" || p.sort[1].name != "" {
		t.Fatalf("hidden primary key tiebreak: %+v %v", p.sort, err)
	}
}

func TestSQLBindsEveryValue(t *testing.T) {
	v := fixture()
	evil := `x'); DROP TABLE reference.articles; --`
	p, err := planList(v, list(ListRequest{
		Filters: []Filter{{"title", "eq", []string{evil}}, {"body", "contains", []string{`50%_off\`}}, {"views", "in", []string{"1", "2"}},
			{"published_at", "gte", []string{"2026-01-01T00:00:00Z"}}},
		Search: "a_b%",
		Sort:   []string{"-title"},
		Expand: []string{"author_id", "tags"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	b := "bbb"
	sql, args, err := listSQL(p, []*string{&b, &b}, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{evil, "DROP", "50%", "a_b", "2026", "bbb", "HH24", "'"} {
		if strings.Contains(sql, s) {
			t.Errorf("value %q interpolated into SQL:\n%s", s, sql)
		}
	}
	for _, s := range []string{`"ref erence"."art""icles" AS "t"`, `"reference"."article_tags" AS`, `"reference"."authors" AS`,
		`("t"."restricted" = CAST(CAST($`, `"t"."body" ILIKE CAST($`, `AS text) AS int2), CAST(CAST($`, `"t"."title" DESC NULLS LAST, "t"."id" DESC NULLS LAST LIMIT $`,
		`("t"."published_at" >= CAST(CAST($`, `ORDER BY "x2"."id" ASC LIMIT $`, `to_char(CAST("p"."c9" AS timestamptz), $`} {
		if !strings.Contains(sql, s) {
			t.Errorf("SQL lacks %q:\n%s", s, sql)
		}
	}
	bound := fmt.Sprint(args...)
	for _, w := range []string{"false", evil, `%50\%\_off\\%`, "2026-01-01 00:00:00", `%a\_b\%%`, "bbb", `YYYY-MM-DD"T"HH24:MI:SS.US"Z"`, "21"} {
		if !slices.ContainsFunc(args, func(a any) bool { return fmt.Sprint(a) == w }) {
			t.Errorf("value %q not bound: %s", w, bound)
		}
	}
	if last := fmt.Sprint(args[len(args)-1]); last != "11" {
		t.Errorf("limit+1 not bound last: %s", last)
	}
	placeholders := regexp.MustCompile(`\$([0-9]+)`).FindAllStringSubmatch(sql, -1)
	if len(placeholders) != len(args) {
		t.Errorf("%d placeholders for %d args", len(placeholders), len(args))
	}
	for i, m := range placeholders {
		if m[1] != strconv.Itoa(i+1) {
			t.Errorf("placeholder %s out of order", m[0])
		}
	}
	// Count uses the same predicates but neither keyset nor limit.
	count, cargs, err := countSQL(p)
	if err != nil || !strings.HasPrefix(count, `SELECT COUNT(*) FROM "ref erence"."art""icles" AS "t" WHERE`) || strings.Contains(count, "LIMIT") ||
		len(cargs) != 8 || strings.Contains(count, "DROP") {
		t.Errorf("count query: %s %v %v", count, cargs, err)
	}
	get, gargs, err := getSQL(p, "7")
	if err != nil || !strings.Contains(get, `("t"."restricted" = CAST(CAST($`) || !strings.Contains(get, `("t"."id" = CAST(CAST($`) ||
		!slices.Contains(gargs, any("7")) || strings.Contains(get, "ORDER BY \"t\"") {
		t.Errorf("detail query ignores row predicates: %s %v %v", get, gargs, err)
	}
}

func TestRelationsResolveVisibility(t *testing.T) {
	v := fixture()
	p, err := planList(v, list(ListRequest{Fields: []string{"id", "author_id", "tags"}, Filters: []Filter{{"author_id", "is_null", nil}, {"author_id", "eq", []string{"3"}}}}))
	if err != nil {
		t.Fatal(err)
	}
	sql, _, err := listSQL(p, nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`(("t"."author_id" IS NULL) OR NOT EXISTS (SELECT 1 FROM "reference"."authors" AS "x1" WHERE (("x1"."id" = "t"."author_id") AND ("x1"."name" IS NOT NULL))))`, // hidden target behaves as null
		`(("t"."author_id" = CAST(CAST($3 AS text) AS int4)) AND EXISTS (SELECT 1 FROM "reference"."authors" AS "x2" WHERE (("x2"."id" = "t"."author_id") AND ("x2"."name" IS NOT NULL))))`,
		`(SELECT CAST("x3"."id" AS text) FROM "reference"."authors" AS "x3" WHERE (("x3"."id" = "p"."c1") AND ("x3"."name" IS NOT NULL)))`,
		`json_agg("z"."v" ORDER BY "z"."o")`,
		`INNER JOIN "reference"."tags" AS "x4" ON ("x4"."id" = "x5"."tag_id") WHERE (("x5"."article_id" = "p"."k") AND TRUE) ORDER BY "x4"."id" ASC LIMIT $`,
	} {
		if !strings.Contains(sql, s) {
			t.Errorf("SQL lacks %q:\n%s", s, sql)
		}
	}
	// Expanded FK: readable non-relation fields of the target only.
	p, err = planList(v, list(ListRequest{Expand: []string{"author_id"}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range p.outputs {
		if o.field.Name == "author_id" {
			var names []string
			for _, f := range o.expanded {
				names = append(names, f.Name)
			}
			if strings.Join(names, ",") != "id,name" {
				t.Errorf("expanded fields: %v", names)
			}
		}
	}
	// Default projection: every readable field in model order.
	var names []string
	for _, o := range p.outputs {
		names = append(names, o.field.Name)
	}
	if strings.Join(names, ",") != "id,title,body,restricted,views,big,price,ratio,meta,published_at,day,ref,author_id,tags" {
		t.Errorf("default fields: %v", names)
	}
}

func TestRenderTypes(t *testing.T) {
	v := fixture()
	p, err := planList(v, list(ListRequest{Fields: []string{"id", "title", "big", "price", "ratio", "meta", "published_at", "restricted", "author_id", "tags"}, Expand: []string{"tags"}}))
	if err != nil {
		t.Fatal(err)
	}
	s := func(x string) *string { return &x }
	var items []string
	for i := range maxJunctionItems + 1 {
		items = append(items, fmt.Sprintf(`["%d","tag%d"]`, i, i))
	}
	item, err := p.item([]*string{s("1"), s(`a "quoted" <b>`), s("false"), s("9223372036854775807"), s("0.10"), s("NaN"), s(`{"a": [1]}`),
		s("2026-11-30T10:00:00.000000Z"), nil, s("[" + strings.Join(items, ",") + "]")})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	d := json.NewDecoder(bytes.NewReader(item))
	d.UseNumber()
	if err := d.Decode(&got); err != nil {
		t.Fatalf("invalid JSON %s: %v", item, err)
	}
	want := map[string]any{"id": json.Number("1"), "title": `a "quoted" <b>`, "big": "9223372036854775807", "price": "0.10", "ratio": nil,
		"meta": map[string]any{"a": []any{json.Number("1")}}, "published_at": "2026-11-30T10:00:00.000000Z", "restricted": false, "author_id": nil}
	for k, w := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(w) {
			t.Errorf("%s: got %#v; want %#v", k, got[k], w)
		}
	}
	tags := got["tags"].(map[string]any)
	list := tags["items"].([]any)
	if tags["hasMore"] != true || len(list) != maxJunctionItems || fmt.Sprint(list[0]) != "map[id:0 label:tag0]" {
		t.Errorf("junction: %v", tags)
	}
	empty, err := p.item([]*string{s("1"), nil, nil, nil, nil, nil, nil, nil, s("5"), nil})
	if err != nil || !strings.Contains(string(empty), `"tags":{"items":[],"hasMore":false}`) || !strings.Contains(string(empty), `"author_id":5`) {
		t.Errorf("empty junction / FK id: %s %v", empty, err)
	}
}

// row is an in-memory record: nullable integer sort keys, then a unique pk.
type row []*int

func after(r row, k []sortKey, values []*string, terms [][]keyCond) bool {
	for _, term := range terms {
		ok := true
		for _, c := range term {
			x := r[c.key]
			var v int
			if values[c.key] != nil {
				v, _ = strconv.Atoi(*values[c.key])
			}
			switch c.kind {
			case keyNull:
				ok = ok && x == nil
			case keyEqual:
				ok = ok && x != nil && *x == v
			case keyAfter:
				later := x != nil && (*x > v && !k[c.key].desc || *x < v && k[c.key].desc)
				ok = ok && (later || x == nil && c.key < len(k)-1)
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// compare implements ORDER BY k dir NULLS LAST, …
func compare(k []sortKey, a, b row) int {
	for i := range k {
		switch {
		case a[i] == nil && b[i] == nil:
			continue
		case a[i] == nil:
			return 1
		case b[i] == nil:
			return -1
		}
		c := cmp.Compare(*a[i], *b[i])
		if k[i].desc {
			c = -c
		}
		if c != 0 {
			return c
		}
	}
	return 0
}

func TestKeysetPaginationWithDuplicatesAndNulls(t *testing.T) {
	n := func(i int) *int { return &i }
	var data []row
	for i := range 41 {
		var a, b *int
		if i%4 != 0 {
			a = n(i % 3) // heavy duplicates
		}
		if i%5 != 0 {
			b = n(i % 2)
		}
		data = append(data, row{a, b, n((i * 17) % 41)}) // unique, shuffled pk
	}
	for _, shape := range [][]bool{{false}, {true}, {false, true}, {true, false}, {true, true}, {false, false}} {
		var keys []sortKey
		for _, desc := range shape {
			keys = append(keys, sortKey{desc: desc})
		}
		keys = append(keys, sortKey{desc: shape[0]}) // pk follows the first direction
		project := func(r row) row { return append(slices.Clone(r[:len(shape)]), r[2]) }
		var all []row
		for _, r := range data {
			all = append(all, project(r))
		}
		slices.SortFunc(all, func(a, b row) int { return compare(keys, a, b) })
		for _, limit := range []int{1, 3, 7, 50} {
			var got []row
			var cursor []*string
			for pages := 0; ; pages++ {
				if pages > len(all)+1 {
					t.Fatal("pagination does not terminate")
				}
				var page []row
				for _, r := range all {
					if cursor == nil || after(r, keys, cursor, keysetTerms(len(keys), cursor)) {
						page = append(page, r)
					}
				}
				hasMore := len(page) > limit
				page = page[:min(limit, len(page))]
				got = append(got, page...)
				if !hasMore {
					break
				}
				last := page[len(page)-1]
				cursor = make([]*string, len(last))
				for i, x := range last {
					if x != nil {
						s := strconv.Itoa(*x)
						cursor[i] = &s
					}
				}
			}
			if !slices.EqualFunc(got, all, func(a, b row) bool { return compare(keys, a, b) == 0 && *a[len(a)-1] == *b[len(b)-1] }) {
				t.Errorf("shape %v limit %d: pages skipped or duplicated rows (%d of %d)", shape, limit, len(got), len(all))
			}
		}
	}
}

func TestKeysetSQLShape(t *testing.T) {
	keys := []sortKey{{column: "title", sqlType: "text", desc: true}, {column: "id", sqlType: "int4", desc: true}}
	title, id := "B", "9"
	where := func(values []*string) (string, []any) {
		sql, args, err := dialect.From(goqu.T("t")).Where(keyset(keys, "t", values)).Prepared(true).ToSQL()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(sql, `SELECT * FROM "t" WHERE `), args
	}
	got, args := where([]*string{&title, &id})
	want := `((("t"."title" < CAST(CAST($1 AS text) AS text)) OR ("t"."title" IS NULL)) OR (("t"."title" = CAST(CAST($2 AS text) AS text)) AND ("t"."id" < CAST(CAST($3 AS text) AS int4))))`
	if got != want || fmt.Sprint(args) != "[B B 9]" {
		t.Errorf("non-null cursor:\n%s %v\n%s", got, args, want)
	}
	got, args = where([]*string{nil, &id})
	want = `(("t"."title" IS NULL) AND ("t"."id" < CAST(CAST($1 AS text) AS int4)))`
	if got != want || fmt.Sprint(args) != "[9]" {
		t.Errorf("null cursor:\n%s %v\n%s", got, args, want)
	}
}
