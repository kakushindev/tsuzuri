package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
)

// Provider is an OIDC sign-in provider (AUTH-2). ClientSecret is write-only:
// it's never returned by Providers.
type Provider struct {
	Key                     string            `json:"key"`
	Label                   string            `json:"label"`
	Icon                    *string           `json:"icon"`
	Enabled                 bool              `json:"enabled"`
	IssuerURL               string            `json:"issuer_url"`
	ClientID                string            `json:"client_id"`
	ClientSecret            string            `json:"client_secret,omitempty"`
	Scopes                  []string          `json:"scopes"`
	IdentifierKey           string            `json:"identifier_key"`
	AllowPublicRegistration bool              `json:"allow_public_registration"`
	DefaultRole             *string           `json:"default_role"`
	RoleMapping             map[string]string `json:"role_mapping"` // claim value → role id
	RequireVerifiedEmail    bool              `json:"require_verified_email"`
}

// SaveProvider creates or updates a provider. An empty ClientSecret keeps
// the stored one. Disabling is refused if it leaves no sign-in method.
func (s *Service) SaveProvider(ctx context.Context, p Provider) error {
	if len(p.Scopes) == 0 {
		p.Scopes = []string{"openid", "profile", "email"}
	}
	if !slices.Contains(p.Scopes, "openid") {
		return invalid("scopes must include openid")
	}
	if p.IdentifierKey == "" {
		p.IdentifierKey = "sub"
	}
	var secret []byte
	if p.ClientSecret != "" {
		secret = s.Box.Seal([]byte(p.ClientSecret))
	}
	mapping, _ := json.Marshal(p.RoleMapping)
	if p.RoleMapping == nil {
		mapping = nil
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO public.tsuzuri_auth_providers
			(key, label, icon, enabled, issuer_url, client_id, client_secret, scopes, identifier_key,
			 allow_public_registration, default_role, role_mapping, require_verified_email)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
			ON CONFLICT (key) DO UPDATE SET label = EXCLUDED.label, icon = EXCLUDED.icon, enabled = EXCLUDED.enabled,
			  issuer_url = EXCLUDED.issuer_url, client_id = EXCLUDED.client_id,
			  client_secret = coalesce(EXCLUDED.client_secret, tsuzuri_auth_providers.client_secret),
			  scopes = EXCLUDED.scopes, identifier_key = EXCLUDED.identifier_key,
			  allow_public_registration = EXCLUDED.allow_public_registration, default_role = EXCLUDED.default_role,
			  role_mapping = EXCLUDED.role_mapping, require_verified_email = EXCLUDED.require_verified_email`,
			p.Key, p.Label, p.Icon, p.Enabled, p.IssuerURL, p.ClientID, secret, p.Scopes, p.IdentifierKey,
			p.AllowPublicRegistration, p.DefaultRole, mapping, p.RequireVerifiedEmail)
		if err != nil {
			return err
		}
		return signInGuard(ctx, tx)
	})
}

// PublicProvider is what GET /auth shows unauthenticated callers.
type PublicProvider struct {
	Name   string  `json:"name"`
	Label  string  `json:"label"`
	Icon   *string `json:"icon"`
	Driver string  `json:"driver"`
}

// SignInOptions lists enabled providers and whether local login is off
// (the reference `disableDefault`).
func (s *Service) SignInOptions(ctx context.Context) ([]PublicProvider, bool, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, false, err
	}
	rows, err := s.DB.Query(ctx, `SELECT key, label, icon, driver FROM public.tsuzuri_auth_providers WHERE enabled ORDER BY sort NULLS LAST, key`)
	if err != nil {
		return nil, false, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (PublicProvider, error) {
		var p PublicProvider
		return p, r.Scan(&p.Name, &p.Label, &p.Icon, &p.Driver)
	})
	return list, !st.LocalEnabled, err
}

func (s *Service) provider(ctx context.Context, key string) (*Provider, *oidc.Provider, *oauth2.Config, error) {
	p := &Provider{Key: key}
	var secret, mapping []byte
	err := s.DB.QueryRow(ctx, `SELECT label, enabled, issuer_url, client_id, client_secret, scopes, identifier_key,
		allow_public_registration, default_role, role_mapping, require_verified_email
		FROM public.tsuzuri_auth_providers WHERE key = $1`, key).Scan(&p.Label, &p.Enabled, &p.IssuerURL, &p.ClientID, &secret,
		&p.Scopes, &p.IdentifierKey, &p.AllowPublicRegistration, &p.DefaultRole, &mapping, &p.RequireVerifiedEmail)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !p.Enabled) {
		return nil, nil, nil, &Error{404, "not_found", "unknown or disabled sign-in provider"}
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if len(mapping) > 0 {
		_ = json.Unmarshal(mapping, &p.RoleMapping)
	}
	if len(secret) > 0 {
		plain, err := s.Box.Open(secret)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("decrypt client secret: %w", err)
		}
		p.ClientSecret = string(plain)
	}
	discover, err := oidc.NewProvider(oidc.ClientContext(ctx, s.httpClient()), p.IssuerURL)
	if err != nil {
		return nil, nil, nil, &Error{502, "provider_unavailable", "the sign-in provider can't be reached"}
	}
	conf := &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, Endpoint: discover.Endpoint(), Scopes: p.Scopes}
	return p, discover, conf, nil
}

// HTTPClient is used for provider discovery and token exchange.
var HTTPClient = &http.Client{Timeout: 10 * time.Second}

func (s *Service) httpClient() *http.Client { return HTTPClient }

// BeginOIDC starts a sign-in: it stores state, nonce and PKCE verifier for
// ten minutes and returns the provider's authorization URL.
func (s *Service) BeginOIDC(ctx context.Context, key, callbackURL, redirect string, mode Mode) (string, error) {
	_, _, conf, err := s.provider(ctx, key)
	if err != nil {
		return "", err
	}
	conf.RedirectURL = callbackURL
	state, nonce, verifier := b64.EncodeToString(newSecret()), b64.EncodeToString(newSecret()), oauth2.GenerateVerifier()
	stateRaw, _ := b64.DecodeString(state)
	if _, err := s.DB.Exec(ctx, `INSERT INTO public.tsuzuri_oidc_states (state_hash, provider, nonce, verifier, redirect, mode, expires_at)
		VALUES ($1, $2, $3, $4, nullif($5, ''), $6, $7)`, domainHash(kindSession, stateRaw), key, nonce, verifier, redirect, string(mode), s.now().Add(10*time.Minute)); err != nil {
		return "", err
	}
	return conf.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

// CompleteOIDC finishes a sign-in: it consumes the state (so replays fail),
// exchanges the code with PKCE, verifies the ID token (issuer, audience,
// expiry, nonce), maps it to a user and issues a session.
func (s *Service) CompleteOIDC(ctx context.Context, key, callbackURL, state, code string, c Client) (*Tokens, string, error) {
	stateRaw, err := b64.DecodeString(state)
	if err != nil || len(stateRaw) != 32 {
		return nil, "", ErrInvalidToken
	}
	var nonce, verifier, mode string
	var redirect *string
	err = s.DB.QueryRow(ctx, `DELETE FROM public.tsuzuri_oidc_states WHERE state_hash = $1 AND provider = $2 AND expires_at > $3
		RETURNING nonce, verifier, redirect, mode`, domainHash(kindSession, stateRaw), key, s.now()).Scan(&nonce, &verifier, &redirect, &mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", &Error{401, "invalid_state", "the sign-in attempt expired or was already used"}
	}
	if err != nil {
		return nil, "", err
	}
	p, discover, conf, err := s.provider(ctx, key)
	if err != nil {
		return nil, "", err
	}
	conf.RedirectURL = callbackURL
	cctx := oidc.ClientContext(ctx, s.httpClient())
	tok, err := conf.Exchange(cctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, "", &Error{401, "invalid_credentials", "the provider rejected the sign-in"}
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return nil, "", &Error{401, "invalid_credentials", "the provider returned no ID token"}
	}
	idTok, err := discover.Verifier(&oidc.Config{ClientID: p.ClientID, Now: s.now}).Verify(cctx, rawID)
	if err != nil || idTok.Nonce != nonce {
		return nil, "", &Error{401, "invalid_credentials", "the ID token failed verification"}
	}
	var claims map[string]any
	if err := idTok.Claims(&claims); err != nil {
		return nil, "", err
	}
	user, err := s.oidcUser(ctx, p, claims)
	if err != nil {
		return nil, "", err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET last_access = $2 WHERE id = $1`, user, s.now()); err != nil {
		return nil, "", err
	}
	t, err := s.issue(ctx, user, Mode(mode), c)
	dest := ""
	if redirect != nil {
		dest = *redirect
	}
	return t, dest, err
}

// oidcUser finds the user linked to these claims, or registers one when the
// provider allows it. Role mapping (claim "groups" or "roles") updates the
// user's role on every sign-in.
func (s *Service) oidcUser(ctx context.Context, p *Provider, claims map[string]any) (string, error) {
	ident, _ := claims[p.IdentifierKey].(string)
	if ident == "" {
		return "", &Error{401, "invalid_credentials", "the ID token lacks " + p.IdentifierKey}
	}
	email, _ := claims["email"].(string)
	if verified, ok := claims["email_verified"].(bool); p.RequireVerifiedEmail && email != "" && ok && !verified {
		return "", &Error{401, "invalid_credentials", "the provider hasn't verified this email address"}
	}
	role := p.DefaultRole
	for _, claim := range []string{"groups", "roles"} {
		if list, ok := claims[claim].([]any); ok {
			for _, g := range list {
				if r, ok := p.RoleMapping[fmt.Sprint(g)]; ok {
					rr := r
					role = &rr
					break
				}
			}
		}
	}
	var id, status string
	err := s.DB.QueryRow(ctx, `SELECT id, status FROM public.tsuzuri_users WHERE provider = $1 AND external_identifier = $2`, p.Key, ident).Scan(&id, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if !p.AllowPublicRegistration {
			return "", &Error{401, "invalid_credentials", fmt.Sprintf("your %s account is not allowed to access this project", p.Label)}
		}
		first, _ := claims["given_name"].(string)
		last, _ := claims["family_name"].(string)
		var em *string
		if email != "" {
			e := NormalizeEmail(email)
			em = &e
		}
		err = s.DB.QueryRow(ctx, `INSERT INTO public.tsuzuri_users (email, first_name, last_name, role, status, provider, external_identifier)
			VALUES ($1, nullif($2, ''), nullif($3, ''), $4, 'active', $5, $6) RETURNING id`, em, first, last, role, p.Key, ident).Scan(&id)
		if isUnique(err) {
			return "", &Error{409, "record_not_unique", "a user with this email already exists; ask an administrator to link the account"}
		}
		return id, err
	case err != nil:
		return "", err
	case status != "active":
		return "", &Error{401, "invalid_credentials", "this account is not active"}
	}
	if p.RoleMapping != nil && role != nil {
		if _, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET role = $2 WHERE id = $1`, id, *role); err != nil {
			return "", err
		}
	}
	return id, nil
}

// ListProviders returns every provider without its client secret.
func (s *Service) ListProviders(ctx context.Context) ([]Provider, error) {
	rows, err := s.DB.Query(ctx, `SELECT key, label, icon, enabled, issuer_url, client_id, scopes, identifier_key,
		allow_public_registration, default_role::text, coalesce(role_mapping, 'null'::jsonb), require_verified_email
		FROM public.tsuzuri_auth_providers ORDER BY sort NULLS LAST, key`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Provider, error) {
		var p Provider
		var mapping []byte
		err := r.Scan(&p.Key, &p.Label, &p.Icon, &p.Enabled, &p.IssuerURL, &p.ClientID, &p.Scopes, &p.IdentifierKey,
			&p.AllowPublicRegistration, &p.DefaultRole, &mapping, &p.RequireVerifiedEmail)
		if err == nil {
			_ = json.Unmarshal(mapping, &p.RoleMapping)
		}
		return p, err
	})
}

// SetProviderEnabled turns a provider on or off. Turning the last sign-in
// method off is refused (AUTH-3).
func (s *Service) SetProviderEnabled(ctx context.Context, key string, on bool) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE public.tsuzuri_auth_providers SET enabled = $2 WHERE key = $1`, key, on)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return invalid("no provider " + key)
		}
		return signInGuard(ctx, tx)
	})
}

// RemoveProvider deletes a provider; users who signed in with it keep their
// accounts but need another sign-in method.
func (s *Service) RemoveProvider(ctx context.Context, key string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM public.tsuzuri_auth_providers WHERE key = $1`, key)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return invalid("no provider " + key)
		}
		return signInGuard(ctx, tx)
	})
}
