// Package items writes collection items (PRD API-1, EDT-1): create, update
// and delete with permission rules (allowed fields, presets, validation,
// item rules), field specials (generated keys, user and date stamps, casts,
// hashes), required fields and field validation. Reads go through the query
// engine. Every write runs in the caller's transaction so revisions and
// activity (step 13) commit with it.
package items

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tsuzuri/internal/access"
	"tsuzuri/internal/query"
)

// Error is a refused write. Field names the offending field when known.
type Error struct {
	Status int
	Code   string
	Msg    string
	Field  string
}

func (e *Error) Error() string { return e.Msg }

func bad(field, msg string) error {
	return &Error{400, "validation_failed", msg, field}
}

// Writer is what a caller may write: a permission set, optionally narrowed
// by a token. Admin callers pass nil.
type Writer interface {
	Admin() bool
	PrepareWrite(collection, action string, payload map[string]any) (map[string]any, error)
	Rules(collection, action string) ([]access.Rule, bool)
}

// Service writes items.
type Service struct {
	Engine func() *query.Engine
	Hash   func(ctx context.Context, plain string) (string, error) // for hash fields
	Now    func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Hooks lets step 13 record revisions and activity in the same transaction.
type Hooks interface {
	Written(ctx context.Context, tx pgx.Tx, collection, action, key string, delta map[string]any) error
}

// Create inserts one item and returns its primary key.
func (s *Service) Create(ctx context.Context, tx pgx.Tx, w Writer, user, collection string, payload map[string]any, h Hooks) (string, error) {
	e := s.Engine()
	c, err := s.collection(e, w, collection, "create")
	if err != nil {
		return "", err
	}
	values, err := s.prepare(ctx, w, c, "create", payload)
	if err != nil {
		return "", err
	}
	if err := checkConditions(c, payload, payload, true); err != nil {
		return "", err
	}
	pk := c.Fields[c.PrimaryKey]
	if _, ok := values[pk.Name]; !ok && !pk.AutoKey && !pk.HasDefault {
		if slices.Contains(pk.Special, "uuid") || pk.Type == "uuid" {
			values[pk.Name] = uuid.NewString()
		} else {
			return "", bad(pk.Name, fmt.Sprintf("field %q is required", pk.Name))
		}
	}
	now := s.now()
	for _, name := range sortedKeys(c.Fields) {
		f := c.Fields[name]
		switch {
		case slices.Contains(f.Special, "user-created") || slices.Contains(f.Special, "user-updated"):
			values[name] = nullable(user)
		case slices.Contains(f.Special, "date-created") || slices.Contains(f.Special, "date-updated"):
			values[name] = now
		}
	}
	// Required fields must be present and not null on create.
	for _, name := range sortedKeys(c.Fields) {
		f := c.Fields[name]
		if f.Kind != query.Column && f.Kind != query.ManyToOne {
			continue
		}
		if f.Required && values[name] == nil && !f.AutoKey {
			return "", bad(name, fmt.Sprintf("field %q is required", name))
		}
	}
	cols, args, placeholders := []string{}, []any{}, []string{}
	for _, name := range sortedKeys(values) {
		cols = append(cols, query.Ident(name))
		args = append(args, values[name])
		placeholders = append(placeholders, fmt.Sprintf("$%d::%s", len(args), query.CastFor(c.Fields[name])))
	}
	sql := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING %s::text", query.Table(c.Name),
		strings.Join(cols, ", "), strings.Join(placeholders, ", "), query.Ident(c.PrimaryKey))
	if len(cols) == 0 {
		sql = fmt.Sprintf("INSERT INTO %s DEFAULT VALUES RETURNING %s::text", query.Table(c.Name), query.Ident(c.PrimaryKey))
	}
	var key string
	if err := tx.QueryRow(ctx, sql, args...).Scan(&key); err != nil {
		return "", dbError(err)
	}
	if h != nil {
		if err := h.Written(ctx, tx, collection, "create", key, values); err != nil {
			return "", err
		}
	}
	return key, nil
}

// Update changes one item. Items outside the caller's update rule are 403.
func (s *Service) Update(ctx context.Context, tx pgx.Tx, w Writer, user, collection, key string, payload map[string]any, h Hooks) error {
	e := s.Engine()
	c, err := s.collection(e, w, collection, "update")
	if err != nil {
		return err
	}
	if _, ok := payload[c.PrimaryKey]; ok {
		return bad(c.PrimaryKey, "the primary key can't be changed")
	}
	values, err := s.prepare(ctx, w, c, "update", payload)
	if err != nil {
		return err
	}
	for name, f := range c.Fields {
		switch {
		case slices.Contains(f.Special, "user-updated"):
			values[name] = nullable(user)
		case slices.Contains(f.Special, "date-updated"):
			values[name] = s.now()
		}
	}
	for name, v := range values {
		if c.Fields[name].Required && v == nil {
			return bad(name, fmt.Sprintf("field %q is required", name))
		}
	}
	pk := c.Fields[c.PrimaryKey]
	args := []any{key}
	where := fmt.Sprintf("t.%s = $1::%s", query.Ident(c.PrimaryKey), query.CastFor(pk))
	cond, args, err := s.rowRule(e, w, c, "update", args)
	if err != nil {
		return err
	}
	if cond != "" {
		where += " AND " + cond
	}
	if hasConditions(c) {
		var raw []byte
		err := tx.QueryRow(ctx, fmt.Sprintf("SELECT row_to_json(t) FROM %s t WHERE %s", query.Table(c.Name), where), args...).Scan(&raw)
		if err == nil {
			current := map[string]any{}
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			_ = dec.Decode(&current)
			for k, v := range payload {
				current[k] = v
			}
			if err := checkConditions(c, current, payload, false); err != nil {
				return err
			}
		}
	}
	if len(values) == 0 {
		// Nothing to change, but the caller must still be allowed to.
		return s.exists(ctx, tx, c, where, args)
	}
	var sets []string
	for _, name := range sortedKeys(values) {
		args = append(args, values[name])
		sets = append(sets, fmt.Sprintf("%s = $%d::%s", query.Ident(name), len(args), query.CastFor(c.Fields[name])))
	}
	tag, err := tx.Exec(ctx, fmt.Sprintf("UPDATE %s t SET %s WHERE %s", query.Table(c.Name), strings.Join(sets, ", "), where), args...)
	if err != nil {
		return dbError(err)
	}
	if tag.RowsAffected() == 0 {
		return forbidden()
	}
	if h != nil {
		return h.Written(ctx, tx, collection, "update", key, values)
	}
	return nil
}

// Delete removes one item. Items outside the caller's delete rule are 403.
func (s *Service) Delete(ctx context.Context, tx pgx.Tx, w Writer, collection, key string, h Hooks) error {
	e := s.Engine()
	c, err := s.collection(e, w, collection, "delete")
	if err != nil {
		return err
	}
	args := []any{key}
	where := fmt.Sprintf("t.%s = $1::%s", query.Ident(c.PrimaryKey), query.CastFor(c.Fields[c.PrimaryKey]))
	cond, args, err := s.rowRule(e, w, c, "delete", args)
	if err != nil {
		return err
	}
	if cond != "" {
		where += " AND " + cond
	}
	tag, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s t WHERE %s", query.Table(c.Name), where), args...)
	if err != nil {
		return dbError(err)
	}
	if tag.RowsAffected() == 0 {
		return forbidden()
	}
	if h != nil {
		return h.Written(ctx, tx, collection, "delete", key, nil)
	}
	return nil
}

func forbidden() error {
	return &Error{403, "forbidden", "you don't have permission to access this item", ""}
}

func (s *Service) collection(e *query.Engine, w Writer, name, action string) (*query.Collection, error) {
	c := e.Model.Collections[name]
	if c == nil {
		return nil, forbidden()
	}
	if w != nil && !w.Admin() {
		if _, ok := w.Rules(name, action); !ok {
			return nil, forbidden()
		}
	}
	return c, nil
}

func (s *Service) rowRule(e *query.Engine, w Writer, c *query.Collection, action string, args []any) (string, []any, error) {
	if w == nil || w.Admin() {
		return "", args, nil
	}
	rules, _ := w.Rules(c.Name, action)
	read := make([]query.ReadRule, len(rules))
	for i, r := range rules {
		read[i] = query.ReadRule{Filter: r.Filter, Fields: r.Fields}
	}
	return e.Condition(c.Name, "t", read, args)
}

func (s *Service) exists(ctx context.Context, tx pgx.Tx, c *query.Collection, where string, args []any) error {
	var ok bool
	if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s t WHERE %s)", query.Table(c.Name), where), args...).Scan(&ok); err != nil {
		return dbError(err)
	}
	if !ok {
		return forbidden()
	}
	return nil
}

// prepare checks permissions, rejects unknown, read-only and relational
// alias fields, runs field validation and converts values for binding.
func hasConditions(c *query.Collection) bool {
	for _, f := range c.Fields {
		if len(f.Conditions) > 0 {
			return true
		}
	}
	return false
}

// checkConditions enforces field conditions (MOD-10) on the item's values
// after the write: on update, a field made read-only can't be in the payload; a
// field made required must have a value (on create, or when the payload
// sets it to null on update).
func checkConditions(c *query.Collection, item, payload map[string]any, create bool) error {
	for _, name := range sortedKeys(c.Fields) {
		f := c.Fields[name]
		if len(f.Conditions) == 0 {
			continue
		}
		readonly, required := false, f.Required
		for _, cond := range f.Conditions {
			if _, ok := access.Matches(cond.Rule, item); !ok {
				continue
			}
			if cond.Readonly != nil {
				readonly = *cond.Readonly
			}
			if cond.Required != nil {
				required = *cond.Required
			}
		}
		v, inPayload := payload[name]
		if readonly && inPayload && !create { // read-only freezes existing items
			return bad(name, fmt.Sprintf("field %q is read-only for this item", name))
		}
		if required && ((create && item[name] == nil) || (!create && inPayload && v == nil)) {
			return bad(name, fmt.Sprintf("field %q is required for this item", name))
		}
	}
	return nil
}

func (s *Service) prepare(ctx context.Context, w Writer, c *query.Collection, action string, payload map[string]any) (map[string]any, error) {
	if w != nil && !w.Admin() {
		var err error
		if payload, err = w.PrepareWrite(c.Name, action, payload); err != nil {
			var we *access.WriteError
			if errors.As(err, &we) {
				return nil, &Error{we.Status, we.Code, we.Msg, we.Field}
			}
			return nil, err
		}
	}
	out := map[string]any{}
	for _, name := range sortedKeys(payload) {
		v := payload[name]
		f := c.Fields[name]
		switch {
		case f == nil:
			return nil, &Error{403, "forbidden", fmt.Sprintf("field %q doesn't exist or isn't permitted", name), name}
		case f.Kind == query.Presentation:
			continue // dividers and groups carry no data
		case f.Kind == query.OneToMany:
			return nil, bad(name, fmt.Sprintf("writing related items through %q isn't supported yet; write them in their own collection", name))
		case f.Unknown:
			return nil, bad(name, fmt.Sprintf("field %q has an unsupported type and is read-only", name))
		case slices.Contains(f.Special, "uuid") && action == "update",
			slices.ContainsFunc(f.Special, func(sp string) bool { return strings.HasPrefix(sp, "date-") || strings.HasPrefix(sp, "user-") }):
			continue // generated; client values are ignored, as in Directus
		}
		if f.Validation != nil && v != nil {
			if _, ok := access.Matches(f.Validation, map[string]any{name: v}); !ok {
				msg := f.ValidMessage
				if msg == "" {
					msg = fmt.Sprintf("field %q failed validation", name)
				}
				return nil, bad(name, msg)
			}
		}
		conv, err := s.convert(ctx, f, v)
		if err != nil {
			return nil, err
		}
		out[name] = conv
	}
	return out, nil
}

// convert turns JSON values into bind values: strings for scalars (cast in
// SQL), JSON text for json columns, joined lists for csv, hashes for hash.
func (s *Service) convert(ctx context.Context, f *query.Field, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch {
	case f.Type == "json" || slices.Contains(f.Special, "cast-json"):
		b, err := json.Marshal(v)
		return string(b), err
	case f.Type == "csv" || slices.Contains(f.Special, "cast-csv"):
		var parts []string
		switch t := v.(type) {
		case []any:
			parts = make([]string, len(t))
			for i, x := range t {
				parts[i] = fmt.Sprint(x)
			}
		case string:
			parts = strings.Split(t, ",")
		default:
			return nil, bad(f.Name, "csv fields take an array or a comma-separated string")
		}
		if strings.HasSuffix(f.DataType, "[]") { // native arrays (system collections)
			return parts, nil
		}
		return strings.Join(parts, ","), nil
	case f.Type == "hash":
		plain, ok := v.(string)
		if !ok || s.Hash == nil {
			return nil, bad(f.Name, "hash fields take a string")
		}
		return s.Hash(ctx, plain)
	}
	switch t := v.(type) {
	case string:
		return t, nil
	case bool:
		if f.Type != "boolean" {
			return nil, bad(f.Name, fmt.Sprintf("field %q doesn't take a boolean", f.Name))
		}
		return t, nil
	case float64:
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%f", t), "0"), "."), nil
	case json.Number:
		return t.String(), nil
	case map[string]any, []any:
		return nil, bad(f.Name, fmt.Sprintf("field %q doesn't take an object or list", f.Name))
	}
	return fmt.Sprint(v), nil
}

// dbError maps constraint and input errors to 400s.
func dbError(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch {
	case pg.Code == "23505":
		return &Error{400, "record_not_unique", "a value must be unique: " + pg.ConstraintName, pg.ColumnName}
	case pg.Code == "23503":
		return &Error{400, "invalid_foreign_key", "a related item doesn't exist", pg.ColumnName}
	case pg.Code == "23502":
		return bad(pg.ColumnName, fmt.Sprintf("field %q is required", pg.ColumnName))
	case strings.HasPrefix(pg.Code, "22"):
		return bad(pg.ColumnName, "invalid value: "+pg.Message)
	case pg.Code == "23514":
		return bad(pg.ColumnName, "a value fails a check constraint: "+pg.ConstraintName)
	}
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
