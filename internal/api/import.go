package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/items"
)

// Import (PRD CNT-8): POST /utils/import/{collection} with
//
//	{"format": "csv" | "json", "data": "<file text>", "mapping": {"Source column": "field"}, "dry_run": true}
//
// creates every row in one transaction through the item service (so
// permissions, validation and conditions apply); any failing row rolls the
// whole import back and is reported with its row number. A dry run
// validates and rolls back. Columns mapped to "" are skipped; without a
// mapping, columns map to fields of the same name. Empty CSV cells are null.

const importLimit = 20 << 20

type importRequest struct {
	Format  string            `json:"format"`
	Data    string            `json:"data"`
	Mapping map[string]string `json:"mapping"`
	DryRun  bool              `json:"dry_run"`
}

var errDryImport = errors.New("dry run")

func parseImport(in importRequest) ([]map[string]any, error) {
	switch in.Format {
	case "json":
		dec := json.NewDecoder(strings.NewReader(in.Data))
		dec.UseNumber()
		var rows []map[string]any
		if err := dec.Decode(&rows); err != nil {
			return nil, BadRequest("invalid_payload", "The JSON file must be an array of objects.", nil)
		}
		return rows, nil
	case "csv":
		r := csv.NewReader(strings.NewReader(strings.TrimPrefix(in.Data, "\xef\xbb\xbf")))
		records, err := r.ReadAll()
		if err != nil {
			return nil, BadRequest("invalid_payload", "The CSV file couldn't be read: "+err.Error(), nil)
		}
		if len(records) == 0 {
			return nil, nil
		}
		header := records[0]
		rows := make([]map[string]any, 0, len(records)-1)
		for _, rec := range records[1:] {
			row := map[string]any{}
			for i, col := range header {
				if i >= len(rec) || rec[i] == "" {
					row[col] = nil
					continue
				}
				v := rec[i]
				// JSON values (objects, arrays) round-trip from exports.
				if strings.HasPrefix(v, "{") || strings.HasPrefix(v, "[") {
					var parsed any
					dec := json.NewDecoder(strings.NewReader(v))
					dec.UseNumber()
					if dec.Decode(&parsed) == nil {
						row[col] = parsed
						continue
					}
				}
				row[col] = v
			}
			rows = append(rows, row)
		}
		return rows, nil
	}
	return nil, BadRequest("invalid_payload", "format must be csv or json", nil)
}

func (a *App) importRoutes() {
	a.std("POST", "/utils/import/{collection}", func(w http.ResponseWriter, r *http.Request) {
		h := itemsHandler{a}
		_, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		collection, ok := h.coll(w, r)
		if !ok {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, importLimit+1))
		if err != nil || len(raw) > importLimit {
			fail(w, r, BadRequest("invalid_payload", "Imports are limited to 20 MB.", nil))
			return
		}
		var in importRequest
		dec := json.NewDecoder(bytes.NewReader(raw))
		if err := dec.Decode(&in); err != nil {
			fail(w, r, BadRequest("invalid_payload", "The request body must be a JSON object.", nil))
			return
		}
		rows, err := parseImport(in)
		if err != nil {
			fail(w, r, err)
			return
		}
		if len(rows) == 0 {
			fail(w, r, BadRequest("invalid_payload", "The file has no rows.", nil))
			return
		}
		failedRow := 0
		err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			for i, src := range rows {
				payload := map[string]any{}
				for k, v := range src {
					field := k
					if in.Mapping != nil {
						mapped, listed := in.Mapping[k]
						if !listed || mapped == "" {
							continue
						}
						field = mapped
					}
					payload[field] = v
				}
				if _, err := a.Items.Create(r.Context(), tx, c.Writer, c.User(), collection, payload, nil); err != nil {
					failedRow = i + 1
					return err
				}
			}
			if in.DryRun {
				return errDryImport
			}
			return nil
		})
		if err != nil && !errors.Is(err, errDryImport) {
			e := toError(err)
			details := map[string]any{"row": failedRow}
			var ie *items.Error
			if errors.As(err, &ie) && ie.Field != "" {
				details["field"] = ie.Field
			}
			fail(w, r, &Error{Status: e.Status, Code: e.Code, Message: e.Message, Details: details})
			return
		}
		WriteOK(w, r, 200, map[string]any{"rows": len(rows), "imported": !in.DryRun})
	}, fuego.OptionSummary("Import a CSV or JSON file into a collection, all or nothing"), fuego.OptionTags("Utilities"))
}
