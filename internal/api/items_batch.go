package api

import (
	"encoding/json"
	"net/http"
	"sort"

	"github.com/jackc/pgx/v5"
)

const batchLimit = 1000

type batchEdit struct {
	key  string
	data map[string]any
}

func batchKey(value any) string {
	switch id := value.(type) {
	case string:
		return id
	case json.Number:
		return string(id)
	default:
		return ""
	}
}

// A consistent lock order also makes duplicate IDs a payload error.
func validateBatch(edits []batchEdit) error {
	if len(edits) < 1 || len(edits) > batchLimit {
		return BadRequest("invalid_payload", "A batch must contain between 1 and 1000 items.", nil)
	}
	seen := make(map[string]bool, len(edits))
	for _, edit := range edits {
		if edit.key == "" || seen[edit.key] {
			return BadRequest("invalid_payload", "Every item must have a distinct primary key.", nil)
		}
		seen[edit.key] = true
	}
	return nil
}

func (h itemsHandler) updateBatch(w http.ResponseWriter, r *http.Request) {
	e, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	col := e.Model.Collections[collection]
	if col == nil {
		fail(w, r, Forbidden("The collection is unavailable."))
		return
	}
	var body any
	if err := readJSON(r, &body); err != nil {
		fail(w, r, err)
		return
	}
	var edits []batchEdit
	switch input := body.(type) {
	case map[string]any:
		keys, hasKeys := input["keys"].([]any)
		data, hasData := input["data"].(map[string]any)
		if !hasKeys || !hasData {
			fail(w, r, BadRequest("invalid_payload", "Provide keys and a data object.", nil))
			return
		}
		for _, key := range keys {
			edits = append(edits, batchEdit{key: batchKey(key), data: data})
		}
	case []any:
		for _, value := range input {
			data, ok := value.(map[string]any)
			if !ok {
				fail(w, r, BadRequest("invalid_payload", "Each batch entry must be an item object.", nil))
				return
			}
			key := batchKey(data[col.PrimaryKey])
			delete(data, col.PrimaryKey)
			edits = append(edits, batchEdit{key: key, data: data})
		}
	default:
		fail(w, r, BadRequest("invalid_payload", "Provide an array of items or an object with keys and data.", nil))
		return
	}
	if err := validateBatch(edits); err != nil {
		fail(w, r, err)
		return
	}
	keys := make([]string, len(edits))
	for i, edit := range edits {
		keys[i] = edit.key
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].key < edits[j].key })
	ctx := r.Context()
	for i := range edits {
		var err error
		if edits[i].data, err = h.a.runFilters(ctx, c, collection, "update", []string{edits[i].key}, edits[i].data); err != nil {
			fail(w, r, err)
			return
		}
	}
	if err := pgx.BeginFunc(ctx, h.a.DB, func(tx pgx.Tx) error {
		for _, edit := range edits {
			if err := h.a.Items.Update(ctx, tx, c.Writer, c.User(), collection, edit.key, edit.data, "", nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		fail(w, r, err)
		return
	}
	h.respondKeys(w, r, e, c, collection, keys, true)
}

func (h itemsHandler) deleteBatch(w http.ResponseWriter, r *http.Request) {
	_, c, ok := h.engine(w, r)
	if !ok {
		return
	}
	collection, ok := h.coll(w, r)
	if !ok {
		return
	}
	var body []any
	if err := readJSON(r, &body); err != nil {
		fail(w, r, err)
		return
	}
	edits := make([]batchEdit, len(body))
	for i, key := range body {
		edits[i].key = batchKey(key)
	}
	if err := validateBatch(edits); err != nil {
		fail(w, r, err)
		return
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].key < edits[j].key })
	ctx := r.Context()
	batchKeys := make([]string, len(edits))
	for i := range edits {
		batchKeys[i] = edits[i].key
	}
	if _, err := h.a.runFilters(ctx, c, collection, "delete", batchKeys, nil); err != nil {
		fail(w, r, err)
		return
	}
	if err := pgx.BeginFunc(ctx, h.a.DB, func(tx pgx.Tx) error {
		for _, edit := range edits {
			if err := h.a.Items.Delete(ctx, tx, c.Writer, collection, edit.key, nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		fail(w, r, err)
		return
	}
	WriteOK(w, r, http.StatusOK, nil)
}
