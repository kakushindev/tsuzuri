package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"tsuzuri/internal/enrollment"
	"tsuzuri/internal/identity"
)

// identityService is the part of *identity.Service the HTTP layer uses.
type identityService interface {
	Authenticate(ctx context.Context, sessionCookie, bearer string) (identity.Principal, error)
	CheckCSRF(p identity.Principal, header string) bool
	Login(ctx context.Context, email, password string) (identity.Session, error)
	CSRFToken(ctx context.Context, p identity.Principal) (string, error)
	Logout(ctx context.Context, p identity.Principal) error
	CreateToken(ctx context.Context, p identity.Principal, name string, collections []string, expiresAt *time.Time) (identity.Token, string, error)
	ListTokens(ctx context.Context, p identity.Principal, limit int, cursor string) ([]identity.Token, string, error)
	RevokeToken(ctx context.Context, p identity.Principal, id string) error
	ListAccounts(ctx context.Context, p identity.Principal, limit int, cursor string) ([]identity.Account, string, error)
	CreateAccount(ctx context.Context, p identity.Principal, email string, role identity.Role, password string) (identity.Account, error)
	UpdateAccount(ctx context.Context, p identity.Principal, id string, role *identity.Role, disabled *bool) (identity.Account, error)
}

// access is the coarse credential gate of an operation. The same table guards
// dispatch and filters the live OpenAPI document, so they cannot disagree.
type access uint8

const (
	anyone        access = iota // anonymous, sessions and read tokens
	signIn                      // anonymous and sessions; read tokens cannot start sessions
	authenticated               // sessions and read tokens
	sessionOnly                 // cookie sessions; mutations also need CSRF
	adminOnly                   // admin cookie sessions; mutations also need CSRF
)

func (c access) permits(p identity.Principal) bool {
	switch c {
	case anyone:
		return true
	case signIn:
		return p.Kind != identity.KindToken
	case authenticated:
		return p.Kind == identity.KindSession || p.Kind == identity.KindToken
	case sessionOnly:
		return p.Kind == identity.KindSession
	case adminOnly:
		return p.Kind == identity.KindSession && p.Role == identity.RoleAdmin
	}
	return false
}

type operation struct {
	access access
	serve  func(*api, *exchange)
}

const (
	openAPIRoute   = "/api/v1/openapi.json"
	schemaRoute    = "/api/v1/schema"
	sessionRoute   = "/api/v1/session"
	tokensRoute    = "/api/v1/tokens"
	tokenRoute     = "/api/v1/tokens/{id}"
	accountsRoute  = "/api/v1/accounts"
	accountRoute   = "/api/v1/accounts/{id}"
	viewsRoute     = "/api/v1/views"
	viewRoute      = "/api/v1/views/{id}"
	draftsRoute    = "/api/v1/studio/{collection}/drafts"
	draftRoute     = "/api/v1/studio/{collection}/drafts/{id}"
	publishRoute   = "/api/v1/studio/{collection}/drafts/{id}/publish"
	unpublishRoute = "/api/v1/studio/{collection}/drafts/{id}/unpublish"
)

// Keys are the templated paths of contracts/live.json.
var routes = map[string]map[string]operation{
	openAPIRoute: {http.MethodGet: {anyone, (*api).getOpenAPI}},
	schemaRoute:  {http.MethodGet: {anyone, (*api).getSchema}},
	sessionRoute: {
		http.MethodPost:   {signIn, (*api).login},
		http.MethodGet:    {authenticated, (*api).getSession},
		http.MethodDelete: {sessionOnly, (*api).logout},
	},
	tokensRoute:    {http.MethodGet: {sessionOnly, (*api).listTokens}, http.MethodPost: {sessionOnly, (*api).createToken}},
	tokenRoute:     {http.MethodDelete: {sessionOnly, (*api).revokeToken}},
	accountsRoute:  {http.MethodGet: {adminOnly, (*api).listAccounts}, http.MethodPost: {adminOnly, (*api).createAccount}},
	accountRoute:   {http.MethodPatch: {adminOnly, (*api).updateAccount}},
	itemsRoute:     {http.MethodGet: {anyone, (*api).listItems}},
	itemRoute:      {http.MethodGet: {anyone, (*api).getItem}},
	viewsRoute:     {http.MethodGet: {sessionOnly, (*api).listViews}, http.MethodPost: {sessionOnly, (*api).createView}},
	viewRoute:      {http.MethodPut: {sessionOnly, (*api).updateView}, http.MethodDelete: {sessionOnly, (*api).deleteView}},
	draftsRoute:    {http.MethodPost: {sessionOnly, (*api).createDraft}},
	draftRoute:     {http.MethodGet: {sessionOnly, (*api).getDraft}, http.MethodPut: {sessionOnly, (*api).saveDraft}},
	publishRoute:   {http.MethodPost: {sessionOnly, (*api).publishDraft}},
	unpublishRoute: {http.MethodPost: {sessionOnly, (*api).unpublishDraft}},
}

// apiRoute maps a request path to its routes key.
func apiRoute(p string) (string, bool) {
	if _, ok := routes[p]; ok {
		return p, true
	}
	for _, prefix := range []string{tokensRoute + "/", accountsRoute + "/", viewsRoute + "/"} {
		if id, ok := strings.CutPrefix(p, prefix); ok && id != "" && !strings.Contains(id, "/") {
			return prefix + "{id}", true
		}
	}
	if rest, ok := strings.CutPrefix(p, "/api/v1/studio/"); ok {
		parts := strings.Split(rest, "/")
		switch {
		case len(parts) == 2 && parts[0] != "" && parts[1] == "drafts":
			return draftsRoute, true
		case len(parts) == 3 && parts[0] != "" && parts[1] == "drafts" && parts[2] != "":
			return draftRoute, true
		case len(parts) == 4 && parts[0] != "" && parts[1] == "drafts" && parts[2] != "" && parts[3] == "publish":
			return publishRoute, true
		case len(parts) == 4 && parts[0] != "" && parts[1] == "drafts" && parts[2] != "" && parts[3] == "unpublish":
			return unpublishRoute, true
		}
	}
	if rest, ok := strings.CutPrefix(p, "/api/v1/items/"); ok {
		switch collection, id, nested := strings.Cut(rest, "/"); {
		case collection == "":
		case !nested:
			return itemsRoute, true
		case id != "" && !strings.Contains(id, "/"):
			return itemRoute, true
		}
	}
	return "", false
}

const sessionCookie = "tsuzuri_session"

type exchange struct {
	w          http.ResponseWriter
	r          *http.Request
	meta       responseMeta
	p          identity.Principal
	id         string // {id} path segment
	collection string // {collection} path segment
}

func (x *exchange) reply(status int, data any) { writeREST(x.w, status, x.meta, data, nil) }

func (x *exchange) fail(status int, code, message string) {
	writeREST(x.w, status, x.meta, nil, &responseError{Code: code, Message: message})
}

func (x *exchange) invalid(fields map[string]string) {
	writeREST(x.w, http.StatusUnprocessableEntity, x.meta, nil, &responseError{"validation_failed", "Check the highlighted fields.", map[string]any{"fields": fields}})
}

func (x *exchange) page(limit int, next string, data any) {
	p := &pagination{Limit: limit}
	if next != "" {
		p.NextCursor, p.HasMore = &next, true
	}
	x.meta.Pagination = p
	x.reply(http.StatusOK, data)
}

// serveAPI authenticates exactly once, applies the credential gate and CSRF,
// then runs the operation. It reports the principal for request logging.
func (a *api) serveAPI(w http.ResponseWriter, r *http.Request, route string, meta responseMeta) (identity.Principal, bool) {
	x := &exchange{w: w, r: r, meta: meta}
	op, ok := routes[route][r.Method]
	if !ok {
		w.Header().Set("Allow", strings.Join(slices.Sorted(maps.Keys(routes[route])), ", "))
		x.fail(http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
		return x.p, false
	}
	cookie, bearer, sawCookie, ok := credentials(r)
	if !ok {
		a.unauthorized(x, sawCookie)
		return x.p, false
	}
	p, err := a.auth.Authenticate(r.Context(), cookie, bearer)
	if err != nil {
		if errors.Is(err, identity.ErrUnauthorized) {
			a.unauthorized(x, cookie != "")
		} else {
			a.failErr(x, err)
		}
		return x.p, false
	}
	x.p = p
	switch {
	case !op.access.permits(p) && p.Kind == identity.KindAnonymous:
		x.fail(http.StatusUnauthorized, "unauthorized", "Authentication required.")
	case !op.access.permits(p) || p.Kind == identity.KindToken && r.Method != http.MethodGet:
		x.fail(http.StatusForbidden, "forbidden", "Action not permitted.")
	case r.Method != http.MethodGet && op.access != signIn && !a.checkCSRF(r, p):
		x.fail(http.StatusForbidden, "csrf_failed", "Missing or invalid CSRF token.")
	default:
		if strings.HasSuffix(route, "/{id}") {
			x.id = path.Base(r.URL.Path)
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/items/"); ok {
			x.collection, _, _ = strings.Cut(rest, "/")
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/studio/"); ok {
			parts := strings.Split(rest, "/")
			if len(parts) >= 2 {
				x.collection = parts[0]
			}
			if len(parts) >= 3 {
				x.id = parts[2]
			}
		}
		op.serve(a, x)
	}
	return p, true
}

func (a *api) checkCSRF(r *http.Request, p identity.Principal) bool {
	v := r.Header.Values("X-CSRF-Token")
	return len(v) == 1 && v[0] != "" && a.auth.CheckCSRF(p, v[0])
}

// unauthorized also expires a rejected session cookie so a revoked or expired
// session cannot block the next sign-in.
func (a *api) unauthorized(x *exchange, clearCookie bool) {
	if clearCookie {
		setSessionCookie(x.w, "", -1)
	}
	x.fail(http.StatusUnauthorized, "unauthorized", "Authentication required.")
}

func setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

// failErr maps service errors without disclosing their text.
func (a *api) failErr(x *exchange, err error) {
	var limited identity.RateLimitedError
	var invalid identity.ValidationError
	switch {
	case errors.Is(err, identity.ErrUnauthorized):
		x.fail(http.StatusUnauthorized, "unauthorized", "Authentication required.")
	case errors.Is(err, identity.ErrForbidden):
		x.fail(http.StatusForbidden, "forbidden", "Action not permitted.")
	case errors.Is(err, identity.ErrNotFound):
		x.fail(http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, identity.ErrConflict):
		x.fail(http.StatusConflict, "conflict", "The request conflicts with the current state.")
	case errors.As(err, &limited):
		x.w.Header().Set("Retry-After", strconv.Itoa(max(1, int((limited.RetryAfter+time.Second-1)/time.Second))))
		x.fail(http.StatusTooManyRequests, "rate_limited", "Try again later.")
	case errors.As(err, &invalid):
		x.invalid(invalid.Fields)
	default:
		// Driver errors can quote submitted values (e.g. emails): log the type only.
		a.log.Error("identity operation failed", zap.String("request_id", x.meta.RequestID), zap.String("error_type", fmt.Sprintf("%T", err)))
		x.fail(http.StatusServiceUnavailable, "service_unavailable", "Service unavailable.")
	}
}

func (a *api) getOpenAPI(x *exchange) {
	schema, err := a.schema(x.r.Context(), x.p)
	if err != nil {
		x.fail(http.StatusServiceUnavailable, "schema_unavailable", "Schema unavailable.")
		return
	}
	doc, err := a.spec.build(x.p, schema)
	if err != nil {
		a.unavailable(x, "openapi", err, "service_unavailable", "Service unavailable.")
		return
	}
	x.w.Header().Set("Content-Type", "application/json")
	_, _ = x.w.Write(doc)
}

func (a *api) getSchema(x *exchange) {
	schema, err := a.schema(x.r.Context(), x.p)
	if err != nil {
		x.fail(http.StatusServiceUnavailable, "schema_unavailable", "Schema unavailable.")
		return
	}
	x.reply(http.StatusOK, schema)
}

type identityJSON struct {
	AccountID  string `json:"accountId"`
	Email      string `json:"email"`
	Role       string `json:"role"`
	Credential string `json:"credential"`
}

type sessionJSON struct {
	Identity  identityJSON `json:"identity"`
	CSRFToken string       `json:"csrfToken,omitempty"`
}

func identityOf(p identity.Principal) identityJSON {
	credential := "session"
	if p.Kind == identity.KindToken {
		credential = "read_token"
	}
	return identityJSON{p.AccountID, p.Email, string(p.Role), credential}
}

func (a *api) login(x *exchange) {
	if !sameOrigin(x.r, a.origin) {
		x.fail(http.StatusForbidden, "forbidden", "Cross-origin sign-in is not permitted.")
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeBody(x, &body, []string{"email", "password"}) {
		return
	}
	s, err := a.auth.Login(x.r.Context(), body.Email, body.Password)
	if errors.Is(err, identity.ErrUnauthorized) {
		x.fail(http.StatusUnauthorized, "unauthorized", "Invalid email or password.")
		return
	}
	if err != nil {
		a.failErr(x, err)
		return
	}
	setSessionCookie(x.w, s.Token, 43200)
	x.p = s.Principal
	x.reply(http.StatusOK, sessionJSON{identityOf(s.Principal), s.CSRFToken})
}

// sameOrigin requires the browser-supplied Origin to name this server exactly:
// the configured public origin (TLS-terminating proxy), else the request's own.
func sameOrigin(r *http.Request, configured string) bool {
	origin := r.Header.Values("Origin")
	if len(origin) != 1 {
		return false
	}
	if configured != "" {
		return origin[0] == configured
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return r.Host != "" && origin[0] == scheme+"://"+r.Host
}

func (a *api) getSession(x *exchange) {
	out := sessionJSON{Identity: identityOf(x.p)}
	if x.p.Kind == identity.KindSession {
		token, err := a.auth.CSRFToken(x.r.Context(), x.p)
		if err != nil {
			a.failErr(x, err)
			return
		}
		out.CSRFToken = token
	}
	x.reply(http.StatusOK, out)
}

func (a *api) logout(x *exchange) {
	if err := a.auth.Logout(x.r.Context(), x.p); err != nil {
		a.failErr(x, err)
		return
	}
	setSessionCookie(x.w, "", -1)
	x.reply(http.StatusOK, nil)
}

type tokenJSON struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Collections []string   `json:"collections"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   *time.Time `json:"expiresAt"`
}

func tokenOf(t identity.Token) tokenJSON {
	return tokenJSON{t.ID, t.Name, t.Collections, t.CreatedAt, t.ExpiresAt}
}

func (a *api) listTokens(x *exchange) {
	limit, cursor, _, ok := pageQuery(x)
	if !ok {
		return
	}
	tokens, next, err := a.auth.ListTokens(x.r.Context(), x.p, limit, cursor)
	if err != nil {
		a.failErr(x, err)
		return
	}
	out := make([]tokenJSON, len(tokens))
	for i, t := range tokens {
		out[i] = tokenOf(t)
	}
	x.page(limit, next, out)
}

func (a *api) createToken(x *exchange) {
	var body struct {
		Name        string   `json:"name"`
		Collections []string `json:"collections"`
		ExpiresAt   *string  `json:"expiresAt"`
	}
	if !decodeBody(x, &body, []string{"name"}, "collections", "expiresAt") {
		return
	}
	var expires *time.Time
	if body.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *body.ExpiresAt)
		if err != nil {
			x.invalid(map[string]string{"expiresAt": "Use an RFC 3339 timestamp."})
			return
		}
		expires = &t
	}
	token, secret, err := a.auth.CreateToken(x.r.Context(), x.p, body.Name, body.Collections, expires)
	if err != nil {
		a.failErr(x, err)
		return
	}
	x.reply(http.StatusOK, struct {
		Token  tokenJSON `json:"token"`
		Secret string    `json:"secret"`
	}{tokenOf(token), secret})
}

func (a *api) revokeToken(x *exchange) {
	if err := a.auth.RevokeToken(x.r.Context(), x.p, x.id); err != nil {
		a.failErr(x, err)
		return
	}
	x.reply(http.StatusOK, nil)
}

type accountJSON struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
}

func accountOf(v identity.Account) accountJSON {
	return accountJSON{v.ID, v.Email, string(v.Role), v.Disabled, v.CreatedAt}
}

func (a *api) listAccounts(x *exchange) {
	limit, cursor, _, ok := pageQuery(x)
	if !ok {
		return
	}
	accounts, next, err := a.auth.ListAccounts(x.r.Context(), x.p, limit, cursor)
	if err != nil {
		a.failErr(x, err)
		return
	}
	out := make([]accountJSON, len(accounts))
	for i, v := range accounts {
		out[i] = accountOf(v)
	}
	x.page(limit, next, out)
}

func validRole(r string) bool { return r == "editor" || r == "publisher" || r == "admin" }

func (a *api) createAccount(x *exchange) {
	var body struct {
		Email    string `json:"email"`
		Role     string `json:"role"`
		Password string `json:"password"`
	}
	if !decodeBody(x, &body, []string{"email", "role", "password"}) {
		return
	}
	if !validRole(body.Role) {
		x.invalid(map[string]string{"role": "Choose editor, publisher or admin."})
		return
	}
	account, err := a.auth.CreateAccount(x.r.Context(), x.p, body.Email, identity.Role(body.Role), body.Password)
	if err != nil {
		a.failErr(x, err)
		return
	}
	x.reply(http.StatusOK, accountOf(account))
}

func (a *api) updateAccount(x *exchange) {
	var body struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if !decodeBody(x, &body, nil) {
		return
	}
	if body.Role == nil && body.Disabled == nil {
		x.invalid(map[string]string{"body": "Provide role or disabled."})
		return
	}
	var role *identity.Role
	if body.Role != nil {
		if !validRole(*body.Role) {
			x.invalid(map[string]string{"role": "Choose editor, publisher or admin."})
			return
		}
		r := identity.Role(*body.Role)
		role = &r
	}
	account, err := a.auth.UpdateAccount(x.r.Context(), x.p, x.id, role, body.Disabled)
	if err != nil {
		a.failErr(x, err)
		return
	}
	x.reply(http.StatusOK, accountOf(account))
}

// schemaFor is the per-principal schema loader signature used by api.
type schemaFor func(context.Context, identity.Principal) (enrollment.Schema, error)
