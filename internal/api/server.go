package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-fuego/fuego"
)

// BasePath is where every v2 REST route lives (PRD API-8, decision D1).
const BasePath = "/api/v1"

// Server wraps a Fuego server configured for Tsuzuri: no Fuego spec route,
// no Swagger UI, no local spec file, our envelope for every response and
// error, and documented error responses that use ErrorEnvelope.
type Server struct {
	F *fuego.Server

	once    sync.Once
	base    []byte // marshalled, normalized base document
	baseErr error
}

// errorResponses are documented on every typed route, replacing Fuego's
// default HTTPError entries for 400 and 500.
var errorResponses = []struct {
	status int
	desc   string
}{
	{http.StatusBadRequest, "Invalid payload or parameters"},
	{http.StatusUnauthorized, "Missing, invalid or expired credentials"},
	{http.StatusForbidden, "Authenticated but not permitted"},
	{http.StatusNotFound, "Not found or not visible to the caller"},
	{http.StatusInternalServerError, "Internal server error"},
}

// New builds the Fuego server. Routes are registered on the result before
// Handler or Spec is first called.
func New(title, version string) *Server {
	routeOpts := make([]fuego.RouteOption, 0, len(errorResponses))
	for _, r := range errorResponses {
		routeOpts = append(routeOpts, fuego.OptionAddResponse(r.status, r.desc, fuego.Response{Type: ErrorEnvelope{}}))
	}
	f := fuego.NewServer(
		fuego.WithoutStartupMessages(),
		fuego.WithoutLogger(),
		// Fuego's logging middleware overwrites X-Request-ID with its own ID,
		// which breaks meta.requestId == X-Request-ID. Our middleware owns it.
		fuego.WithLoggingMiddleware(fuego.LoggingConfig{DisableRequest: true, DisableResponse: true}),
		fuego.WithErrorSerializer(sendError),
		fuego.WithRouteOptions(routeOpts...),
		fuego.WithEngineOptions(
			fuego.WithErrorHandler(handleError),
			// No X-Powered-By or Server-Timing: they leak framework and timing data.
			fuego.WithoutFlowHeaders(),
			fuego.WithOpenAPIConfig(fuego.OpenAPIConfig{
				DisableLocalSave:     true,
				DisableSwaggerUI:     true,
				DisableDefaultServer: true,
				DisableMessages:      true,
				Info:                 &openapi3.Info{Title: title, Version: version},
			}),
		),
	)
	return &Server{F: f}
}

// Handler returns the API handler. Fuego's own spec and UI routes are never
// registered because Server.Run is never called; the per-caller document is
// served by SpecHandler instead.
func (s *Server) Handler() http.Handler { return WithRequestID(s.F.Mux) }

// Base returns a fresh deep copy of the normalized Fuego document as plain
// JSON maps, ready for per-caller additions.
func (s *Server) Base() (map[string]any, error) {
	s.once.Do(func() {
		doc := s.F.OutputOpenAPISpec()
		raw, err := json.Marshal(doc)
		if err != nil {
			s.baseErr = fmt.Errorf("marshal base spec: %w", err)
			return
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			s.baseErr = err
			return
		}
		normalize(m)
		s.base, s.baseErr = json.Marshal(m)
	})
	if s.baseErr != nil {
		return nil, s.baseErr
	}
	var out map[string]any
	if err := json.Unmarshal(s.base, &out); err != nil {
		return nil, err
	}
	return out, nil
}
