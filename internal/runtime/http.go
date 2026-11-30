package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"go.uber.org/zap"
	"tsuzuri/internal/content"
	"tsuzuri/internal/editorial"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
	"tsuzuri/internal/policy"
	"tsuzuri/internal/views"
)

func startAPI(lc fx.Lifecycle, c config, d *dependencies, ids *identity.Service, items *content.Service, drafts *editorial.Service, saved *views.Service, l *zap.Logger, shutdown fx.Shutdowner) {
	var server *http.Server
	var studio *os.Root
	lc.Append(fx.Hook{OnStart: func(context.Context) error {
		if !disjoint(c.storage, c.studio) {
			return errors.New("studio build must exist outside storage")
		}
		var err error
		studio, err = os.OpenRoot(c.studio)
		if err != nil {
			return errors.New("studio directory unavailable")
		}
		if !hasShell(studio) {
			studio.Close()
			return errors.New("studio index.html unavailable")
		}
		listener, err := net.Listen("tcp", c.addr)
		if err != nil {
			studio.Close()
			return err
		}
		spec, err := newLiveSpec()
		if err != nil {
			listener.Close()
			studio.Close()
			return err
		}
		handler := &api{
			studio: studio, public: d.volumes.public, ready: d.check, tele: d.tele, log: l, auth: ids, spec: spec, origin: c.origin,
			content: items, editorial: drafts, views: saved,
			schema: func(ctx context.Context, p identity.Principal) (enrollment.Schema, error) {
				grants, err := policy.Load(ctx, d.pool, p)
				if err != nil {
					return enrollment.Schema{}, err
				}
				return grants.Schema(), nil
			},
		}
		server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: zap.NewStdLog(l.Named("http"))}
		go func() {
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				l.Error("http listener failed")
				_ = shutdown.Shutdown(fx.ExitCode(1))
			}
		}()
		l.Info("http listening", zap.String("address", listener.Addr().String()))
		return nil
	}, OnStop: func(ctx context.Context) error {
		drain, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		err := server.Shutdown(drain)
		if err != nil {
			_ = server.Close()
		}
		return errors.Join(err, studio.Close())
	}})
}

func hasShell(root *os.Root) bool {
	f, err := root.Open("index.html")
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	return err == nil && stat.Mode().IsRegular() && stat.Size() > 0
}

type api struct {
	studio, public *os.Root
	ready          func(context.Context) error
	auth           identityService
	content        contentService
	editorial      editorialService
	views          viewService
	schema         schemaFor // fails closed on enrollment drift
	spec           *liveSpec
	tele           *telemetry
	log            *zap.Logger
	origin         string // PUBLIC_ORIGIN; empty means derive from the request
}

type responseStatus struct {
	http.ResponseWriter
	status int
}

func (w *responseStatus) WriteHeader(n int) { w.status = n; w.ResponseWriter.WriteHeader(n) }

// Unwrap lets http.ResponseController reach Flush (log streams).
func (w *responseStatus) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func routeFor(p string) string {
	switch p {
	case "/", "/healthz", "/readyz":
		return p
	}
	if route, ok := apiRoute(p); ok {
		return route
	}
	for _, prefix := range []string{"/api", "/preview", "/studio-static", "/assets"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return prefix + "/*"
		}
	}
	return "unmatched"
}

func (a *api) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	start := time.Now()
	route := routeFor(r.URL.Path)
	ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := a.tele.tracer.Start(ctx, route, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	w := &responseStatus{out, 200}
	id := rand.Text()
	w.Header().Set("X-Request-ID", id)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	p, authenticated := a.dispatch(w, r.WithContext(ctx), route, id)
	method := r.Method
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		method = "_OTHER"
	}
	attrs := []attribute.KeyValue{attribute.String("http.route", route), attribute.String("http.request.method", method), attribute.Int("http.response.status_code", w.status)}
	span.SetAttributes(attrs...)
	if w.status >= 500 {
		span.SetStatus(codes.Error, "service unavailable")
	}
	a.tele.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attrs...))
	fields := []zap.Field{zap.String("request_id", id), zap.String("trace_id", span.SpanContext().TraceID().String()), zap.String("span_id", span.SpanContext().SpanID().String()), zap.String("method", method), zap.String("route", route), zap.Int("status", w.status), zap.Duration("duration", time.Since(start))}
	if authenticated {
		// Principal kind and account only: never emails, cookies, tokens or CSRF values.
		fields = append(fields, zap.String("principal", p.Kind), zap.String("account_id", p.AccountID))
	}
	a.log.Info("http request", fields...)
}

func (a *api) dispatch(w http.ResponseWriter, r *http.Request, route, id string) (identity.Principal, bool) {
	if _, ok := routes[route]; ok {
		return a.serveAPI(w, r, route, responseMeta{RequestID: id})
	}
	switch route {
	case "/api/*":
		writeREST(w, 404, responseMeta{RequestID: id}, nil, &responseError{Code: "not_found", Message: "Not found."})
		return identity.Principal{}, false
	case "/preview/*":
		writeREST(w, 401, responseMeta{RequestID: id}, nil, &responseError{Code: "unauthorized", Message: "Authentication required."})
		return identity.Principal{}, false
	case "unmatched":
		http.NotFound(w, r)
		return identity.Principal{}, false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return identity.Principal{}, false
	}
	switch route {
	case "/healthz", "/readyz":
		w.Header().Set("Content-Type", "application/json")
		body := `{"status":"ok"}`
		if route == "/readyz" {
			body = `{"status":"ready"}`
			if a.ready(r.Context()) != nil || !hasShell(a.studio) {
				body = `{"status":"unavailable"}`
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}
		if r.Method != "HEAD" {
			_, _ = w.Write([]byte(body))
		}
	case "/":
		serveFile(w, r, a.studio, "index.html", false)
	case "/studio-static/*":
		serveFile(w, r, a.studio, strings.TrimPrefix(r.URL.Path, "/"), false)
	case "/assets/*":
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		if strings.Count(name, "/") != 1 || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return identity.Principal{}, false
		}
		serveFile(w, r, a.public, name, true)
	}
	return identity.Principal{}, false
}

func serveFile(w http.ResponseWriter, r *http.Request, root *os.Root, name string, published bool) {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		http.NotFound(w, r)
		return
	}
	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(segment, ".") {
			http.NotFound(w, r)
			return
		}
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if published {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, path.Base(name), s.ModTime(), f)
}
