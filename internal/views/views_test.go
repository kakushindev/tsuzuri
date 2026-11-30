package views

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"tsuzuri/internal/content"
	"tsuzuri/internal/identity"
)

var session = identity.Principal{Kind: identity.KindSession, AccountID: "a-editor", SessionID: "s"}

// checking returns a Service whose checker answers err; it has no pool, so
// only paths that stop before storage may run.
func checking(err error, loadErr error, seen *[]content.ListRequest) *Service {
	return &Service{check: func(context.Context, identity.Principal) (func(content.ListRequest) error, error) {
		if loadErr != nil {
			return nil, loadErr
		}
		return func(r content.ListRequest) error {
			*seen = append(*seen, r)
			return err
		}, nil
	}}
}

func TestSessionOnly(t *testing.T) {
	var seen []content.ListRequest
	s := checking(nil, nil, &seen)
	ctx := context.Background()
	for _, p := range []identity.Principal{{Kind: identity.KindAnonymous}, {Kind: identity.KindToken, AccountID: "a", TokenID: "t"}} {
		if _, _, err := s.List(ctx, p, "articles", 50, ""); !errors.Is(err, ErrForbidden) {
			t.Fatalf("list as %s: %v", p.Kind, err)
		}
		if _, err := s.Create(ctx, p, "articles", "x", Query{}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("create as %s: %v", p.Kind, err)
		}
		if _, err := s.Update(ctx, p, "7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f", "x", Query{}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("update as %s: %v", p.Kind, err)
		}
		if err := s.Delete(ctx, p, "7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("delete as %s: %v", p.Kind, err)
		}
	}
	// Malformed ids are simply not found, without a database round trip.
	if _, err := s.Update(ctx, session, "1; DROP", "x", Query{}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, session, "../x"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("checked: %v", seen)
	}
}

func TestCreateValidatesAgainstGrants(t *testing.T) {
	ctx := context.Background()
	q := Query{Fields: []string{"id", "title"}, Sort: []string{"-title"}, Filters: []Filter{{Field: "title", Op: "contains", Values: []string{"w"}}}, Search: "x"}
	for _, tc := range []struct {
		err   error
		field string
	}{
		{content.ErrNotFound, "collection"},
		{content.ErrForbidden, "query"},
		{content.ValidationError{Fields: map[string]string{"filter[title][contains]": "Invalid value."}}, "query.filter[title][contains]"},
	} {
		var seen []content.ListRequest
		_, err := checking(tc.err, nil, &seen).Create(ctx, session, "articles", "Winter", q)
		var invalid ValidationError
		if !errors.As(err, &invalid) || invalid.Fields[tc.field] == "" {
			t.Fatalf("%v: got %v", tc.err, err)
		}
		want := content.ListRequest{Collection: "articles", Fields: q.Fields, Sort: q.Sort, Search: "x", Filters: []content.Filter{{Field: "title", Op: "contains", Values: []string{"w"}}}}
		if len(seen) != 1 || seen[0].Collection != want.Collection || seen[0].Search != want.Search || len(seen[0].Filters) != 1 || seen[0].Filters[0].Op != "contains" {
			t.Fatalf("checked %+v", seen)
		}
	}
	var seen []content.ListRequest
	if _, err := checking(errors.New("boom"), nil, &seen).Create(ctx, session, "articles", "Winter", q); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unexpected check error: %v", err)
	}
	_, err := checking(nil, errors.New("drift"), &seen).Create(ctx, session, "articles", "Winter", q)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("load error: %v", err)
	}
}

func TestShape(t *testing.T) {
	var seen []content.ListRequest
	s := checking(nil, nil, &seen)
	ctx := context.Background()
	many := func(n int, v string) []string {
		return strings.Split(strings.TrimSuffix(strings.Repeat(v+",", n), ","), ",")
	}
	for name, tc := range map[string]struct {
		collection, name string
		q                Query
		field            string
	}{
		"empty name":      {"articles", "", Query{}, "name"},
		"long name":       {"articles", strings.Repeat("é", 81), Query{}, "name"},
		"padded name":     {"articles", " x", Query{}, "name"},
		"control name":    {"articles", "a\nb", Query{}, "name"},
		"bad collection":  {"no-such/thing", "x", Query{}, "collection"},
		"too many sorts":  {"articles", "x", Query{Sort: many(5, "a")}, "query.sort"},
		"empty field":     {"articles", "x", Query{Fields: []string{""}}, "query.fields"},
		"unknown op":      {"articles", "x", Query{Filters: []Filter{{Field: "a", Op: "like", Values: []string{"x"}}}}, "query.filters"},
		"null with value": {"articles", "x", Query{Filters: []Filter{{Field: "a", Op: "is_null", Values: []string{"true"}}}}, "query.filters"},
		"empty in":        {"articles", "x", Query{Filters: []Filter{{Field: "a", Op: "in"}}}, "query.filters"},
		"huge in":         {"articles", "x", Query{Filters: []Filter{{Field: "a", Op: "in", Values: many(101, "1")}}}, "query.filters"},
		"two values":      {"articles", "x", Query{Filters: []Filter{{Field: "a", Op: "eq", Values: []string{"1", "2"}}}}, "query.filters"},
		"many filters":    {"articles", "x", Query{Filters: make([]Filter, 17)}, "query.filters"},
		"long search":     {"articles", "x", Query{Search: strings.Repeat("x", 201)}, "query.search"},
	} {
		_, err := s.Create(ctx, session, tc.collection, tc.name, tc.q)
		var invalid ValidationError
		if !errors.As(err, &invalid) || invalid.Fields[tc.field] == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if fields := checkShape("Winter • 冬", Query{Filters: []Filter{{Field: "a", Op: "not_null"}, {Field: "b", Op: "in", Values: many(100, "1")}}}); len(fields) != 0 {
		t.Fatalf("valid shape rejected: %v", fields)
	}
	if len(seen) != 0 {
		t.Fatalf("invalid shapes reached the grant check: %v", seen)
	}
}

func TestListValidation(t *testing.T) {
	var seen []content.ListRequest
	s := checking(nil, nil, &seen)
	for _, tc := range []struct {
		collection, cursor string
		limit              int
		field              string
	}{
		{"", "", 50, "collection"},
		{"a b", "", 50, "collection"},
		{"articles", "", 0, "limit"},
		{"articles", "not-a-cursor", 50, "cursor"},
		{"articles", b64.EncodeToString([]byte("01.7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f")), 50, "cursor"},
	} {
		_, _, err := s.List(context.Background(), session, tc.collection, tc.limit, tc.cursor)
		var invalid ValidationError
		if !errors.As(err, &invalid) || invalid.Fields[tc.field] == "" {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	_, _, err := checking(nil, errors.Join(content.ErrSchemaUnavailable, errors.New("drift")), &seen).List(context.Background(), session, "articles", 50, "")
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, content.ErrSchemaUnavailable) {
		t.Fatalf("load failure: %v", err)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 30, 1, 2, 3, 456789000, time.UTC)
	id := "7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f"
	gotAt, gotID, ok := decodeCursor(encodeCursor(at, id))
	if !ok || !gotAt.Equal(at) || *gotID != id {
		t.Fatalf("round trip: %v %v %v", gotAt, gotID, ok)
	}
	if a, i, ok := decodeCursor(""); !ok || a != nil || i != nil {
		t.Fatal("empty cursor must mean the first page")
	}
}

func TestQueryJSON(t *testing.T) {
	q := Query{Filters: []Filter{{Field: "a", Op: "is_null"}}}
	data, err := json.Marshal(q.normalized())
	if err != nil || string(data) != `{"filters":[{"field":"a","op":"is_null","values":[]}]}` {
		t.Fatalf("%s %v", data, err)
	}
	if q.Filters[0].Values != nil {
		t.Fatal("normalized aliased its input")
	}
	data, _ = json.Marshal(Query{}.normalized())
	if string(data) != `{}` {
		t.Fatalf("empty query: %s", data)
	}
}
