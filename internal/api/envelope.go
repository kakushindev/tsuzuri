// Package api hosts the v2 HTTP surface: typed system routes registered with
// Fuego, generic collection handlers, the v1 {meta, data, error} envelope and
// the per-caller OpenAPI document (PRD §5, API-5, API-8).
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
)

// Meta is the envelope's meta object. RequestID always matches the
// X-Request-ID response header.
type Meta struct {
	RequestID string `json:"requestId" validate:"required"`
	Revision  string `json:"revision,omitempty"`
}

// Pagination is present on every collection read (PRD API-8). Total and
// CollectionTotal appear only when requested with meta=filter_count or
// meta=total_count.
type Pagination struct {
	Limit           int     `json:"limit" validate:"required"`
	Offset          int     `json:"offset" validate:"required"`
	NextCursor      *string `json:"nextCursor" validate:"required"`
	HasMore         bool    `json:"hasMore" validate:"required"`
	Total           *int64  `json:"total,omitempty"`
	CollectionTotal *int64  `json:"collectionTotal,omitempty"`
}

// ErrorBody is the envelope's error object.
type ErrorBody struct {
	Code    string         `json:"code" validate:"required"`
	Message string         `json:"message" validate:"required"`
	Details map[string]any `json:"details,omitempty"`
}

// Envelope is the success body of every REST JSON response. Error is always
// null on success; handlers build it with OK.
type Envelope[T any] struct {
	Meta  Meta       `json:"meta" validate:"required"`
	Data  T          `json:"data" validate:"required"`
	Error *ErrorBody `json:"error" validate:"required"`
}

// ErrorEnvelope is the body of every REST JSON error response.
type ErrorEnvelope struct {
	Meta  Meta      `json:"meta" validate:"required"`
	Data  *struct{} `json:"data" validate:"required"`
	Error ErrorBody `json:"error" validate:"required"`
}

type requestIDKey struct{}

// RequestID returns the request ID assigned by WithRequestID, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// OK wraps data in a success envelope for the current request.
func OK[T any](ctx context.Context, data T) Envelope[T] {
	return Envelope[T]{Meta: Meta{RequestID: RequestID(ctx)}, Data: data}
}

// PageMeta is Meta for collection reads, where pagination is required.
type PageMeta struct {
	RequestID  string     `json:"requestId" validate:"required"`
	Pagination Pagination `json:"pagination" validate:"required"`
}

// PageEnvelope is the success body of every collection read.
type PageEnvelope[T any] struct {
	Meta  PageMeta   `json:"meta" validate:"required"`
	Data  []T        `json:"data" validate:"required"`
	Error *ErrorBody `json:"error" validate:"required"`
}

// Page wraps a collection read with its pagination block. A nil slice is
// sent as [] so empty pages keep an array body.
func Page[T any](ctx context.Context, data []T, p Pagination) PageEnvelope[T] {
	if data == nil {
		data = []T{}
	}
	return PageEnvelope[T]{Meta: PageMeta{RequestID: RequestID(ctx), Pagination: p}, Data: data}
}

// WithRequestID assigns a request ID, echoes it in X-Request-ID and marks
// every API response private. It must wrap the whole API mux so errors
// produced before a handler runs still carry the ID.
func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-ID", id)
		w.Header().Set("Cache-Control", "private, no-store")
		next.ServeHTTP(&headerFilter{ResponseWriter: w}, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

// headerFilter drops framework headers Fuego still sets when flow headers are
// disabled (it adds Server-Timing while deserializing request bodies).
type headerFilter struct {
	http.ResponseWriter
	wrote bool
}

func (h *headerFilter) WriteHeader(code int) {
	if !h.wrote {
		h.wrote = true
		hdr := h.ResponseWriter.Header()
		for _, k := range []string{"Server-Timing", "X-Powered-By", "Trailer"} {
			hdr.Del(k)
		}
	}
	h.ResponseWriter.WriteHeader(code)
}

func (h *headerFilter) Write(b []byte) (int, error) {
	if !h.wrote {
		h.WriteHeader(http.StatusOK)
	}
	return h.ResponseWriter.Write(b)
}

func (h *headerFilter) Unwrap() http.ResponseWriter { return h.ResponseWriter }

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
