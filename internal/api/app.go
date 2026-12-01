package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"tsuzuri/internal/ai"

	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/access"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/events"
	"tsuzuri/internal/items"
	"tsuzuri/internal/mail"
	"tsuzuri/internal/query"
	"tsuzuri/internal/schema"
	"tsuzuri/internal/storage"
)

// App is the v2 REST API (PRD API-1, API-5, API-8).
type App struct {
	slotsOnce sync.Once
	slots     chan struct{}

	DB      *pgxpool.Pool
	Auth    *auth.Service
	Items   *items.Service
	Origin  string // public origin for CSRF checks and OIDC callbacks, e.g. https://cms.example.com
	Version string
	Secure  bool   // Secure cookies (false only for plain-http local development)
	Key     []byte // signs cursors

	Storage    *storage.Locations // file bytes (PRD AST-1)
	StagingDir string             // tus uploads in progress
	CacheDir   string             // rendered asset transforms
	Files      FilesConfig
	Mail       mail.Sender // password reset, invitations, mentions
	Logs       *LogRing    // recent request logs for the live stream
	Events     *events.Bus // committed changes (realtime, flows, caches)
	Realtime   RealtimeConfig
	Flows      FlowsConfig
	Cache      CacheConfig // response cache (API-7)
	MCP        MCPConfig
	AIStub     ai.Provider // tests: the provider behind the "stub" kind

	flowOnce      sync.Once
	inner         http.Handler // the API without the cache, for in-process calls (MCP)
	mcpOnce       sync.Once
	mcpLimit      *mcpLimiter
	cacheOnce     sync.Once
	cacheState    *responseCache
	gqlOnce       sync.Once
	gqlSchemas    *gqlCache
	flowSt        *flowState
	presenceOnce  sync.Once
	presenceRooms *presenceHub

	server *Server

	mu      sync.Mutex
	engine  *query.Engine
	version int64
}

// Cookie names.
const (
	SessionCookie = "tsuzuri_session"
	RefreshCookie = "tsuzuri_refresh"
)

// Handler builds the API handler, mounted under BasePath.
func (a *App) Handler() http.Handler {
	a.server = New("Tsuzuri", a.Version)
	if a.Items != nil && a.Items.Hooks == nil {
		a.Items.Hooks = activityHooks{a}
	}
	a.routes()
	a.inner = a.server.Handler()
	inner := a.cacheMiddleware(a.inner)
	// Resolve the caller once per request and remember who is acting, for
	// activity rows. Failures are left to the route (public routes and
	// clear 401s).
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := a.caller(r)
		if err != nil && staleSession(r, err) {
			// A session cookie that no longer resolves (signed out
			// elsewhere, expired, revoked, or a recreated database) is
			// dropped, so the browser reaches the sign-in page instead of
			// every request failing. Bearer tokens still get their 401.
			http.SetCookie(w, a.cookie(SessionCookie, "", -1))
			r = withoutCookie(r, SessionCookie)
			c, err = a.caller(r)
		}
		if err == nil {
			r = withActor(r.WithContext(context.WithValue(r.Context(), callerKey{}, c)), c)
		}
		inner.ServeHTTP(w, r)
	})
}

// staleSession reports whether err came from a session cookie alone: no
// bearer token in the header or query.
func staleSession(r *http.Request, err error) bool {
	var e *Error
	if !errors.As(err, &e) || e.Code != "invalid_token" {
		return false
	}
	if r.Header.Get("Authorization") != "" || r.URL.Query().Get("access_token") != "" {
		return false
	}
	_, ckErr := r.Cookie(SessionCookie)
	return ckErr == nil
}

// withoutCookie returns a copy of r without the named cookie.
func withoutCookie(r *http.Request, name string) *http.Request {
	r2 := r.Clone(r.Context())
	r2.Header.Del("Cookie")
	for _, ck := range r.Cookies() {
		if ck.Name != name {
			r2.AddCookie(ck)
		}
	}
	return r2
}

// Engine returns the query engine for the current schema, reloading it
// after schema changes (tsuzuri_migrations grows on every apply).
func (a *App) Engine(ctx context.Context) (*query.Engine, error) {
	var v int64
	if err := a.DB.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM public.tsuzuri_migrations`).Scan(&v); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.engine != nil && v == a.version {
		return a.engine, nil
	}
	s, _, err := schema.Read(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	changed := a.engine != nil
	a.engine = &query.Engine{Model: query.NewModel(schema.WithSystem(s)), Limits: query.DefaultLimits}
	a.version = v
	if changed && a.Cache.Enabled {
		// The schema changed (possibly via the CLI): cached answers may be
		// shaped by the old one. Purge without holding a.mu.
		go a.PurgeCache(context.WithoutCancel(ctx))
	}
	return a.engine, nil
}

// CurrentEngine is for code running inside a write transaction (the item
// service, activity hooks): it returns the engine the request already
// loaded, without taking a second pool connection while the transaction
// holds one — with enough concurrent writes that pattern exhausts the pool.
// Only before the first request does it load the model.
func (a *App) CurrentEngine() *query.Engine {
	a.mu.Lock()
	e := a.engine
	a.mu.Unlock()
	if e != nil {
		return e
	}
	e, _ = a.Engine(context.Background())
	return e
}

// ---------------------------------------------------------------- callers

type callerKey struct{}

// Caller is the resolved request identity.
type Caller struct {
	Principal *auth.Principal // nil: public
	Perms     query.Permissions
	Writer    items.Writer
	Set       *access.Set
	IP        netip.Addr
}

func (c *Caller) User() string {
	if c.Principal == nil {
		return ""
	}
	return c.Principal.User
}

// caller resolves credentials once per request: a bearer token or the
// session cookie. Bad credentials are 401, never anonymous access.
func (a *App) caller(r *http.Request) (*Caller, error) {
	if c, ok := r.Context().Value(callerKey{}).(*Caller); ok {
		return c, nil
	}
	ctx := r.Context()
	ip := clientIP(r)
	bearer := ""
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, tok, ok := strings.Cut(h, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" {
			return nil, &Error{Status: 401, Code: "invalid_token", Message: "Authorization must be a Bearer token."}
		}
		bearer = tok
	} else if q := r.URL.Query().Get("access_token"); q != "" {
		bearer = q // compatible with reference clients (TOK-6); prefer the header
	}
	session := ""
	if ck, err := r.Cookie(SessionCookie); err == nil {
		session = ck.Value
	}
	surface := "api"
	if r.URL.Path == BasePath+"/graphql" || strings.HasPrefix(r.URL.Path, BasePath+"/graphql/") {
		surface = "graphql" // token surfaces (TOK-1): API, GraphQL, realtime, MCP
	}
	return a.resolve(ctx, credentials{bearer: bearer, session: session, ip: ip, userAgent: r.UserAgent(), surface: surface})
}

// credentials are what a caller presented; realtime connections keep them
// to re-check permissions on every event.
type credentials struct {
	bearer, session, userAgent, surface string
	ip                                  netip.Addr
}

// resolve turns credentials into a caller: identity, then policies.
func (a *App) resolve(ctx context.Context, cr credentials) (*Caller, error) {
	p, err := a.Auth.Authenticate(ctx, cr.bearer, cr.session, auth.Client{IP: cr.ip, UserAgent: cr.userAgent})
	if err != nil {
		return nil, mapError(err)
	}
	c := &Caller{Principal: p, IP: cr.ip}
	var acc *access.Accountability
	if p == nil {
		acc, err = access.Public(ctx, a.DB, cr.ip)
	} else {
		surface := cr.surface
		if surface == "" {
			surface = "api"
		}
		if !p.Allows(surface) {
			return nil, &Error{Status: 403, Code: "forbidden", Message: fmt.Sprintf("This token isn't allowed to use %s.", surface)}
		}
		acc, err = access.ForUser(ctx, a.DB, p.User, cr.ip)
	}
	if errors.Is(err, access.ErrInactive) {
		return nil, &Error{Status: 401, Code: "invalid_token", Message: "Invalid or revoked credentials."}
	}
	if err != nil {
		return nil, err
	}
	set, err := access.Load(ctx, a.DB, acc)
	if err != nil {
		return nil, err
	}
	c.Set, c.Perms, c.Writer = set, set, set
	if p != nil && p.Via == "personal_token" && (p.ReadOnly || p.Collections != nil) {
		r := &access.Restricted{Set: set, ReadOnly: p.ReadOnly, Collections: p.Collections}
		c.Perms, c.Writer = r, r
	}
	return c, nil
}

// withCaller resolves the caller and enforces CSRF for cookie-authenticated
// writes: the browser's Origin must be ours.
func (a *App) withCaller(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := a.caller(r)
		if err != nil {
			writeError(w, r, toError(err))
			return
		}
		if c.Principal != nil && c.Principal.Via == "session" && !safeMethod(r.Method) && !a.sameOrigin(r) {
			writeError(w, r, &Error{Status: 403, Code: "csrf", Message: "Cross-site request refused."})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, c)))
	})
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func (a *App) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Browsers send Origin on cross-site writes; Sec-Fetch-Site is a
		// second signal for clients that omit it.
		return r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	if a.Origin != "" {
		return origin == a.Origin
	}
	return origin == "http://"+r.Host || origin == "https://"+r.Host
}

func clientIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

// ---------------------------------------------------------------- errors

func mapError(err error) error {
	var ae *auth.Error
	var qe *query.Error
	var ie *items.Error
	var we *access.WriteError
	switch {
	case errors.As(err, &ae):
		return &Error{Status: ae.Status, Code: ae.Code, Message: ae.Msg}
	case errors.As(err, &qe):
		return &Error{Status: qe.Status, Code: qe.Code, Message: qe.Msg}
	case errors.As(err, &ie):
		e := &Error{Status: ie.Status, Code: ie.Code, Message: ie.Msg}
		if ie.Field != "" {
			e.Details = map[string]any{"field": ie.Field}
		}
		return e
	case errors.As(err, &we):
		e := &Error{Status: we.Status, Code: we.Code, Message: we.Msg}
		if we.Field != "" {
			e.Details = map[string]any{"field": we.Field}
		}
		return e
	}
	return err
}

func toError(err error) *Error {
	var e *Error
	if errors.As(mapError(err), &e) {
		return e
	}
	return handleError(context.Background(), err).(*Error)
}

// ---------------------------------------------------------------- cursors

// signCursor makes an opaque, tamper-proof cursor bound to the collection,
// the query shape and the caller.
func (a *App) signCursor(values []any, binding string) string {
	raw, _ := json.Marshal(values)
	mac := hmac.New(sha256.New, a.Key)
	mac.Write([]byte(binding))
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(append(mac.Sum(nil), raw...))
}

func (a *App) openCursor(token, binding string) ([]any, bool) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) < sha256.Size {
		return nil, false
	}
	mac := hmac.New(sha256.New, a.Key)
	mac.Write([]byte(binding))
	mac.Write(b[sha256.Size:])
	if !hmac.Equal(mac.Sum(nil), b[:sha256.Size]) {
		return nil, false
	}
	var values []any
	if json.Unmarshal(b[sha256.Size:], &values) != nil {
		return nil, false
	}
	return values, true
}
