package api

import (
	"net/http"

	"github.com/go-fuego/fuego"
)

// ItemsHandler serves every collection through generic routes. Collections
// are created at runtime, so these routes are hidden from Fuego's generated
// document; their per-collection documentation comes from CollectionDocs.
// Handlers read the collection with r.PathValue("collection") and the key
// with r.PathValue("id"), validate against collection metadata, and write
// responses with WriteOK, WritePage or WriteError.
type ItemsHandler interface {
	List(w http.ResponseWriter, r *http.Request)
	Read(w http.ResponseWriter, r *http.Request)
	Create(w http.ResponseWriter, r *http.Request)
	Update(w http.ResponseWriter, r *http.Request)
	Delete(w http.ResponseWriter, r *http.Request)
}

// RegisterItems mounts the generic item routes (PRD §5 "Dynamic collections
// stay outside Fuego's generator").
func (s *Server) RegisterItems(h ItemsHandler) {
	const list, one = BasePath + "/items/{collection}", BasePath + "/items/{collection}/{id}"
	hide := fuego.OptionHide()
	fuego.GetStd(s.F, list, h.List, hide)
	fuego.PostStd(s.F, list, h.Create, hide)
	fuego.GetStd(s.F, one, h.Read, hide)
	fuego.PatchStd(s.F, one, h.Update, hide)
	fuego.DeleteStd(s.F, one, h.Delete, hide)
}

// WriteOK writes a success envelope from a plain net/http handler.
func WriteOK(w http.ResponseWriter, r *http.Request, status int, data any) {
	writeJSON(w, status, Envelope[any]{Meta: Meta{RequestID: RequestID(r.Context())}, Data: data})
}

// WritePage writes a collection page from a plain net/http handler.
func WritePage(w http.ResponseWriter, r *http.Request, data []any, p Pagination) {
	writeJSON(w, http.StatusOK, Page(r.Context(), data, p))
}

// WriteError writes an error envelope from a plain net/http handler. Errors
// that aren't *Error become internal_error.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	writeError(w, r, handleError(r.Context(), err).(*Error))
}
