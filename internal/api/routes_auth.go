package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-fuego/fuego"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/query"
)

const maxBody = 1 << 20

// readJSON decodes a JSON object body, keeping numbers exact.
func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return &Error{Status: 400, Code: "invalid_payload", Message: "The request body must be valid JSON."}
	}
	return nil
}

func (a *App) std(method, path string, h http.HandlerFunc, opts ...fuego.RouteOption) {
	full := BasePath + path
	wrapped := a.withCaller(h).ServeHTTP
	switch method {
	case http.MethodGet:
		fuego.GetStd(a.server.F, full, wrapped, opts...)
	case http.MethodPost:
		fuego.PostStd(a.server.F, full, wrapped, opts...)
	case http.MethodPatch:
		fuego.PatchStd(a.server.F, full, wrapped, opts...)
	case http.MethodDelete:
		fuego.DeleteStd(a.server.F, full, wrapped, opts...)
	}
}

func callerOf(r *http.Request) *Caller { return r.Context().Value(callerKey{}).(*Caller) }

func requireUser(w http.ResponseWriter, r *http.Request) (*Caller, bool) {
	c := callerOf(r)
	if c.Principal == nil {
		writeError(w, r, &Error{Status: 401, Code: "unauthorized", Message: "Sign in first."})
		return nil, false
	}
	return c, true
}

func fail(w http.ResponseWriter, r *http.Request, err error) { writeError(w, r, toError(err)) }

func (a *App) authRoutes() {
	sum := fuego.OptionSummary
	a.std("GET", "/auth", func(w http.ResponseWriter, r *http.Request) {
		providers, disableDefault, err := a.Auth.SignInOptions(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"providers": providers, "disableDefault": disableDefault})
	}, sum("List sign-in options"), fuego.OptionTags("Auth"))

	a.std("POST", "/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email    string    `json:"email"`
			Password string    `json:"password"`
			OTP      string    `json:"otp"`
			Mode     auth.Mode `json:"mode"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		if in.Mode == "" {
			in.Mode = auth.ModeJSON
		}
		if in.Mode != auth.ModeJSON && in.Mode != auth.ModeCookie && in.Mode != auth.ModeSession {
			fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "mode must be json, cookie or session"})
			return
		}
		if in.Mode != auth.ModeJSON && !a.sameOrigin(r) {
			fail(w, r, &Error{Status: 403, Code: "csrf", Message: "Cookie sign-in must come from this site."})
			return
		}
		t, err := a.Auth.Login(r.Context(), in.Email, in.Password, in.OTP, in.Mode, client(r))
		if err != nil {
			fail(w, r, err)
			return
		}
		a.setTokens(w, t, in.Mode)
		WriteOK(w, r, 200, t)
	}, sum("Sign in with email and password"), fuego.OptionTags("Auth"))

	a.std("POST", "/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RefreshToken string    `json:"refresh_token"`
			Mode         auth.Mode `json:"mode"`
		}
		_ = readJSON(r, &in)
		if in.RefreshToken == "" {
			if ck, err := r.Cookie(RefreshCookie); err == nil {
				in.RefreshToken = ck.Value
				if in.Mode == "" {
					in.Mode = auth.ModeCookie
				}
			}
		}
		if in.Mode == "" {
			in.Mode = auth.ModeJSON
		}
		t, err := a.Auth.Refresh(r.Context(), in.RefreshToken, in.Mode, client(r))
		if err != nil {
			fail(w, r, err)
			return
		}
		a.setTokens(w, t, in.Mode)
		WriteOK(w, r, 200, t)
	}, sum("Exchange a refresh token"), fuego.OptionTags("Auth"))

	a.std("POST", "/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = readJSON(r, &in)
		for _, name := range []string{SessionCookie, RefreshCookie} {
			if ck, err := r.Cookie(name); err == nil && in.RefreshToken == "" {
				in.RefreshToken = ck.Value
			}
			http.SetCookie(w, a.cookie(name, "", -1))
		}
		if in.RefreshToken != "" {
			_ = a.Auth.Logout(r.Context(), in.RefreshToken)
		}
		WriteOK(w, r, 200, nil)
	}, sum("Sign out"), fuego.OptionTags("Auth"))

	a.std("GET", "/auth/login/{provider}", func(w http.ResponseWriter, r *http.Request) {
		redirect := r.URL.Query().Get("redirect")
		if redirect != "" && !strings.HasPrefix(redirect, "/") || strings.HasPrefix(redirect, "//") {
			fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "redirect must be a path on this site"})
			return
		}
		loc, err := a.Auth.BeginOIDC(r.Context(), r.PathValue("provider"), a.callbackURL(r), redirect, auth.ModeSession)
		if err != nil {
			fail(w, r, err)
			return
		}
		http.Redirect(w, r, loc, http.StatusFound)
	}, sum("Start single sign-on"), fuego.OptionTags("Auth"))

	a.std("GET", "/auth/login/{provider}/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			http.Redirect(w, r, "/admin/login?error="+url.QueryEscape(e), http.StatusFound)
			return
		}
		t, dest, err := a.Auth.CompleteOIDC(r.Context(), r.PathValue("provider"), a.callbackURL(r), q.Get("state"), q.Get("code"), client(r))
		if err != nil {
			http.Redirect(w, r, "/admin/login?error="+url.QueryEscape(toError(err).Code), http.StatusFound)
			return
		}
		a.setTokens(w, t, auth.ModeSession)
		if dest == "" {
			dest = "/admin"
		}
		http.Redirect(w, r, dest, http.StatusFound)
	}, sum("Finish single sign-on"), fuego.OptionTags("Auth"))
}

func client(r *http.Request) auth.Client {
	return auth.Client{IP: clientIP(r), UserAgent: r.UserAgent()}
}

func (a *App) callbackURL(r *http.Request) string {
	origin := a.Origin
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	return origin + BasePath + "/auth/login/" + r.PathValue("provider") + "/callback"
}

func (a *App) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: a.Secure, SameSite: http.SameSiteLaxMode}
}

func (a *App) setTokens(w http.ResponseWriter, t *auth.Tokens, mode auth.Mode) {
	if t.SessionToken == "" {
		return
	}
	age := int(time.Until(t.SessionUntil).Seconds())
	name := SessionCookie
	if mode == auth.ModeCookie {
		name = RefreshCookie
	}
	http.SetCookie(w, a.cookie(name, t.SessionToken, age))
}

// ---------------------------------------------------------------- the current user

// meFields are the profile columns /users/me reads and writes. Credentials,
// 2FA secrets and lockout counters are never exposed.
var meFields = []string{"id", "email", "first_name", "last_name", "title", "description", "location", "tags", "avatar",
	"language", "text_direction", "appearance", "theme_light", "theme_dark", "theme_light_overrides", "theme_dark_overrides",
	"email_notifications", "provider", "role", "status", "last_access", "last_page"}

var meWritable = map[string]bool{"first_name": true, "last_name": true, "title": true, "description": true, "location": true,
	"tags": true, "avatar": true, "language": true, "text_direction": true, "appearance": true, "theme_light": true,
	"theme_dark": true, "theme_light_overrides": true, "theme_dark_overrides": true, "email_notifications": true, "last_page": true}

func (a *App) meRoutes() {
	sum, tag := fuego.OptionSummary, fuego.OptionTags("Users")
	a.std("GET", "/users/me", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		me, err := a.me(r, c)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, me)
	}, sum("Read the current user"), tag)

	a.std("PATCH", "/users/me", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var in map[string]any
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		var sets []string
		var args []any
		args = append(args, c.User())
		for k, v := range in {
			if !meWritable[k] {
				fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "field " + k + " can't be changed here", Details: map[string]any{"field": k}})
				return
			}
			if m, isObj := v.(map[string]any); isObj || k == "tags" {
				b, _ := json.Marshal(v)
				_ = m
				v = string(b)
			} else if n, isNum := v.(json.Number); isNum {
				v = n.String()
			}
			args = append(args, v)
			sets = append(sets, quoteIdent(k)+" = $"+itoa(len(args))+castMe(k))
		}
		if len(sets) > 0 {
			if _, err := a.DB.Exec(r.Context(), "UPDATE public.tsuzuri_users SET "+strings.Join(sets, ", ")+" WHERE id = $1", args...); err != nil {
				fail(w, r, err)
				return
			}
		}
		me, err := a.me(r, c)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, me)
	}, sum("Update the current user's profile"), tag)

	a.std("POST", "/users/me/tfa/generate", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var issuer string
		if err := a.DB.QueryRow(r.Context(), `SELECT project_name FROM public.tsuzuri_settings`).Scan(&issuer); err != nil {
			fail(w, r, err)
			return
		}
		secret, url, err := a.Auth.GenerateTFA(r.Context(), c.User(), issuer)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"secret": secret, "otpauth_url": url})
	}, sum("Start two-factor enrollment"), tag)

	a.std("POST", "/users/me/tfa/enable", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var in struct{ Secret, OTP string }
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		if err := a.Auth.EnableTFA(r.Context(), c.User(), in.Secret, in.OTP); err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, nil)
	}, sum("Confirm two-factor enrollment"), tag)

	a.std("POST", "/users/me/tfa/disable", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var in struct{ OTP string }
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		if err := a.Auth.DisableTFA(r.Context(), c.User(), in.OTP); err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, nil)
	}, sum("Turn off two-factor"), tag)

	ttag := fuego.OptionTags("Tokens")
	a.std("GET", "/users/me/tokens", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		list, err := a.Auth.ListTokens(r.Context(), c.User())
		if err != nil {
			fail(w, r, err)
			return
		}
		out := make([]any, len(list))
		for i := range list {
			out[i] = list[i]
		}
		WritePage(w, r, out, Pagination{Limit: len(out)})
	}, sum("List my personal access tokens"), ttag)

	a.std("POST", "/users/me/tokens", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		if c.Principal.Via == "personal_token" {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "Personal access tokens can't create tokens."})
			return
		}
		var in auth.TokenRequest
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		info, secret, err := a.Auth.CreateToken(r.Context(), c.User(), in)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"token": info, "secret": secret})
	}, sum("Create a personal access token (the secret is shown once)"), ttag)

	a.std("POST", "/users/me/tokens/{id}/regenerate", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		var in struct {
			ExpiresAt *time.Time `json:"expires_at"`
		}
		_ = readJSON(r, &in)
		info, secret, err := a.Auth.RegenerateToken(r.Context(), c.User(), r.PathValue("id"), in.ExpiresAt)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"token": info, "secret": secret})
	}, sum("Regenerate a token's secret"), ttag)

	a.std("DELETE", "/users/me/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := requireUser(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if id == "all" {
			id = ""
		}
		n, err := a.Auth.RevokeToken(r.Context(), c.User(), id)
		if err != nil {
			fail(w, r, err)
			return
		}
		if n == 0 && id != "" {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "token not found"})
			return
		}
		WriteOK(w, r, 200, map[string]any{"revoked": n})
	}, sum("Revoke a token (id \"all\" revokes every token)"), ttag)
}

// me reads the current user like GET /users/{id}: the requested fields,
// within the caller's permissions. Callers who can't read their own user
// (API-only policies) get just their id, as in the reference CMS.
func (a *App) me(r *http.Request, c *Caller) (any, error) {
	e, err := a.Engine(r.Context())
	if err != nil {
		return nil, err
	}
	q, err := query.Parse(r.URL.Query(), query.DefaultLimits)
	if err != nil {
		return nil, err
	}
	res, err := e.One(r.Context(), a.DB, "tsuzuri_users", c.User(), q, c.Perms)
	var qe *query.Error
	if errors.As(err, &qe) && (qe.Status == 403 || qe.Status == 404) {
		return map[string]any{"id": c.User()}, nil
	}
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

func castMe(field string) string {
	switch field {
	case "tags", "theme_light_overrides", "theme_dark_overrides":
		return "::jsonb"
	case "email_notifications":
		return "::boolean"
	case "avatar":
		return "::uuid"
	}
	return "::text"
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}
