//go:build integration

package auth_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

func TestMain(m *testing.M) { testpg.Main(m) }

var client = auth.Client{IP: netip.MustParseAddr("10.1.2.3"), UserAgent: "test"}

const pw = "correct horse battery staple"

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func service(t *testing.T) (*auth.Service, *clock, *pgxpool.Pool) {
	t.Helper()
	pool := testpg.DB(t)
	box, err := auth.NewBox(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Now()}
	return &auth.Service{DB: pool, Box: box, Now: c.now}, c, pool
}

func code(err error) string {
	var e *auth.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestBootstrapLoginLockout(t *testing.T) {
	ctx := context.Background()
	s, _, pool := service(t)
	id, err := s.Bootstrap(ctx, "Admin@Example.com ", pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bootstrap(ctx, "second@example.com", pw); code(err) != "already_bootstrapped" {
		t.Fatalf("second bootstrap: %v", err)
	}
	tok, err := s.Login(ctx, "admin@example.com", pw, "", auth.ModeJSON, client)
	if err != nil || tok.AccessToken == "" || tok.RefreshToken == "" || tok.User != id {
		t.Fatalf("login: %+v %v", tok, err)
	}
	p, err := s.Authenticate(ctx, tok.AccessToken, "", client)
	if err != nil || p.User != id {
		t.Fatalf("authenticate access token: %+v %v", p, err)
	}
	for _, c := range []struct{ email, pass string }{{"admin@example.com", "wrong password!!"}, {"nobody@example.com", pw}} {
		if _, err := s.Login(ctx, c.email, c.pass, "", auth.ModeJSON, client); code(err) != "invalid_credentials" {
			t.Fatalf("%s: %v", c.email, err)
		}
	}
	// Lockout: the configured number of failures suspends the user; after
	// that the right password doesn't work either, until unlocked.
	if _, err := pool.Exec(ctx, `UPDATE public.tsuzuri_auth_settings SET login_attempts = 3`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, _ = s.Login(ctx, "admin@example.com", "wrong password!!", "", auth.ModeJSON, client)
	}
	if _, err := s.Login(ctx, "admin@example.com", pw, "", auth.ModeJSON, client); code(err) != "invalid_credentials" {
		t.Fatalf("locked-out user signed in: %v", err)
	}
	if _, err := s.Authenticate(ctx, tok.AccessToken, "", client); code(err) != "invalid_token" {
		t.Fatalf("suspended user's access token still works: %v", err)
	}
	if err := s.Unlock(ctx, "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "admin@example.com", pw, "", auth.ModeJSON, client); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
}

func TestSessionsRefreshAndExpiry(t *testing.T) {
	ctx := context.Background()
	s, clk, _ := service(t)
	if _, err := s.Bootstrap(ctx, "a@example.com", pw); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.Login(ctx, "a@example.com", pw, "", auth.ModeJSON, client)
	next, err := s.Refresh(ctx, tok.RefreshToken, auth.ModeJSON, client)
	if err != nil || next.AccessToken == tok.AccessToken {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := s.Refresh(ctx, tok.RefreshToken, auth.ModeJSON, client); code(err) != "invalid_token" {
		t.Fatalf("a used refresh token must not work again: %v", err)
	}
	clk.add(16 * time.Minute)
	if _, err := s.Authenticate(ctx, next.AccessToken, "", client); code(err) != "token_expired" {
		t.Fatalf("expired access token: %v", err)
	}
	sess, _ := s.Login(ctx, "a@example.com", pw, "", auth.ModeSession, client)
	if sess.SessionToken == "" || sess.AccessToken != "" {
		t.Fatalf("session mode: %+v", sess)
	}
	if p, err := s.Authenticate(ctx, "", sess.SessionToken, client); err != nil || p.Via != "session" {
		t.Fatalf("session cookie: %v", err)
	}
	if err := s.Logout(ctx, sess.SessionToken); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, "", sess.SessionToken, client); code(err) != "invalid_token" {
		t.Fatalf("logged-out session still works: %v", err)
	}
	if p, err := s.Authenticate(ctx, "", "", client); p != nil || err != nil {
		t.Fatal("no credentials must be anonymous")
	}
	for _, bad := range []string{"garbage", "tsa_garbage", "tsz_short_x", "Bearer x"} {
		if _, err := s.Authenticate(ctx, bad, "", client); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestTwoFactor(t *testing.T) {
	ctx := context.Background()
	s, clk, pool := service(t)
	id, _ := s.Bootstrap(ctx, "a@example.com", pw)
	secret, url, err := s.GenerateTFA(ctx, id, "Tsuzuri")
	if err != nil || !strings.HasPrefix(url, "otpauth://totp/Tsuzuri:a@example.com?secret=") {
		t.Fatalf("generate: %s %v", url, err)
	}
	if err := s.EnableTFA(ctx, id, secret, "000000"); code(err) != "invalid_otp" {
		t.Fatalf("wrong code enabled 2FA: %v", err)
	}
	if err := s.EnableTFA(ctx, id, secret, auth.TOTPCode(secret, clk.t)); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	_ = pool.QueryRow(ctx, `SELECT tfa_secret FROM public.tsuzuri_users WHERE id = $1`, id).Scan(&stored)
	if strings.Contains(string(stored), secret) {
		t.Fatal("2FA secret stored in plain text")
	}
	if _, err := s.Login(ctx, "a@example.com", pw, "", auth.ModeJSON, client); code(err) != "otp_required" {
		t.Fatalf("login without code: %v", err)
	}
	if _, err := s.Login(ctx, "a@example.com", pw, "123456", auth.ModeJSON, client); code(err) != "invalid_otp" {
		t.Fatalf("login with wrong code: %v", err)
	}
	if _, err := s.Login(ctx, "a@example.com", pw, auth.TOTPCode(secret, clk.t), auth.ModeJSON, client); err != nil {
		t.Fatalf("login with code: %v", err)
	}
	// A policy enforcing 2FA blocks disabling it.
	if _, err := pool.Exec(ctx, `UPDATE public.tsuzuri_policies SET enforce_tfa = true`); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTFA(ctx, id, auth.TOTPCode(secret, clk.t)); code(err) != "forbidden" {
		t.Fatalf("disable under enforcement: %v", err)
	}
	// A user without 2FA under an enforcing policy is told to enroll.
	other, _ := s.CreateUser(ctx, pool, auth.NewUser{Email: "b@example.com", Password: pw})
	_, _ = pool.Exec(ctx, `UPDATE public.tsuzuri_users SET role = (SELECT role FROM public.tsuzuri_users WHERE id = $1) WHERE id = $2`, id, other)
	tok, err := s.Login(ctx, "b@example.com", pw, "", auth.ModeJSON, client)
	if err != nil || !tok.TFASetupRequired {
		t.Fatalf("enforced 2FA without enrollment: %+v %v", tok, err)
	}
}

func TestPersonalAccessTokens(t *testing.T) {
	ctx := context.Background()
	s, clk, pool := service(t)
	id, _ := s.Bootstrap(ctx, "a@example.com", pw)
	in7 := clk.t.Add(7 * 24 * time.Hour)
	info, secret, err := s.CreateToken(ctx, id, auth.TokenRequest{Name: "deploy", ExpiresAt: &in7, Surfaces: []string{"api", "mcp"}, ReadOnly: true, Collections: []string{"organizations"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "tsz_"+info.Prefix+"_") {
		t.Fatalf("token format: %s", secret)
	}
	var hash []byte
	_ = pool.QueryRow(ctx, `SELECT secret_hash FROM public.tsuzuri_tokens WHERE id = $1`, info.ID).Scan(&hash)
	if sum := sha256.Sum256([]byte(secret)); string(hash) == string(sum[:]) || strings.Contains(string(hash), secret) {
		t.Fatal("token secret must be stored only as a domain-separated hash")
	}
	p, err := s.Authenticate(ctx, secret, "", client)
	if err != nil || p.User != id || !p.ReadOnly || !p.Allows("mcp") || p.Allows("graphql") || len(p.Collections) != 1 {
		t.Fatalf("authenticate PAT: %+v %v", p, err)
	}
	list, _ := s.ListTokens(ctx, id)
	if len(list) != 1 || list[0].LastUsedAt == nil || list[0].LastUsedIP == nil || *list[0].LastUsedIP != "10.1.2.3" {
		t.Fatalf("last used not recorded: %+v", list)
	}
	if _, _, err := s.CreateToken(ctx, id, auth.TokenRequest{Name: "deploy"}); code(err) != "record_not_unique" {
		t.Fatalf("duplicate name: %v", err)
	}
	// Expiry policy.
	_, _ = pool.Exec(ctx, `UPDATE public.tsuzuri_auth_settings SET token_allow_no_expiry = false, token_max_days = 30`)
	if _, _, err := s.CreateToken(ctx, id, auth.TokenRequest{Name: "forever"}); code(err) != "invalid_payload" {
		t.Fatalf("no-expiry token allowed: %v", err)
	}
	in90 := clk.t.Add(90 * 24 * time.Hour)
	if _, _, err := s.CreateToken(ctx, id, auth.TokenRequest{Name: "long", ExpiresAt: &in90}); code(err) != "invalid_payload" {
		t.Fatalf("token over max lifetime allowed: %v", err)
	}
	// Regenerate: new secret, old one dead, same scopes.
	info2, secret2, err := s.RegenerateToken(ctx, id, info.ID, &in7)
	if err != nil || secret2 == secret || info2.Name != "deploy" || !info2.ReadOnly {
		t.Fatalf("regenerate: %+v %v", info2, err)
	}
	if _, err := s.Authenticate(ctx, secret, "", client); code(err) != "invalid_token" {
		t.Fatalf("old secret after regenerate: %v", err)
	}
	clk.add(8 * 24 * time.Hour)
	if _, err := s.Authenticate(ctx, secret2, "", client); code(err) != "token_expired" {
		t.Fatalf("expired PAT: %v", err)
	}
	clk.add(-8 * 24 * time.Hour)
	if n, err := s.RevokeToken(ctx, id, ""); err != nil || n != 1 {
		t.Fatalf("revoke all: %d %v", n, err)
	}
	if _, err := s.Authenticate(ctx, secret2, "", client); code(err) != "invalid_token" {
		t.Fatalf("revoked PAT: %v", err)
	}
	// Tampered secret with a valid prefix fails.
	bad := secret2[:len(secret2)-2] + "AA"
	if _, err := s.Authenticate(ctx, bad, "", client); code(err) != "invalid_token" {
		t.Fatalf("tampered PAT: %v", err)
	}
}

func TestServiceAccountsAndSignInGuard(t *testing.T) {
	ctx := context.Background()
	s, _, pool := service(t)
	svc, err := s.CreateUser(ctx, pool, auth.NewUser{Email: "photo-intake@example.com", Password: pw, Service: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "photo-intake@example.com", pw, "", auth.ModeJSON, client); code(err) != "invalid_credentials" {
		t.Fatalf("service account signed in: %v", err)
	}
	if _, secret, err := s.CreateToken(ctx, svc, auth.TokenRequest{Name: "upload"}); err != nil {
		t.Fatal(err)
	} else if p, err := s.Authenticate(ctx, secret, "", client); err != nil || p.User != svc {
		t.Fatalf("service token: %v", err)
	}
	// Turning off local sign-in with no provider is refused.
	if err := s.SetLocalEnabled(ctx, false); code(err) != "no_sign_in_method" {
		t.Fatalf("disabling the only sign-in method: %v", err)
	}
	idp := newIdP(t)
	if err := s.SaveProvider(ctx, auth.Provider{Key: "harbor", Label: "Harbor Commons Account", Enabled: true, IssuerURL: idp.URL, ClientID: "tsuzuri", ClientSecret: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLocalEnabled(ctx, false); err != nil {
		t.Fatalf("disable local with an SSO provider: %v", err)
	}
	if _, err := s.Login(ctx, "photo-intake@example.com", pw, "", auth.ModeJSON, client); code(err) != "local_login_disabled" {
		t.Fatalf("local login while disabled: %v", err)
	}
	if err := s.SaveProvider(ctx, auth.Provider{Key: "harbor", Label: "Harbor Commons Account", Enabled: false, IssuerURL: idp.URL, ClientID: "tsuzuri"}); code(err) != "no_sign_in_method" {
		t.Fatalf("disabling the last provider: %v", err)
	}
	providers, disableDefault, _ := s.SignInOptions(ctx)
	if !disableDefault || len(providers) != 1 || providers[0].Name != "harbor" {
		t.Fatalf("sign-in options: %+v %v", providers, disableDefault)
	}
	var stored []byte
	_ = pool.QueryRow(ctx, `SELECT client_secret FROM public.tsuzuri_auth_providers`).Scan(&stored)
	if strings.Contains(string(stored), "s3cret") {
		t.Fatal("client secret stored in plain text")
	}
	if err := s.EnableLocal(ctx); err != nil { // break-glass
		t.Fatal(err)
	}
	if _, disableDefault, _ := s.SignInOptions(ctx); disableDefault {
		t.Fatal("break-glass didn't re-enable local sign-in")
	}
}

func TestOIDC(t *testing.T) {
	ctx := context.Background()
	s, _, pool := service(t)
	idp := newIdP(t)
	var role string
	_ = pool.QueryRow(ctx, `INSERT INTO public.tsuzuri_roles (name) VALUES ('Store') RETURNING id`).Scan(&role)
	save := func(register bool) {
		if err := s.SaveProvider(ctx, auth.Provider{Key: "harbor", Label: "Harbor Commons Account", Enabled: true, IssuerURL: idp.URL,
			ClientID: "tsuzuri", ClientSecret: "s3cret", AllowPublicRegistration: register, RequireVerifiedEmail: true,
			RoleMapping: map[string]string{"store-managers": role}}); err != nil {
			t.Fatal(err)
		}
	}
	save(false)
	signIn := func(claims map[string]any) (*auth.Tokens, error) {
		idp.next(claims)
		loc, err := s.BeginOIDC(ctx, "harbor", "https://studio.example/auth/login/harbor/callback", "/admin", auth.ModeSession)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(loc)
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" {
			t.Fatalf("authorization URL lacks PKCE or nonce: %s", loc)
		}
		idp.setNonce(q.Get("nonce"), q.Get("code_challenge"))
		tok, dest, err := s.CompleteOIDC(ctx, "harbor", "https://studio.example/auth/login/harbor/callback", q.Get("state"), "code-1", client)
		if err == nil && dest != "/admin" {
			t.Fatalf("redirect = %q", dest)
		}
		if err == nil {
			// Replaying the same state must fail.
			if _, _, err2 := s.CompleteOIDC(ctx, "harbor", "https://studio.example/auth/login/harbor/callback", q.Get("state"), "code-1", client); code(err2) != "invalid_state" {
				t.Fatalf("state replay: %v", err2)
			}
		}
		return tok, err
	}
	alice := map[string]any{"sub": "u-1", "email": "Alice@Example.com", "email_verified": true, "given_name": "Alice", "groups": []any{"store-managers"}}
	if _, err := signIn(alice); code(err) != "invalid_credentials" {
		t.Fatalf("unknown user without registration: %v", err)
	}
	save(true)
	tok, err := signIn(alice)
	if err != nil || tok.SessionToken == "" {
		t.Fatalf("registration sign-in: %v", err)
	}
	var email, gotRole, provider string
	_ = pool.QueryRow(ctx, `SELECT email, role, provider FROM public.tsuzuri_users WHERE external_identifier = 'u-1'`).Scan(&email, &gotRole, &provider)
	if email != "alice@example.com" || gotRole != role || provider != "harbor" {
		t.Fatalf("registered user: %s %s %s", email, gotRole, provider)
	}
	if _, err := signIn(alice); err != nil {
		t.Fatalf("returning user: %v", err)
	}
	if _, err := signIn(map[string]any{"sub": "u-2", "email": "b@example.com", "email_verified": false}); code(err) != "invalid_credentials" {
		t.Fatalf("unverified email accepted: %v", err)
	}
	idp.badNonce = true
	if _, err := signIn(map[string]any{"sub": "u-1"}); code(err) != "invalid_credentials" {
		t.Fatalf("wrong nonce accepted: %v", err)
	}
	idp.badNonce = false
	idp.wrongAudience = true
	if _, err := signIn(map[string]any{"sub": "u-1"}); code(err) != "invalid_credentials" {
		t.Fatalf("wrong audience accepted: %v", err)
	}
}

// ---------------------------------------------------------------- fake identity provider

type idp struct {
	*httptest.Server
	key                     *rsa.PrivateKey
	mu                      sync.Mutex
	claims                  map[string]any
	nonce, challenge        string
	badNonce, wrongAudience bool
}

func newIdP(t *testing.T) *idp {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := &idp{key: key}
	mux := http.NewServeMux()
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p.mu.Lock()
		defer p.mu.Unlock()
		// PKCE: the verifier must hash to the challenge sent earlier.
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != p.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		user, pass, _ := r.BasicAuth()
		if user != "tsuzuri" || pass != "s3cret" {
			http.Error(w, `{"error":"invalid_client"}`, 401)
			return
		}
		claims := map[string]any{"iss": p.URL, "aud": "tsuzuri", "exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": p.nonce}
		if p.badNonce {
			claims["nonce"] = "other"
		}
		if p.wrongAudience {
			claims["aud"] = "someone-else"
		}
		for k, v := range p.claims {
			claims[k] = v
		}
		signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithHeader("kid", "k1"))
		raw, _ := jwt.Signed(signer).Claims(claims).Serialize()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 300, "id_token": raw})
	})
	return p
}

func (p *idp) next(claims map[string]any) { p.mu.Lock(); p.claims = claims; p.mu.Unlock() }
func (p *idp) setNonce(n, c string)       { p.mu.Lock(); p.nonce, p.challenge = n, c; p.mu.Unlock() }
