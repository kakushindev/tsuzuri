package access

import (
	"errors"
	"testing"
)

func set(rules map[[2]string][]Rule) *Set {
	return &Set{Acc: &Accountability{User: "u1"}, rules: rules}
}

// Harbor Commons's Photo Intake API policy: create name/description/photo with
// status preset to "pending" (PRD §2).
func galleryRules() *Set {
	return set(map[[2]string][]Rule{
		{"gallery_submissions", "create"}: {{Fields: []string{"name", "description", "photo"}, Presets: map[string]any{"status": "pending"}}},
	})
}

func TestPrepareWritePresetsAndFields(t *testing.T) {
	s := galleryRules()
	out, err := s.PrepareWrite("gallery_submissions", "create", map[string]any{"name": "x", "photo": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "pending" || out["name"] != "x" {
		t.Fatalf("presets not applied: %v", out)
	}
	_, err = s.PrepareWrite("gallery_submissions", "create", map[string]any{"name": "x", "status": "approved"})
	var we *WriteError
	if !errors.As(err, &we) || we.Status != 403 || we.Field != "status" {
		t.Fatalf("writing a field outside the rule must be 403 on that field, got %v", err)
	}
	if _, err := s.PrepareWrite("gallery_submissions", "update", map[string]any{"name": "x"}); err == nil {
		t.Fatal("no update rule: update must be refused")
	}
	if _, err := s.PrepareWrite("voting_votes", "create", map[string]any{}); err == nil {
		t.Fatal("no rules for the collection: create must be refused")
	}
}

func TestPrepareWriteValidationAndUnion(t *testing.T) {
	s := set(map[[2]string][]Rule{
		{"comments", "create"}: {
			{Fields: []string{"comment"}, Validation: map[string]any{"comment": map[string]any{"_nnull": true}}},
		},
		{"posts", "update"}: {
			{Fields: []string{"title"}}, // policy A: title only
			{Fields: []string{"title", "body"}, Validation: map[string]any{"body": map[string]any{"_ncontains": "spam"}}}, // policy B
		},
	})
	if _, err := s.PrepareWrite("comments", "create", map[string]any{"comment": nil}); err == nil || err.(*WriteError).Status != 400 {
		t.Fatalf("validation failure must be 400, got %v", err)
	}
	if _, err := s.PrepareWrite("comments", "create", map[string]any{"comment": "hi"}); err != nil {
		t.Fatal(err)
	}
	// Body is allowed by policy B only, and only when it passes B's validation.
	if _, err := s.PrepareWrite("posts", "update", map[string]any{"title": "t", "body": "fine"}); err != nil {
		t.Fatalf("policy B should allow body: %v", err)
	}
	if _, err := s.PrepareWrite("posts", "update", map[string]any{"body": "buy spam"}); err == nil {
		t.Fatal("body failing B's validation must be refused even though A exists")
	}
	admin := &Set{Acc: &Accountability{Admin: true}}
	if out, err := admin.PrepareWrite("anything", "create", map[string]any{"x": 1}); err != nil || out["x"] != 1 {
		t.Fatal("admin writes bypass rules")
	}
}

func TestMatches(t *testing.T) {
	item := map[string]any{"status": "pending", "n": 5.0, "slug": "a-b", "tags": []any{}, "empty": ""}
	for _, c := range []struct {
		filter map[string]any
		want   bool
	}{
		{map[string]any{"status": map[string]any{"_eq": "pending"}}, true},
		{map[string]any{"status": map[string]any{"_neq": "pending"}}, false},
		{map[string]any{"status": map[string]any{"_in": []any{"draft", "pending"}}}, true},
		{map[string]any{"status": map[string]any{"_nin": "draft,pending"}}, false},
		{map[string]any{"n": map[string]any{"_gt": 4, "_lte": "5"}}, true},
		{map[string]any{"n": map[string]any{"_between": []any{6, 9}}}, false},
		{map[string]any{"missing": map[string]any{"_null": true}}, true},
		{map[string]any{"missing": map[string]any{"_nnull": true}}, false},
		{map[string]any{"empty": map[string]any{"_empty": true}}, true},
		{map[string]any{"tags": map[string]any{"_nempty": true}}, false},
		{map[string]any{"slug": map[string]any{"_regex": "/^[a-z]+(?:-[a-z]+)*$/"}}, true},
		{map[string]any{"slug": map[string]any{"_istarts_with": "A-"}}, true},
		{map[string]any{"slug": map[string]any{"_nends_with": "b"}}, false},
		{map[string]any{"_or": []any{map[string]any{"n": map[string]any{"_eq": 1}}, map[string]any{"slug": map[string]any{"_contains": "-"}}}}, true},
		{map[string]any{"_and": []any{map[string]any{"n": map[string]any{"_eq": 5}}, map[string]any{"slug": map[string]any{"_contains": "z"}}}}, false},
		{map[string]any{"owner": map[string]any{"name": map[string]any{"_eq": "x"}}}, false}, // relational: fails closed
		{map[string]any{"status": map[string]any{"_bogus": 1}}, false},                       // unknown operator fails closed
	} {
		if _, got := Matches(c.filter, item); got != c.want {
			t.Errorf("%v: got %v, want %v", c.filter, got, c.want)
		}
	}
}
