package runtime

import (
	"encoding/json"
	"net/http"
)

type responseMeta struct {
	RequestID  string      `json:"requestId"`
	Pagination *pagination `json:"pagination,omitempty"`
}

type pagination struct {
	Limit      int     `json:"limit"`
	NextCursor *string `json:"nextCursor"`
	HasMore    bool    `json:"hasMore"`
	Total      *int64  `json:"total,omitempty"`
}
type responseError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}
type envelope struct {
	Meta  responseMeta   `json:"meta"`
	Data  any            `json:"data"`
	Error *responseError `json:"error"`
}

func writeREST(w http.ResponseWriter, status int, meta responseMeta, data any, failure *responseError) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Request-ID", meta.RequestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(envelope{meta, data, failure})
}
