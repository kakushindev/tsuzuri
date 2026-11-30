package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.uber.org/zap"
	"tsuzuri/internal/content"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/views"
)

// contentService is the part of *content.Service the HTTP layer uses.
type contentService interface {
	List(ctx context.Context, p identity.Principal, r content.ListRequest) (content.Page, error)
	Get(ctx context.Context, p identity.Principal, collection, id string, fields, expand []string) (json.RawMessage, error)
}

// viewService is the part of *views.Service the HTTP layer uses.
type viewService interface {
	List(ctx context.Context, p identity.Principal, collection string, limit int, cursor string) ([]views.View, string, error)
	Create(ctx context.Context, p identity.Principal, collection, name string, q views.Query) (views.View, error)
	Update(ctx context.Context, p identity.Principal, id, name string, q views.Query) (views.View, error)
	Delete(ctx context.Context, p identity.Principal, id string) error
}

const maxCursor = 4096

var filterOps = map[string]bool{"eq": true, "ne": true, "lt": true, "lte": true, "gt": true, "gte": true, "in": true, "contains": true, "is_null": true, "not_null": true}

// filterKey splits filter[<field>][<op>].
func filterKey(key string) (field, op string, ok bool) {
	rest, ok := strings.CutPrefix(key, "filter[")
	if !ok {
		return "", "", false
	}
	field, rest, ok = strings.Cut(rest, "][")
	if !ok || field == "" || strings.ContainsAny(field, "[]") {
		return "", "", false
	}
	op, ok = strings.CutSuffix(rest, "]")
	if !ok || op == "" || strings.ContainsAny(op, "[]") {
		return "", "", false
	}
	return field, op, true
}

// nameList parses a comma-separated list of distinct field names; sort
// entries may carry a leading "-".
func nameList(v string, signed bool) ([]string, string) {
	if v == "" {
		return nil, "List at least one field."
	}
	out := strings.Split(v, ",")
	seen := make(map[string]bool, len(out))
	for _, item := range out {
		name := item
		if signed {
			name = strings.TrimPrefix(item, "-")
		}
		if name == "" || len(name) > 128 {
			return nil, "Use comma-separated field names."
		}
		if seen[name] {
			return nil, "Name each field once."
		}
		seen[name] = true
	}
	return out, ""
}

// itemQuery strictly parses item query parameters. Lists accept every list
// option; detail reads only fields and expand. Unknown, malformed or repeated
// parameters are rejected (only filter[...][in] repeats).
func itemQuery(x *exchange, list bool) (content.ListRequest, bool) {
	r := content.ListRequest{Collection: x.collection, Limit: 50}
	q, err := url.ParseQuery(x.r.URL.RawQuery)
	if err != nil {
		x.invalid(map[string]string{"query": "Malformed query string."})
		return r, false
	}
	fields := map[string]string{}
	for key, values := range q {
		if field, op, ok := filterKey(key); ok && list {
			f := content.Filter{Field: field, Op: op}
			switch {
			case !filterOps[op]:
				fields[key] = "Unknown filter operator."
			case op == "in":
				if len(values) > 100 {
					fields[key] = "Give 1 to 100 values."
				}
				f.Values = values
			case len(values) != 1:
				fields[key] = "Give this parameter once."
			case op == "is_null" || op == "not_null":
				if values[0] != "" && values[0] != "true" {
					fields[key] = "Leave empty or use true."
				}
			default:
				f.Values = values
			}
			r.Filters = append(r.Filters, f)
			continue
		}
		switch key {
		case "fields", "expand":
		case "sort", "search", "limit", "cursor", "count":
			if list {
				break
			}
			fallthrough
		default:
			fields[key] = "Unknown query parameter."
			continue
		}
		if len(values) != 1 {
			fields[key] = "Give this parameter once."
			continue
		}
		v, problem := values[0], ""
		switch key {
		case "fields":
			r.Fields, problem = nameList(v, false)
		case "expand":
			r.Expand, problem = nameList(v, false)
		case "sort":
			r.Sort, problem = nameList(v, true)
		case "search":
			if utf8.RuneCountInString(v) > 200 {
				problem = "Use at most 200 characters."
			}
			r.Search = v
		case "limit":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 100 || strconv.Itoa(n) != v {
				problem = "Use an integer from 1 to 100."
			}
			r.Limit = n
		case "cursor":
			if v == "" || len(v) > maxCursor {
				problem = "Invalid cursor."
			}
			r.Cursor = v
		case "count":
			if v != "true" && v != "false" {
				problem = "Use true or false."
			}
			r.Count = v == "true"
		}
		if problem != "" {
			fields[key] = problem
		}
	}
	if len(fields) != 0 {
		x.invalid(fields)
		return r, false
	}
	// Map order is random; the cursor binding covers filters.
	slices.SortFunc(r.Filters, func(a, b content.Filter) int {
		return cmp.Or(strings.Compare(a.Field, b.Field), strings.Compare(a.Op, b.Op))
	})
	return r, true
}

func (a *api) listItems(x *exchange) {
	r, ok := itemQuery(x, true)
	if !ok {
		return
	}
	page, err := a.content.List(x.r.Context(), x.p, r)
	if err != nil {
		a.failContent(x, err)
		return
	}
	items := page.Items
	if items == nil {
		items = []json.RawMessage{}
	}
	x.meta.Pagination = &pagination{Limit: r.Limit, NextCursor: page.NextCursor, HasMore: page.HasMore, Total: page.Total}
	x.reply(http.StatusOK, items)
}

func (a *api) getItem(x *exchange) {
	r, ok := itemQuery(x, false)
	if !ok {
		return
	}
	item, err := a.content.Get(x.r.Context(), x.p, x.collection, x.id, r.Fields, r.Expand)
	if err != nil {
		a.failContent(x, err)
		return
	}
	x.reply(http.StatusOK, item)
}

// failContent maps content errors without disclosing their text.
func (a *api) failContent(x *exchange, err error) {
	var invalid content.ValidationError
	switch {
	case errors.Is(err, content.ErrNotFound):
		x.fail(http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, content.ErrForbidden):
		x.fail(http.StatusForbidden, "forbidden", "Action not permitted.")
	case errors.As(err, &invalid):
		x.invalid(invalid.Fields)
	case errors.Is(err, content.ErrSchemaUnavailable):
		a.unavailable(x, "content", err, "schema_unavailable", "Schema unavailable.")
	default:
		a.unavailable(x, "content", err, "service_unavailable", "Service unavailable.")
	}
}

// unavailable logs only the error type: driver errors can quote values.
func (a *api) unavailable(x *exchange, area string, err error, code, message string) {
	a.log.Error(area+" operation failed", zap.String("request_id", x.meta.RequestID), zap.String("error_type", fmt.Sprintf("%T", err)))
	x.fail(http.StatusServiceUnavailable, code, message)
}

func (a *api) failView(x *exchange, err error) {
	var invalid views.ValidationError
	switch {
	case errors.Is(err, views.ErrNotFound):
		x.fail(http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, views.ErrForbidden):
		x.fail(http.StatusForbidden, "forbidden", "Action not permitted.")
	case errors.Is(err, views.ErrConflict):
		x.fail(http.StatusConflict, "conflict", "The request conflicts with the current state.")
	case errors.As(err, &invalid):
		x.invalid(invalid.Fields)
	case errors.Is(err, content.ErrSchemaUnavailable):
		a.unavailable(x, "view", err, "schema_unavailable", "Schema unavailable.")
	default:
		a.unavailable(x, "view", err, "service_unavailable", "Service unavailable.")
	}
}

func (a *api) listViews(x *exchange) {
	limit, cursor, extra, ok := pageQuery(x, "collection")
	if !ok {
		return
	}
	collection, given := extra["collection"]
	if !given {
		x.invalid(map[string]string{"collection": "Required."})
		return
	}
	list, next, err := a.views.List(x.r.Context(), x.p, collection, limit, cursor)
	if err != nil {
		a.failView(x, err)
		return
	}
	if list == nil {
		list = []views.View{}
	}
	x.page(limit, next, list)
}

func (a *api) createView(x *exchange) {
	var body struct {
		Collection string      `json:"collection"`
		Name       string      `json:"name"`
		Query      views.Query `json:"query"`
	}
	if !decodeBody(x, &body, []string{"collection", "name", "query"}) {
		return
	}
	v, err := a.views.Create(x.r.Context(), x.p, body.Collection, body.Name, body.Query)
	if err != nil {
		a.failView(x, err)
		return
	}
	x.reply(http.StatusOK, v)
}

func (a *api) updateView(x *exchange) {
	var body struct {
		Name  string      `json:"name"`
		Query views.Query `json:"query"`
	}
	if !decodeBody(x, &body, []string{"name", "query"}) {
		return
	}
	v, err := a.views.Update(x.r.Context(), x.p, x.id, body.Name, body.Query)
	if err != nil {
		a.failView(x, err)
		return
	}
	x.reply(http.StatusOK, v)
}

func (a *api) deleteView(x *exchange) {
	if err := a.views.Delete(x.r.Context(), x.p, x.id); err != nil {
		a.failView(x, err)
		return
	}
	x.reply(http.StatusOK, nil)
}
