package access

import "testing"

func TestRestrictedNeverWidens(t *testing.T) {
	admin := &Set{Acc: &Accountability{Admin: true}}
	r := &Restricted{Set: admin, ReadOnly: true, Collections: []string{"organizations"}}
	if r.Admin() {
		t.Fatal("a collection-limited token must not act as admin")
	}
	if _, ok := r.Rules("organizations", "read"); !ok {
		t.Fatal("in-scope read refused")
	}
	for _, c := range []struct{ coll, action string }{{"organizations", "delete"}, {"organizations", "update"}, {"vouchers", "read"}} {
		if _, ok := r.Rules(c.coll, c.action); ok {
			t.Errorf("%s %s allowed", c.action, c.coll)
		}
	}
	if _, err := r.PrepareWrite("organizations", "create", map[string]any{}); err == nil {
		t.Error("read-only token wrote")
	}
	user := &Set{Acc: &Accountability{User: "u"}, rules: map[[2]string][]Rule{{"notes", "read"}: {{Fields: []string{"title"}}}}}
	ru := &Restricted{Set: user, Collections: []string{"notes", "other"}}
	if _, ok := ru.Rules("other", "read"); ok {
		t.Error("token scope granted a collection the owner can't read")
	}
	if rules, ok := ru.ReadRules("notes"); !ok || len(rules) != 1 || rules[0].Fields[0] != "title" {
		t.Errorf("owner rules not preserved: %v", rules)
	}
}
