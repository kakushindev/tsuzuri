package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	v2api "tsuzuri/internal/api"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/events"
	"tsuzuri/internal/imaging"
	"tsuzuri/internal/items"
	"tsuzuri/internal/mail"
	"tsuzuri/internal/storage"
)

// Version is the API version reported by /server/info.
const Version = "2.0.0-dev"

// startV2API serves the REST API under /api/v1, health probes, assets and
// the studio shell.
func startV2API(lc fx.Lifecycle, c config, d *dependencies, pool *pgxpool.Pool, l *zap.Logger, shutdown fx.Shutdowner) {
	var server *http.Server
	stopEvents := func() {}
	var studio *os.Root
	lc.Append(fx.Hook{OnStart: func(context.Context) error {
		key := os.Getenv("TSUZURI_SECRET_KEY")
		if key == "" {
			return errors.New("TSUZURI_SECRET_KEY is required (32 bytes, or base64 of 32 bytes); it encrypts 2FA and SSO secrets")
		}
		box, err := auth.NewBox(key)
		if err != nil {
			return err
		}
		if !disjoint(c.storage, c.studio) {
			return errors.New("studio build must exist outside storage")
		}
		if studio, err = os.OpenRoot(c.studio); err != nil {
			return errors.New("studio directory unavailable")
		}
		cursorKey := sha256.Sum256([]byte("tsuzuri cursor key\x00" + key))
		app := &v2api.App{
			DB:      pool,
			Auth:    &auth.Service{DB: pool, Box: box},
			Origin:  c.origin,
			Version: Version,
			Secure:  !strings.HasPrefix(c.origin, "http://"),
			Key:     cursorKey[:],
		}
		locations, err := storage.New(filepath.Join(c.storage, "private"), os.Getenv)
		if err != nil {
			return err
		}
		app.Storage = locations
		app.StagingDir = filepath.Join(c.storage, "private", "tus")
		app.CacheDir = filepath.Join(c.storage, "private", "cache")
		if mb, err := strconv.Atoi(os.Getenv("FILES_MAX_UPLOAD_MB")); err == nil && mb > 0 {
			app.Files.MaxUpload = int64(mb) << 20
		}
		app.Files.ImportAllowPrivate = os.Getenv("FILES_IMPORT_ALLOW_PRIVATE") == "true"
		if v := os.Getenv("ASSETS_TRANSFORM_CONCURRENCY"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("ASSETS_TRANSFORM_CONCURRENCY must be a positive number")
			}
			app.Files.TransformConcurrency = n
		}
		imaging.Start()
		sender, err := mail.FromEnv(os.Getenv, func(m mail.Message) {
			l.Info("email", zap.String("subject", m.Subject)) // never the recipient or the link
		})
		if err != nil {
			return err
		}
		app.Mail = sender
		app.Logs = v2api.NewLogRing(500)
		app.Events = events.NewBus()
		listenCtx, stopListening := context.WithCancel(context.Background())
		stopEvents = stopListening
		go app.Events.Listen(listenCtx, pool)
		if os.Getenv("WEBSOCKETS_AUTH") == "public" {
			app.Realtime.Auth = "public"
		}
		flowsCfg, err := flowsConfig(os.Getenv)
		if err != nil {
			return err
		}
		flowLog := l.Named("flows")
		flowsCfg.Logf = func(format string, args ...any) { flowLog.Info(fmt.Sprintf(format, args...)) }
		app.Flows = flowsCfg
		cacheCfg, err := cacheConfig(os.Getenv)
		if err != nil {
			return err
		}
		app.Cache = cacheCfg
		if v := os.Getenv("MCP_RATE_LIMIT"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("MCP_RATE_LIMIT must be a positive number of tool calls per minute")
			}
			app.MCP.RatePerMinute = n
		}
		reqLog := l.WithOptions(zap.WrapCore(func(c zapcore.Core) zapcore.Core { return zapcore.NewTee(c, app.Logs) }))
		app.Items = &items.Service{Engine: app.CurrentEngine, Hash: auth.HashPassword}
		cors, err := corsOrigins(os.Getenv("CORS_ORIGINS"))
		if err != nil {
			return err
		}
		apiHandler := app.Handler()
		app.StartFlows(listenCtx) // queued and scheduled flows; safe on every instance
		h := &v2Handler{cors: cors, api: apiHandler, studio: studio, ready: d.check, tele: d.tele, log: reqLog}
		listener, err := net.Listen("tcp", c.addr)
		if err != nil {
			studio.Close()
			return err
		}
		server = &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: zap.NewStdLog(l.Named("http"))}
		go func() {
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				l.Error("http listener failed")
				_ = shutdown.Shutdown(fx.ExitCode(1))
			}
		}()
		l.Info("http listening", zap.String("address", listener.Addr().String()))
		return nil
	}, OnStop: func(ctx context.Context) error {
		stopEvents()
		if server == nil {
			return nil
		}
		drain, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		err := server.Shutdown(drain)
		if err != nil {
			_ = server.Close()
		}
		return errors.Join(err, studio.Close())
	}})
}

// corsOrigins parses CORS_ORIGINS: a comma-separated list of exact origins
// (scheme://host[:port]) allowed to call the API from a browser. Wildcards
// aren't accepted: responses carry credentials.
func corsOrigins(v string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, o := range strings.Split(v, ",") {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || o != u.Scheme+"://"+u.Host {
			return nil, fmt.Errorf("CORS_ORIGINS: %q must be scheme://host[:port]", o)
		}
		out[o] = true
	}
	return out, nil
}

type v2Handler struct {
	cors   map[string]bool // allowed browser origins for the API
	api    http.Handler
	studio *os.Root
	ready  func(context.Context) error
	tele   *telemetry
	log    *zap.Logger
}

func v2Route(p string) string {
	switch {
	case p == "/healthz" || p == "/readyz":
		return p
	case strings.HasPrefix(p, v2api.BasePath+"/items/"):
		return v2api.BasePath + "/items/*"
	case strings.HasPrefix(p, v2api.BasePath+"/"):
		return v2api.BasePath + "/*"
	case strings.HasPrefix(p, "/assets/"):
		return "/assets/*"
	case p == "/websocket":
		return p
	case strings.HasPrefix(p, "/.well-known/oauth-") || p == "/.well-known/openid-configuration":
		return "/.well-known/*" // OAuth metadata for MCP clients
	case strings.HasPrefix(p, "/studio-static/"):
		return "/studio-static/*"
	}
	return "/studio"
}

func (h *v2Handler) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	start := time.Now()
	route := v2Route(r.URL.Path)
	ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := h.tele.tracer.Start(ctx, route, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	// Uploads and asset transforms get longer than other requests.
	budget := 25 * time.Second
	if route == "/assets/*" || strings.HasPrefix(r.URL.Path, v2api.BasePath+"/files") || strings.HasPrefix(r.URL.Path, v2api.BasePath+"/utils/import") {
		budget = 10 * time.Minute
	}
	var cancel context.CancelFunc
	if route == "/websocket" {
		ctx, cancel = context.WithCancel(ctx) // long-lived; closes with the server
	} else {
		ctx, cancel = context.WithTimeout(ctx, budget)
	}
	defer cancel()
	w := &responseStatus{out, 200}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	r = r.WithContext(ctx)
	switch {
	case route == v2api.BasePath+"/*" || route == v2api.BasePath+"/items/*":
		if origin := r.Header.Get("Origin"); origin != "" && h.cors[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID")
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, SEARCH")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Item-Revision")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				break
			}
		}
		h.api.ServeHTTP(w, r)
	case route == "/websocket" || route == "/.well-known/*":
		h.api.ServeHTTP(w, r)
	case route == "/assets/*" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		h.api.ServeHTTP(w, r) // assets: permission-checked, with transforms
	case route == "/healthz" || route == "/readyz":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		body := `{"status":"ok"}`
		if route == "/readyz" {
			body = `{"status":"ready"}`
			if h.ready(ctx) != nil || !hasShell(h.studio) {
				body = `{"status":"unavailable"}`
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}
		_, _ = w.Write([]byte(body))
	case r.Method != "GET" && r.Method != "HEAD":
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
	case route == "/studio-static/*":
		serveFile(w, r, h.studio, strings.TrimPrefix(r.URL.Path, "/"))
	default:
		// The studio is a single-page app: every other path gets the shell.
		w.Header().Set("Cache-Control", "no-cache")
		serveFile(w, r, h.studio, "index.html")
	}
	method := r.Method
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		method = "_OTHER"
	}
	attrs := []attribute.KeyValue{attribute.String("http.route", route), attribute.String("http.request.method", method), attribute.Int("http.response.status_code", w.status)}
	span.SetAttributes(attrs...)
	if w.status >= 500 {
		span.SetStatus(codes.Error, "server error")
	}
	h.tele.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attrs...))
	// Route templates and status only: never paths, query strings, tokens or bodies.
	h.log.Info("http request", zap.String("request_id", w.Header().Get("X-Request-ID")), zap.String("trace_id", span.SpanContext().TraceID().String()),
		zap.String("method", method), zap.String("route", route), zap.Int("status", w.status), zap.Duration("duration", time.Since(start)))
}

// flowsConfig reads the flow engine settings: FLOWS_SCRIPT_TIMEOUT (a Go
// duration, default 10s), FLOWS_SCRIPT_MAX_MEMORY_MB (default 32),
// FLOWS_ENV_ALLOW_LIST (variables flows may read as $env) and
// FLOWS_REQUEST_ALLOW_PRIVATE (let Request URL reach private networks).
func flowsConfig(env func(string) string) (v2api.FlowsConfig, error) {
	cfg := v2api.FlowsConfig{ScriptTimeout: 10 * time.Second, ScriptMemoryMB: 32}
	if v := env("FLOWS_SCRIPT_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > 5*time.Minute {
			return cfg, fmt.Errorf("FLOWS_SCRIPT_TIMEOUT must be a duration up to 5m")
		}
		cfg.ScriptTimeout = d
	}
	if v := env("FLOWS_SCRIPT_MAX_MEMORY_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1024 {
			return cfg, fmt.Errorf("FLOWS_SCRIPT_MAX_MEMORY_MB must be between 1 and 1024")
		}
		cfg.ScriptMemoryMB = n
	}
	for _, k := range strings.Split(env("FLOWS_ENV_ALLOW_LIST"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			cfg.EnvAllow = append(cfg.EnvAllow, k)
		}
	}
	cfg.RequestAllowPrivate = env("FLOWS_REQUEST_ALLOW_PRIVATE") == "true"
	return cfg, nil
}

// cacheConfig reads the response cache settings (PRD API-7), named as in
// the reference CMS: CACHE_ENABLED, CACHE_STORE (memory or redis, with REDIS as the
// connection URL), CACHE_TTL (default 5m; 30s, 1h, 1d…), CACHE_AUTO_PURGE
// (default true), CACHE_NAMESPACE, CACHE_STATUS_HEADER,
// CACHE_VALUE_MAX_SIZE (bytes), CACHE_SKIP_ALLOWED, and
// CACHE_CONTROL_RULES: a JSON object of path prefixes (after /api/v1) to
// Cache-Control values for anonymous reads.
func cacheConfig(env func(string) string) (v2api.CacheConfig, error) {
	cfg := v2api.CacheConfig{Enabled: env("CACHE_ENABLED") == "true", AutoPurge: env("CACHE_AUTO_PURGE") != "false",
		Namespace: env("CACHE_NAMESPACE"), StatusHeader: env("CACHE_STATUS_HEADER"), SkipAllowed: env("CACHE_SKIP_ALLOWED") == "true"}
	if v := env("CACHE_TTL"); v != "" {
		d, err := parseTTL(v)
		if err != nil || d <= 0 {
			return cfg, fmt.Errorf("CACHE_TTL must be a duration such as 30s, 5m or 1d")
		}
		cfg.TTL = d
	}
	if v := env("CACHE_VALUE_MAX_SIZE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return cfg, fmt.Errorf("CACHE_VALUE_MAX_SIZE must be a positive number of bytes")
		}
		cfg.MaxSize = n
	}
	if v := env("CACHE_CONTROL_RULES"); v != "" {
		if err := json.Unmarshal([]byte(v), &cfg.Control); err != nil {
			return cfg, fmt.Errorf("CACHE_CONTROL_RULES must be a JSON object of path prefixes to Cache-Control values")
		}
	}
	switch env("CACHE_STORE") {
	case "", "memory":
	case "redis":
		if !cfg.Enabled {
			break
		}
		opts, err := redis.ParseURL(env("REDIS"))
		if err != nil {
			return cfg, fmt.Errorf("CACHE_STORE=redis needs REDIS, a redis:// URL")
		}
		cfg.Redis = redis.NewClient(opts)
	default:
		return cfg, fmt.Errorf("CACHE_STORE must be memory or redis")
	}
	return cfg, nil
}

func parseTTL(v string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.Atoi(days)
		return time.Duration(n) * 24 * time.Hour, err
	}
	return time.ParseDuration(v)
}
