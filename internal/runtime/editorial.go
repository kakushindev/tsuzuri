package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"tsuzuri/internal/editorial"
	"tsuzuri/internal/identity"
)

type editorialService interface {
	Create(ctx context.Context, p identity.Principal, collection string, sourceID *string) (editorial.Draft, error)
	Get(ctx context.Context, p identity.Principal, collection, id string) (editorial.Draft, error)
	Save(ctx context.Context, p identity.Principal, collection, id string, expected int64, patch map[string]json.RawMessage) (editorial.Draft, error)
	Publish(ctx context.Context, p identity.Principal, collection, id string, expected int64, traceparent string) (editorial.Draft, error)
	Unpublish(ctx context.Context, p identity.Principal, collection, id string, expected int64, traceparent string) (editorial.Draft, error)
}

type createDraftBody struct {
	SourceID *string `json:"sourceId"`
}
type saveDraftBody struct {
	ExpectedRevision int64                      `json:"expectedRevision"`
	Values           map[string]json.RawMessage `json:"values"`
}
type actionDraftBody struct {
	ExpectedRevision int64 `json:"expectedRevision"`
}

func (a *api) createDraft(x *exchange) {
	var body createDraftBody
	if !decodeBody(x, &body, nil, "sourceId") {
		return
	}
	draft, err := a.editorial.Create(x.r.Context(), x.p, x.collection, body.SourceID)
	if err != nil {
		a.failEditorial(x, draft, err)
		return
	}
	x.reply(http.StatusOK, draft)
}

func (a *api) getDraft(x *exchange) {
	draft, err := a.editorial.Get(x.r.Context(), x.p, x.collection, x.id)
	if err != nil {
		a.failEditorial(x, draft, err)
		return
	}
	x.reply(http.StatusOK, draft)
}

func (a *api) saveDraft(x *exchange) {
	var body saveDraftBody
	if !decodeBody(x, &body, []string{"expectedRevision", "values"}) {
		return
	}
	if body.ExpectedRevision < 1 {
		x.invalid(map[string]string{"expectedRevision": "must be a positive revision"})
		return
	}
	draft, err := a.editorial.Save(x.r.Context(), x.p, x.collection, x.id, body.ExpectedRevision, body.Values)
	if err != nil {
		a.failEditorial(x, draft, err)
		return
	}
	x.reply(http.StatusOK, draft)
}

func (a *api) publishDraft(x *exchange)   { a.actDraft(x, true) }
func (a *api) unpublishDraft(x *exchange) { a.actDraft(x, false) }

func (a *api) actDraft(x *exchange, publish bool) {
	var body actionDraftBody
	if !decodeBody(x, &body, []string{"expectedRevision"}) {
		return
	}
	if body.ExpectedRevision < 1 {
		x.invalid(map[string]string{"expectedRevision": "must be a positive revision"})
		return
	}
	traceparent := x.r.Header.Get("traceparent")
	if len(traceparent) > 512 {
		traceparent = ""
	}
	var draft editorial.Draft
	var err error
	if publish {
		draft, err = a.editorial.Publish(x.r.Context(), x.p, x.collection, x.id, body.ExpectedRevision, traceparent)
	} else {
		draft, err = a.editorial.Unpublish(x.r.Context(), x.p, x.collection, x.id, body.ExpectedRevision, traceparent)
	}
	if err != nil {
		a.failEditorial(x, draft, err)
		return
	}
	x.reply(http.StatusOK, draft)
}

func (a *api) failEditorial(x *exchange, current editorial.Draft, err error) {
	var invalid editorial.ValidationError
	switch {
	case errors.As(err, &invalid):
		x.invalid(invalid.Fields)
	case errors.Is(err, editorial.ErrForbidden):
		x.fail(http.StatusForbidden, "forbidden", "Action not permitted.")
	case errors.Is(err, editorial.ErrNotFound):
		x.fail(http.StatusNotFound, "not_found", "Draft not found.")
	case errors.Is(err, editorial.ErrConflict):
		details := map[string]any{}
		if current.ID != "" {
			details["current"] = current
		}
		writeREST(x.w, http.StatusConflict, x.meta, nil, &responseError{Code: "revision_conflict", Message: "The draft or live row changed. Your submitted values were not applied.", Details: details})
	default:
		a.unavailable(x, "editorial", err, "editorial_unavailable", "Editorial content is temporarily unavailable.")
	}
}
