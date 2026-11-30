package access

import (
	"slices"

	"tsuzuri/internal/query"
)

// Restricted narrows a permission set by personal access token scopes
// (TOK-3): read-only tokens can't write, and collection-limited tokens see
// only those collections. It never widens access, including for admins.
type Restricted struct {
	*Set
	ReadOnly    bool
	Collections []string // nil: no limit
}

func (r *Restricted) inScope(collection string) bool {
	return r.Collections == nil || slices.Contains(r.Collections, collection)
}

// Admin is false when the token limits collections, so every read goes
// through ReadRules and the limit applies.
func (r *Restricted) Admin() bool { return r.Set.Admin() && r.Collections == nil }

// ReadRules implements query.Permissions.
func (r *Restricted) ReadRules(collection string) ([]query.ReadRule, bool) {
	if !r.inScope(collection) {
		return nil, false
	}
	if r.Set.Admin() {
		return []query.ReadRule{{Fields: []string{"*"}}}, true
	}
	return r.Set.ReadRules(collection)
}

// PrepareWrite refuses writes for read-only tokens and out-of-scope
// collections, then applies the owner's rules.
func (r *Restricted) PrepareWrite(collection, action string, payload map[string]any) (map[string]any, error) {
	if r.ReadOnly {
		return nil, &WriteError{Status: 403, Code: "forbidden", Msg: "this token is read-only"}
	}
	if !r.inScope(collection) {
		return nil, &WriteError{Status: 403, Code: "forbidden", Msg: "this token can't access " + collection}
	}
	return r.Set.PrepareWrite(collection, action, payload)
}

var _ query.Permissions = (*Restricted)(nil)

// Rules applies the token scope to every action: read-only tokens have no
// create, update, delete or share rules, and out-of-scope collections have
// none at all. Admin owners get an unconditional rule in scope.
func (r *Restricted) Rules(collection, action string) ([]Rule, bool) {
	if !r.inScope(collection) || (r.ReadOnly && action != "read") {
		return nil, false
	}
	if r.Set.Admin() {
		return []Rule{{Fields: []string{"*"}}}, true
	}
	return r.Set.Rules(collection, action)
}
