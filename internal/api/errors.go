package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-fuego/fuego"
)

// Error is the only error type that reaches clients. Anything else becomes a
// 500 internal_error without leaking its message.
type Error struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
	Err     error // internal cause, never serialized
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// StatusCode implements fuego.ErrorWithStatus.
func (e *Error) StatusCode() int { return e.Status }

// Common constructors. Codes are v1 snake_case (PRD API-8).
func BadRequest(code, msg string, details map[string]any) *Error {
	return &Error{Status: http.StatusBadRequest, Code: code, Message: msg, Details: details}
}
func Unauthorized(msg string) *Error {
	return &Error{Status: http.StatusUnauthorized, Code: "unauthorized", Message: msg}
}
func Forbidden(msg string) *Error {
	return &Error{Status: http.StatusForbidden, Code: "forbidden", Message: msg}
}

// NotFound is also used for rows the caller may not read (PRD API-8).
func NotFound(msg string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "not_found", Message: msg}
}
func Conflict(code, msg string, details map[string]any) *Error {
	return &Error{Status: http.StatusConflict, Code: code, Message: msg, Details: details}
}

// handleError is installed as Fuego's engine error handler. It maps every
// error, including Fuego's own deserialization and validation errors, onto
// *Error so the serializer only ever sees one shape.
func handleError(ctx context.Context, err error) error {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	// Fuego's typed errors (BadRequestError, …) carry the status on the outer
	// type and unwrap to an HTTPError whose own Status may be zero, so the
	// status comes from the first ErrorWithStatus in the chain.
	var withStatus fuego.ErrorWithStatus
	hasStatus := errors.As(err, &withStatus)
	var fe fuego.HTTPError
	if errors.As(err, &fe) {
		if hasStatus {
			fe.Status = withStatus.StatusCode()
		}
		return fromFuego(fe)
	}
	if hasStatus {
		return fromStatus(withStatus.StatusCode(), err)
	}
	slog.ErrorContext(ctx, "unhandled API error", "error_class", "internal")
	return &Error{Status: http.StatusInternalServerError, Code: "internal_error", Message: "Internal server error.", Err: err}
}

func fromFuego(fe fuego.HTTPError) *Error {
	status := fe.StatusCode()
	e := fromStatus(status, fe)
	if status == http.StatusBadRequest {
		e.Code, e.Message = "invalid_payload", "The request body or parameters are invalid."
		if len(fe.Errors) > 0 {
			fields := make([]map[string]any, 0, len(fe.Errors))
			for _, item := range fe.Errors {
				fields = append(fields, map[string]any{"name": item.Name, "reason": item.Reason})
			}
			e.Code = "validation_failed"
			e.Details = map[string]any{"fields": fields}
		}
	}
	return e
}

func fromStatus(status int, cause error) *Error {
	code := map[int]string{
		http.StatusBadRequest:            "invalid_payload",
		http.StatusUnauthorized:          "unauthorized",
		http.StatusForbidden:             "forbidden",
		http.StatusNotFound:              "not_found",
		http.StatusMethodNotAllowed:      "method_not_allowed",
		http.StatusConflict:              "conflict",
		http.StatusRequestEntityTooLarge: "payload_too_large",
		http.StatusUnsupportedMediaType:  "unsupported_media_type",
		http.StatusTooManyRequests:       "too_many_requests",
		http.StatusServiceUnavailable:    "service_unavailable",
	}[status]
	if code == "" {
		if status >= 500 {
			return &Error{Status: http.StatusInternalServerError, Code: "internal_error", Message: "Internal server error.", Err: cause}
		}
		code = "request_failed"
	}
	return &Error{Status: status, Code: code, Message: http.StatusText(status) + ".", Err: cause}
}

// sendError is Fuego's error serializer: it always writes the v1 envelope.
func sendError(w http.ResponseWriter, r *http.Request, err error) {
	e, ok := err.(*Error)
	if !ok {
		e = handleError(r.Context(), err).(*Error)
	}
	writeError(w, r, e)
}

func writeError(w http.ResponseWriter, r *http.Request, e *Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(ErrorEnvelope{
		Meta:  Meta{RequestID: RequestID(r.Context())},
		Error: ErrorBody{Code: e.Code, Message: e.Message, Details: e.Details},
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
