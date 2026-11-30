package api

// OAuth 2.1 for MCP clients (PRD MCP-4, the MCP authorization spec):
// protected-resource and authorization-server metadata, dynamic client
// registration for public clients, the authorization code flow with PKCE
// (S256 only) and a consent page in the studio. Each grant becomes a
// personal access token with only the mcp surface, so it shows in the
// user's Tokens tab with its expiry and can be revoked there.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-fuego/fuego"

	"tsuzuri/internal/auth"
)

const oauthTokenLifetime = 30 * 24 * time.Hour

func writeOAuth(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthFail(w http.ResponseWriter, status int, code, desc string) {
	writeOAuth(w, status, map[string]string{"error": code, "error_description": desc})
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// validRedirect accepts https URLs, http on loopback (native and CLI
// clients) and private-use schemes (desktop apps), never fragments.
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Scheme == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	case "javascript", "data", "file", "vbscript":
		return false
	}
	return strings.Contains(u.Scheme, ".") || len(u.Scheme) > 2 // e.g. com.example.app:/cb, cursor://
}

func (a *App) oauthRoutes() {
	hide := fuego.OptionHide()
	// Metadata lives at the root, where clients look for it.
	resource := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			writeOAuth(w, 204, nil)
			return
		}
		writeOAuth(w, 200, map[string]any{"resource": a.Origin + BasePath + "/mcp", "authorization_servers": []string{a.Origin},
			"scopes_supported": []string{"mcp"}, "bearer_methods_supported": []string{"header"}, "resource_name": "Tsuzuri"})
	}
	server := func(w http.ResponseWriter, r *http.Request) {
		writeOAuth(w, 200, map[string]any{
			"issuer": a.Origin, "authorization_endpoint": a.Origin + BasePath + "/oauth/authorize", "token_endpoint": a.Origin + BasePath + "/oauth/token",
			"registration_endpoint": a.Origin + BasePath + "/oauth/register", "response_types_supported": []string{"code"},
			"grant_types_supported": []string{"authorization_code"}, "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": []string{"mcp"},
		})
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource" + BasePath + "/mcp"} {
		fuego.GetStd(a.server.F, p, resource, hide)
	}
	for _, p := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		fuego.GetStd(a.server.F, p, server, hide)
	}

	// Dynamic client registration (RFC 7591), public clients only.
	fuego.PostStd(a.server.F, BasePath+"/oauth/register", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			oauthFail(w, 400, "invalid_client_metadata", "The body must be JSON client metadata.")
			return
		}
		if !a.mcpSettings(r.Context()).Enabled {
			oauthFail(w, 400, "invalid_client_metadata", "MCP is switched off for this project.")
			return
		}
		if in.AuthMethod != "" && in.AuthMethod != "none" {
			oauthFail(w, 400, "invalid_client_metadata", "Only public clients (token_endpoint_auth_method none) are supported.")
			return
		}
		if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
			oauthFail(w, 400, "invalid_redirect_uri", "Give 1 to 10 redirect_uris.")
			return
		}
		for _, u := range in.RedirectURIs {
			if !validRedirect(u) {
				oauthFail(w, 400, "invalid_redirect_uri", "Redirect URIs must be https, http on localhost, or an app scheme: "+u)
				return
			}
		}
		name := strings.TrimSpace(in.ClientName)
		if name == "" {
			name = "MCP client"
		}
		if len(name) > 100 {
			name = name[:100]
		}
		id := "mcp_" + randomToken()[:24]
		if _, err := a.DB.Exec(r.Context(), `INSERT INTO public.tsuzuri_oauth_clients (client_id, client_name, redirect_uris) VALUES ($1, $2, $3)`,
			id, name, in.RedirectURIs); err != nil {
			oauthFail(w, 500, "server_error", "Couldn't register the client.")
			return
		}
		writeOAuth(w, 201, map[string]any{"client_id": id, "client_name": name, "redirect_uris": in.RedirectURIs, "token_endpoint_auth_method": "none",
			"grant_types": []string{"authorization_code"}, "response_types": []string{"code"}, "client_id_issued_at": time.Now().Unix()})
	}, hide)

	// Authorization: check the request, then hand over to the studio's
	// consent page (the user signs in there if needed).
	fuego.GetStd(a.server.F, BasePath+"/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		name, err := a.oauthClient(r.Context(), q.Get("client_id"), q.Get("redirect_uri"))
		if err != "" {
			// Never redirect to an unverified URI.
			http.Error(w, err, http.StatusBadRequest)
			return
		}
		_ = name
		fail := func(code, desc string) {
			u, _ := url.Parse(q.Get("redirect_uri"))
			v := u.Query()
			v.Set("error", code)
			v.Set("error_description", desc)
			if s := q.Get("state"); s != "" {
				v.Set("state", s)
			}
			u.RawQuery = v.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
		}
		if q.Get("response_type") != "code" {
			fail("unsupported_response_type", "Only the code flow is supported.")
			return
		}
		if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
			fail("invalid_request", "PKCE with S256 is required.")
			return
		}
		http.Redirect(w, r, "/admin/oauth?"+q.Encode(), http.StatusFound)
	}, hide)

	// The consent page asks who is asking.
	a.std("GET", "/oauth/client", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		name, err := a.oauthClient(r.Context(), q.Get("client_id"), q.Get("redirect_uri"))
		if err != "" {
			fail(w, r, BadRequest("invalid_client", err, nil))
			return
		}
		u, _ := url.Parse(q.Get("redirect_uri"))
		WriteOK(w, r, 200, map[string]any{"client_name": name, "redirect_host": u.Host + u.Path})
	}, hide)

	// Consent: approve or deny as the signed-in user (session + CSRF).
	a.std("POST", "/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		if c.Principal == nil {
			fail(w, r, &Error{Status: 401, Code: "unauthorized", Message: "Sign in to continue."})
			return
		}
		var in struct {
			ClientID      string `json:"client_id"`
			RedirectURI   string `json:"redirect_uri"`
			State         string `json:"state"`
			CodeChallenge string `json:"code_challenge"`
			Approve       bool   `json:"approve"`
			ReadOnly      bool   `json:"read_only"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		if _, err := a.oauthClient(r.Context(), in.ClientID, in.RedirectURI); err != "" {
			fail(w, r, BadRequest("invalid_client", err, nil))
			return
		}
		u, _ := url.Parse(in.RedirectURI)
		v := u.Query()
		if in.State != "" {
			v.Set("state", in.State)
		}
		if !in.Approve {
			v.Set("error", "access_denied")
			u.RawQuery = v.Encode()
			WriteOK(w, r, 200, map[string]any{"redirect": u.String()})
			return
		}
		if !a.mcpSettings(r.Context()).Enabled {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "MCP is switched off for this project."})
			return
		}
		if in.CodeChallenge == "" {
			fail(w, r, BadRequest("invalid_request", "PKCE is required.", nil))
			return
		}
		code := randomToken()
		if _, err := a.DB.Exec(r.Context(), `INSERT INTO public.tsuzuri_oauth_codes (code_hash, client_id, "user", redirect_uri, code_challenge, read_only, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, now() + interval '2 minutes')`, hashToken(code), in.ClientID, c.User(), in.RedirectURI, in.CodeChallenge, in.ReadOnly); err != nil {
			fail(w, r, err)
			return
		}
		v.Set("code", code)
		u.RawQuery = v.Encode()
		WriteOK(w, r, 200, map[string]any{"redirect": u.String()})
	}, hide)

	// Token endpoint: the code (once, within 2 minutes, with its PKCE
	// verifier) becomes an MCP-only personal access token.
	fuego.PostStd(a.server.F, BasePath+"/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			oauthFail(w, 400, "invalid_request", "Send a form body.")
			return
		}
		f := r.PostForm
		if f.Get("grant_type") != "authorization_code" {
			oauthFail(w, 400, "unsupported_grant_type", "Only authorization_code is supported.")
			return
		}
		var clientID, user, redirect, challenge, clientName string
		var readOnly bool
		err := a.DB.QueryRow(r.Context(), `UPDATE public.tsuzuri_oauth_codes o SET used_at = now()
			FROM public.tsuzuri_oauth_clients c
			WHERE o.code_hash = $1 AND o.used_at IS NULL AND o.expires_at > now() AND c.client_id = o.client_id
			RETURNING o.client_id, o."user"::text, o.redirect_uri, o.code_challenge, o.read_only, c.client_name`,
			hashToken(f.Get("code"))).Scan(&clientID, &user, &redirect, &challenge, &readOnly, &clientName)
		if err != nil {
			oauthFail(w, 400, "invalid_grant", "The code is invalid, expired or already used.")
			return
		}
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if f.Get("client_id") != clientID || f.Get("redirect_uri") != redirect || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			oauthFail(w, 400, "invalid_grant", "The client, redirect URI or code verifier doesn't match.")
			return
		}
		expires := time.Now().Add(oauthTokenLifetime)
		name := "MCP · " + clientName + " · " + time.Now().UTC().Format("2006-01-02 15:04:05")
		if len(name) > 100 {
			name = name[:100]
		}
		info, secret, err := a.Auth.CreateToken(r.Context(), user, auth.TokenRequest{Name: name, Surfaces: []string{"mcp"}, ReadOnly: readOnly, ExpiresAt: &expires})
		if err != nil {
			oauthFail(w, 400, "invalid_grant", "Couldn't issue a token: "+toError(err).Message)
			return
		}
		scope := "mcp"
		if readOnly {
			scope = "mcp:read"
		}
		writeOAuth(w, 200, map[string]any{"access_token": secret, "token_type": "Bearer", "expires_in": int(time.Until(*info.ExpiresAt).Seconds()), "scope": scope})
	}, hide)
}

// oauthClient checks a registered client and an exact redirect URI.
func (a *App) oauthClient(ctx context.Context, clientID, redirect string) (string, string) {
	var name string
	var uris []string
	if err := a.DB.QueryRow(ctx, `SELECT client_name, redirect_uris FROM public.tsuzuri_oauth_clients WHERE client_id = $1`, clientID).Scan(&name, &uris); err != nil {
		return "", "Unknown client."
	}
	if !slices.Contains(uris, redirect) {
		return "", "The redirect URI isn't registered for this client."
	}
	return name, ""
}
