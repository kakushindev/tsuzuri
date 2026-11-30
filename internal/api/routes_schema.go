package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/schema"
)

// Reference-style schema editing (PRD MOD-1..3): /collections, /fields and
// /relations writes. Each request edits the current snapshot and applies it
// in one transaction (DDL plus metadata), admin-only and in managed mode.

func (a *App) editSchema(w http.ResponseWriter, r *http.Request, edit func(*schema.Snapshot) error) bool {
	if !a.requireAdmin(w, r) {
		return false
	}
	if managed, err := schema.Managed(r.Context(), a.DB); err != nil || !managed {
		fail(w, r, &Error{Status: 403, Code: "schema_locked", Message: "Schema changes are locked on this instance; use `tsuzuri schema apply` with the owner credential."})
		return false
	}
	err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), "LOCK TABLE public.tsuzuri_collections IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		cur, _, err := schema.Read(r.Context(), tx)
		if err != nil {
			return err
		}
		if err := edit(cur); err != nil {
			return err
		}
		_, err = schema.Apply(r.Context(), tx, cur, schema.Options{Force: true, Origin: "api", Lenient: true})
		return err
	})
	if err != nil {
		var ee *schema.EditError
		if errors.As(err, &ee) {
			code := map[int]string{400: "invalid_payload", 404: "not_found", 409: "conflict"}[ee.Status]
			fail(w, r, &Error{Status: ee.Status, Code: code, Message: ee.Msg})
		} else {
			// Validation and DDL errors (bad names, incompatible types, data
			// that violates a new constraint) are the request's problem.
			fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: err.Error()})
		}
		return false
	}
	return true
}

func decodeBody[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	raw, err := readAll(r)
	if err == nil {
		err = json.Unmarshal(raw, &v)
	}
	if err != nil {
		fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "The request body must be a JSON object."})
		return v, false
	}
	return v, true
}

func (a *App) readSchemaPart(w http.ResponseWriter, r *http.Request, pick func(*schema.Snapshot) any) {
	s, ok := a.visibleSchema(w, r)
	if !ok {
		return
	}
	v := pick(s)
	if v == nil {
		fail(w, r, &Error{Status: 404, Code: "not_found", Message: "doesn't exist or isn't permitted"})
		return
	}
	WriteOK(w, r, 200, v)
}

func findCollection(s *schema.Snapshot, name string) any {
	for _, c := range s.Collections {
		if c.Collection == name {
			return c
		}
	}
	return nil
}

func findField(s *schema.Snapshot, collection, name string) any {
	for _, f := range s.Fields {
		if f.Collection == collection && f.Field == name {
			return f
		}
	}
	return nil
}

func findRelation(s *schema.Snapshot, collection, field string) any {
	for _, rel := range s.Relations {
		if rel.Collection == collection && rel.Field == field {
			return rel
		}
	}
	return nil
}

func (a *App) schemaEditRoutes() {
	tag := fuego.OptionTags("Schema")
	sum := fuego.OptionSummary

	a.std("GET", "/collections/{collection}", func(w http.ResponseWriter, r *http.Request) {
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findCollection(s, r.PathValue("collection")) })
	}, sum("Read a collection"), tag)
	a.std("POST", "/collections", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[schema.NewCollection](w, r)
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.AddCollection(in) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findCollection(s, in.Collection) })
	}, sum("Create a collection (admin): a table, or a folder when schema is null"), tag)
	a.std("PATCH", "/collections/{collection}", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[struct {
			Meta json.RawMessage `json:"meta"`
		}](w, r)
		name := r.PathValue("collection")
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.UpdateCollection(name, in.Meta) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findCollection(s, name) })
	}, sum("Update a collection's settings (admin)"), tag)
	a.std("DELETE", "/collections/{collection}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("collection")
		if a.editSchema(w, r, func(s *schema.Snapshot) error { return s.DeleteCollection(name) }) {
			WriteOK(w, r, 200, nil)
		}
	}, sum("Delete a collection and its table (admin)"), tag)

	a.std("GET", "/fields/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findField(s, r.PathValue("collection"), r.PathValue("field")) })
	}, sum("Read a field"), tag)
	a.std("POST", "/fields/{collection}", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[schema.FieldInput](w, r)
		c := r.PathValue("collection")
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.AddField(c, in) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findField(s, c, in.Field) })
	}, sum("Create a field (admin)"), tag)
	a.std("PATCH", "/fields/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[schema.FieldInput](w, r)
		c, f := r.PathValue("collection"), r.PathValue("field")
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.UpdateField(c, f, in) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findField(s, c, f) })
	}, sum("Update a field (admin)"), tag)
	a.std("DELETE", "/fields/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		c, f := r.PathValue("collection"), r.PathValue("field")
		if a.editSchema(w, r, func(s *schema.Snapshot) error { return s.DeleteField(c, f) }) {
			WriteOK(w, r, 200, nil)
		}
	}, sum("Delete a field and its column (admin)"), tag)

	a.std("GET", "/relations/{collection}", func(w http.ResponseWriter, r *http.Request) {
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any {
			out := []schema.Relation{}
			for _, rel := range s.Relations {
				if rel.Collection == r.PathValue("collection") || (rel.RelatedCollection != nil && *rel.RelatedCollection == r.PathValue("collection")) {
					out = append(out, rel)
				}
			}
			return out
		})
	}, sum("List a collection's relations"), tag)
	a.std("GET", "/relations/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findRelation(s, r.PathValue("collection"), r.PathValue("field")) })
	}, sum("Read a relation"), tag)
	a.std("POST", "/relations", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[schema.RelationInput](w, r)
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.AddRelation(in) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findRelation(s, in.Collection, in.Field) })
	}, sum("Create a relation (admin)"), tag)
	a.std("PATCH", "/relations/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decodeBody[schema.RelationInput](w, r)
		c, f := r.PathValue("collection"), r.PathValue("field")
		if !ok || !a.editSchema(w, r, func(s *schema.Snapshot) error { return s.UpdateRelation(c, f, in) }) {
			return
		}
		a.readSchemaPart(w, r, func(s *schema.Snapshot) any { return findRelation(s, c, f) })
	}, sum("Update a relation (admin)"), tag)
	a.std("DELETE", "/relations/{collection}/{field}", func(w http.ResponseWriter, r *http.Request) {
		c, f := r.PathValue("collection"), r.PathValue("field")
		if a.editSchema(w, r, func(s *schema.Snapshot) error { return s.DeleteRelation(c, f) }) {
			WriteOK(w, r, 200, nil)
		}
	}, sum("Delete a relation, keeping the column (admin)"), tag)
}
