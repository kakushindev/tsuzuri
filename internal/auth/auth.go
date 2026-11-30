// Package auth is v2 authentication (PRD AUTH-1..5, TOK-1..5): local
// email and password with lockout, sessions and refresh tokens, personal
// access tokens with scopes and expiry, TOTP two-factor, sign-in settings
// with the zero-sign-in guard, and break-glass commands. OIDC lives in
// oidc.go.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Error is an authentication failure with an HTTP status and v1-style code.
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

var (
	ErrInvalidCredentials = &Error{401, "invalid_credentials", "Invalid email or password."}
	ErrInvalidOTP         = &Error{401, "invalid_otp", "Invalid one-time password."}
	ErrOTPRequired        = &Error{401, "otp_required", "A one-time password is required."}
	ErrTokenExpired       = &Error{401, "token_expired", "The token has expired."}
	ErrInvalidToken       = &Error{401, "invalid_token", "Invalid or revoked credentials."}
	ErrLocalDisabled      = &Error{403, "local_login_disabled", "Email and password sign-in is disabled."}
	ErrNoSignIn           = &Error{409, "no_sign_in_method", "This change would leave no way to sign in."}
)

func invalid(msg string) error { return &Error{400, "invalid_payload", msg} }

// Config holds lifetimes; zero values get defaults.
type Config struct {
	AccessTTL  time.Duration // JSON-mode access tokens (default 15 min)
	RefreshTTL time.Duration // refresh tokens and cookie sessions (default 7 days)
}

// Service is the authentication service.
type Service struct {
	DB  *pgxpool.Pool
	Box *Box
	Cfg Config
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) accessTTL() time.Duration {
	if s.Cfg.AccessTTL > 0 {
		return s.Cfg.AccessTTL
	}
	return 15 * time.Minute
}

func (s *Service) refreshTTL() time.Duration {
	if s.Cfg.RefreshTTL > 0 {
		return s.Cfg.RefreshTTL
	}
	return 7 * 24 * time.Hour
}

// Settings are the instance sign-in settings.
type Settings struct {
	LocalEnabled       bool    `json:"local_enabled"`
	LoginAttempts      int     `json:"login_attempts"`
	PasswordPolicy     *string `json:"password_policy"`
	TokenMaxDays       *int    `json:"token_max_days"`
	TokenAllowNoExpiry bool    `json:"token_allow_no_expiry"`
}

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	var st Settings
	err := s.DB.QueryRow(ctx, `SELECT local_enabled, login_attempts, password_policy, token_max_days, token_allow_no_expiry
		FROM public.tsuzuri_auth_settings`).Scan(&st.LocalEnabled, &st.LoginAttempts, &st.PasswordPolicy, &st.TokenMaxDays, &st.TokenAllowNoExpiry)
	return st, err
}

// SetLocalEnabled turns email and password sign-in on or off. Turning it off
// is refused unless an enabled OIDC provider remains (AUTH-3).
func (s *Service) SetLocalEnabled(ctx context.Context, on bool) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE public.tsuzuri_auth_settings SET local_enabled = $1`, on); err != nil {
			return err
		}
		return signInGuard(ctx, tx)
	})
}

// signInGuard fails when no sign-in method is left.
func signInGuard(ctx context.Context, tx pgx.Tx) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT (SELECT local_enabled FROM public.tsuzuri_auth_settings)
		OR EXISTS (SELECT 1 FROM public.tsuzuri_auth_providers WHERE enabled)`).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoSignIn
	}
	return nil
}

// ---------------------------------------------------------------- users

var emailPattern = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]+\.[^@\s]+$`)

// NormalizeEmail lowercases and trims.
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// CheckPassword applies length limits and the instance policy.
func (s *Service) CheckPassword(ctx context.Context, password string) error {
	if len(password) < 12 || len(password) > 256 {
		return invalid("password must be 12 to 256 bytes")
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if st.PasswordPolicy != nil && *st.PasswordPolicy != "" {
		re, err := regexp.Compile(*st.PasswordPolicy)
		if err != nil {
			return fmt.Errorf("invalid password policy: %w", err)
		}
		if !re.MatchString(password) {
			return invalid("password doesn't meet the password policy")
		}
	}
	return nil
}

// CreateUser adds a local user with a password (or none, for invited or
// service users).
type NewUser struct {
	Email     string
	Password  string // empty: no password sign-in
	FirstName string
	LastName  string
	Role      string // role id, optional
	Status    string // default active
	Service   bool
}

func (s *Service) CreateUser(ctx context.Context, db DBTX, u NewUser) (string, error) {
	email := NormalizeEmail(u.Email)
	if !emailPattern.MatchString(email) {
		return "", invalid("invalid email address")
	}
	var hash *string
	if u.Password != "" {
		if err := s.CheckPassword(ctx, u.Password); err != nil {
			return "", err
		}
		h, err := hashPassword(ctx, u.Password)
		if err != nil {
			return "", err
		}
		hash = &h
	}
	status := u.Status
	if status == "" {
		status = "active"
	}
	var role *string
	if u.Role != "" {
		role = &u.Role
	}
	var id string
	err := db.QueryRow(ctx, `INSERT INTO public.tsuzuri_users (id, email, password, first_name, last_name, role, status, service)
		VALUES (gen_random_uuid(), $1, $2, nullif($3, ''), nullif($4, ''), $5, $6, $7) RETURNING id`,
		email, hash, u.FirstName, u.LastName, role, status, u.Service).Scan(&id)
	if isUnique(err) {
		return "", &Error{409, "record_not_unique", "a user with this email exists"}
	}
	return id, err
}

// DBTX is a pool or transaction.
type DBTX interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// ---------------------------------------------------------------- login

// Mode is how login returns credentials (reference /auth/login modes).
type Mode string

const (
	ModeJSON    Mode = "json"    // access + refresh token in the body
	ModeCookie  Mode = "cookie"  // refresh token in a cookie, access token in the body
	ModeSession Mode = "session" // one session cookie, no tokens in the body
)

// Tokens issued by login or refresh.
type Tokens struct {
	AccessToken  string    `json:"access_token,omitempty"`
	Expires      int64     `json:"expires,omitempty"` // access token lifetime in ms (reference)
	RefreshToken string    `json:"refresh_token,omitempty"`
	SessionToken string    `json:"-"` // set as a cookie by the HTTP layer
	SessionUntil time.Time `json:"-"`
	User         string    `json:"-"`
	// TFASetupRequired: a policy enforces 2FA and the user hasn't enrolled;
	// only 2FA enrollment endpoints are usable until they do (AUTH-5).
	TFASetupRequired bool `json:"tfa_setup_required,omitempty"`
}

// Client describes the caller for session records.
type Client struct {
	IP        netip.Addr
	UserAgent string
}

// Login checks email, password and, when enrolled, a one-time password.
// Failed attempts count towards the lockout limit, after which the user is
// suspended; unknown emails take the same time as wrong passwords.
func (s *Service) Login(ctx context.Context, email, password, otp string, mode Mode, c Client) (*Tokens, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if !st.LocalEnabled {
		return nil, ErrLocalDisabled
	}
	email = NormalizeEmail(email)
	var id, status string
	var hash *string
	var service bool
	var tfa []byte
	err = s.DB.QueryRow(ctx, `SELECT id, status, password, service, tfa_secret FROM public.tsuzuri_users
		WHERE email = $1 AND provider = 'default'`, email).Scan(&id, &status, &hash, &service, &tfa)
	if errors.Is(err, pgx.ErrNoRows) || hash == nil || service {
		_, _ = verifyPassword(ctx, dummyHash(), password) // equalize timing
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	ok, err := verifyPassword(ctx, *hash, password)
	if err != nil {
		return nil, err
	}
	if status != "active" {
		return nil, ErrInvalidCredentials // suspended, invited, archived…: same answer
	}
	if !ok {
		if _, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users
			SET failed_logins = failed_logins + 1,
			    status = CASE WHEN failed_logins + 1 >= $2 THEN 'suspended' ELSE status END
			WHERE id = $1`, id, st.LoginAttempts); err != nil {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	}
	if len(tfa) > 0 {
		if otp == "" {
			return nil, ErrOTPRequired
		}
		secret, err := s.Box.Open(tfa)
		if err != nil {
			return nil, fmt.Errorf("decrypt 2FA secret: %w", err)
		}
		if !verifyTOTP(string(secret), otp, s.now()) {
			return nil, ErrInvalidOTP
		}
	}
	if _, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET failed_logins = 0, last_access = $2 WHERE id = $1`, id, s.now()); err != nil {
		return nil, err
	}
	t, err := s.issue(ctx, id, mode, c)
	if err != nil {
		return nil, err
	}
	if len(tfa) == 0 {
		t.TFASetupRequired, err = s.tfaEnforced(ctx, id)
	}
	return t, err
}

func (s *Service) tfaEnforced(ctx context.Context, user string) (bool, error) {
	var enforced bool
	err := s.DB.QueryRow(ctx, `WITH RECURSIVE chain(id, depth) AS (
			SELECT role, 0 FROM public.tsuzuri_users WHERE id = $1 AND role IS NOT NULL
			UNION ALL SELECT r.parent, c.depth + 1 FROM public.tsuzuri_roles r JOIN chain c ON r.id = c.id
			WHERE r.parent IS NOT NULL AND c.depth < 32)
		SELECT EXISTS (SELECT 1 FROM public.tsuzuri_access x JOIN public.tsuzuri_policies p ON p.id = x.policy
			WHERE p.enforce_tfa AND (x."user" = $1 OR x.role IN (SELECT id FROM chain)))`, user).Scan(&enforced)
	return enforced, err
}

// issue creates a session (and an access token in JSON and cookie modes).
func (s *Service) issue(ctx context.Context, user string, mode Mode, c Client) (*Tokens, error) {
	t := &Tokens{User: user}
	secret := newSecret()
	kind := "refresh"
	if mode == ModeSession {
		kind = "session"
	}
	until := s.now().Add(s.refreshTTL())
	var ip *string
	if c.IP.IsValid() {
		v := c.IP.String()
		ip = &v
	}
	var session string
	if err := s.DB.QueryRow(ctx, `INSERT INTO public.tsuzuri_sessions ("user", kind, token_hash, created_at, expires_at, ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, left($7, 512)) RETURNING id`,
		user, kind, domainHash(kindSession, secret), s.now(), until, ip, c.UserAgent).Scan(&session); err != nil {
		return nil, err
	}
	token := b64.EncodeToString(secret)
	if mode == ModeSession {
		t.SessionToken, t.SessionUntil = token, until
		return t, nil
	}
	t.RefreshToken, t.SessionUntil = token, until
	if mode == ModeCookie {
		t.SessionToken = token // the HTTP layer sets it as the refresh cookie
		t.RefreshToken = ""
	}
	access := newSecret()
	if _, err := s.DB.Exec(ctx, `INSERT INTO public.tsuzuri_access_tokens (token_hash, session, expires_at) VALUES ($1, $2, $3)`,
		domainHash(kindAccess, access), session, s.now().Add(s.accessTTL())); err != nil {
		return nil, err
	}
	t.AccessToken = "tsa_" + b64.EncodeToString(access)
	t.Expires = s.accessTTL().Milliseconds()
	return t, nil
}

// Refresh rotates a refresh token: the old one stops working.
func (s *Service) Refresh(ctx context.Context, refresh string, mode Mode, c Client) (*Tokens, error) {
	raw, err := b64.DecodeString(refresh)
	if err != nil || len(raw) != 32 {
		return nil, ErrInvalidToken
	}
	var user string
	err = s.DB.QueryRow(ctx, `DELETE FROM public.tsuzuri_sessions s USING public.tsuzuri_users u
		WHERE s.token_hash = $1 AND s.kind = 'refresh' AND s.expires_at > $2 AND u.id = s."user" AND u.status = 'active'
		RETURNING s."user"`, domainHash(kindSession, raw), s.now()).Scan(&user)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if mode == ModeSession {
		mode = ModeJSON
	}
	return s.issue(ctx, user, mode, c)
}

// Logout ends the session behind a refresh or session token.
func (s *Service) Logout(ctx context.Context, token string) error {
	raw, err := b64.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return ErrInvalidToken
	}
	_, err = s.DB.Exec(ctx, `DELETE FROM public.tsuzuri_sessions WHERE token_hash = $1`, domainHash(kindSession, raw))
	return err
}

// ---------------------------------------------------------------- resolving credentials

// Principal is an authenticated caller. Token restrictions narrow what the
// owner may do (TOK-3); they never widen it.
type Principal struct {
	User        string
	Via         string   // session, access_token, personal_token
	TokenID     string   // personal access tokens
	Surfaces    []string // personal access tokens: api, graphql, realtime, mcp
	ReadOnly    bool
	Collections []string // nil: no collection limit
}

// Allows reports whether a personal access token may use a surface.
func (p *Principal) Allows(surface string) bool {
	return p.Via != "personal_token" || slices.Contains(p.Surfaces, surface)
}

// Authenticate resolves a bearer token (access token tsa_…, personal access
// token tsz_…) or a session cookie value. Invalid, expired or revoked
// credentials are errors, never anonymous access.
func (s *Service) Authenticate(ctx context.Context, bearer, session string, c Client) (*Principal, error) {
	switch {
	case strings.HasPrefix(bearer, "tsz_"):
		return s.personalToken(ctx, bearer, c)
	case strings.HasPrefix(bearer, "tsa_"):
		raw, err := b64.DecodeString(strings.TrimPrefix(bearer, "tsa_"))
		if err != nil || len(raw) != 32 {
			return nil, ErrInvalidToken
		}
		var user string
		var expires time.Time
		err = s.DB.QueryRow(ctx, `SELECT s."user", a.expires_at FROM public.tsuzuri_access_tokens a
			JOIN public.tsuzuri_sessions s ON s.id = a.session JOIN public.tsuzuri_users u ON u.id = s."user"
			WHERE a.token_hash = $1 AND u.status = 'active'`, domainHash(kindAccess, raw)).Scan(&user, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		if err != nil {
			return nil, err
		}
		if !expires.After(s.now()) {
			return nil, ErrTokenExpired
		}
		return &Principal{User: user, Via: "access_token"}, nil
	case bearer != "":
		return nil, ErrInvalidToken
	case session != "":
		raw, err := b64.DecodeString(session)
		if err != nil || len(raw) != 32 {
			return nil, ErrInvalidToken
		}
		var user string
		err = s.DB.QueryRow(ctx, `UPDATE public.tsuzuri_sessions s SET last_used_at = $2
			FROM public.tsuzuri_users u WHERE s.token_hash = $1 AND s.kind = 'session' AND s.expires_at > $2
			AND u.id = s."user" AND u.status = 'active' RETURNING s."user"`, domainHash(kindSession, raw), s.now()).Scan(&user)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		if err != nil {
			return nil, err
		}
		return &Principal{User: user, Via: "session"}, nil
	}
	return nil, nil // anonymous
}

// ---------------------------------------------------------------- personal access tokens

// TokenRequest creates a personal access token.
type TokenRequest struct {
	Name        string     `json:"name"`
	Note        string     `json:"note,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at"` // nil: no expiry (if allowed)
	Surfaces    []string   `json:"surfaces"`
	ReadOnly    bool       `json:"read_only"`
	Collections []string   `json:"collections,omitempty"`
}

// TokenInfo describes a token without its secret.
type TokenInfo struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Note        *string    `json:"note"`
	Prefix      string     `json:"prefix"`
	Surfaces    []string   `json:"surfaces"`
	ReadOnly    bool       `json:"read_only"`
	Collections []string   `json:"collections"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	LastUsedIP  *string    `json:"last_used_ip"`
	RevokedAt   *time.Time `json:"revoked_at"`
}

// CreateToken issues a token for user. The secret is returned once.
func (s *Service) CreateToken(ctx context.Context, user string, r TokenRequest) (TokenInfo, string, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len(r.Name) > 100 {
		return TokenInfo{}, "", invalid("token name must be 1 to 100 characters")
	}
	if len(r.Surfaces) == 0 {
		// Where a reference static token works (TOK-6). MCP is opt-in.
		r.Surfaces = []string{"api", "graphql", "realtime"}
	}
	for _, sf := range r.Surfaces {
		if !slices.Contains([]string{"api", "graphql", "realtime", "mcp"}, sf) {
			return TokenInfo{}, "", invalid("unknown surface " + sf)
		}
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return TokenInfo{}, "", err
	}
	now := s.now()
	switch {
	case r.ExpiresAt == nil && !st.TokenAllowNoExpiry:
		return TokenInfo{}, "", invalid("tokens must have an expiry date")
	case r.ExpiresAt != nil && !r.ExpiresAt.After(now):
		return TokenInfo{}, "", invalid("expiry must be in the future")
	case r.ExpiresAt != nil && st.TokenMaxDays != nil && r.ExpiresAt.After(now.AddDate(0, 0, *st.TokenMaxDays)):
		return TokenInfo{}, "", invalid(fmt.Sprintf("tokens can't last more than %d days", *st.TokenMaxDays))
	case r.ExpiresAt == nil && st.TokenMaxDays != nil:
		return TokenInfo{}, "", invalid(fmt.Sprintf("tokens must expire within %d days", *st.TokenMaxDays))
	}
	prefixBytes := make([]byte, 6)
	if _, err := rand.Read(prefixBytes); err != nil {
		return TokenInfo{}, "", err
	}
	prefix := hex.EncodeToString(prefixBytes)
	secret := newSecret()
	var cols []string
	if len(r.Collections) > 0 {
		cols = r.Collections
	}
	var info TokenInfo
	err = s.DB.QueryRow(ctx, `INSERT INTO public.tsuzuri_tokens ("user", name, note, prefix, secret_hash, surfaces, read_only, collections, created_at, expires_at)
		VALUES ($1, $2, nullif($3, ''), $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, name, note, prefix, surfaces, read_only, collections, created_at, expires_at, last_used_at, host(last_used_ip), revoked_at`,
		user, r.Name, r.Note, prefix, domainHash(kindPAT, secret), r.Surfaces, r.ReadOnly, cols, now, r.ExpiresAt).
		Scan(&info.ID, &info.Name, &info.Note, &info.Prefix, &info.Surfaces, &info.ReadOnly, &info.Collections, &info.CreatedAt, &info.ExpiresAt, &info.LastUsedAt, &info.LastUsedIP, &info.RevokedAt)
	if isUnique(err) {
		return TokenInfo{}, "", &Error{409, "record_not_unique", "you already have a token with this name"}
	}
	if err != nil {
		return TokenInfo{}, "", err
	}
	return info, "tsz_" + prefix + "_" + b64.EncodeToString(secret), nil
}

func (s *Service) personalToken(ctx context.Context, token string, c Client) (*Principal, error) {
	rest := strings.TrimPrefix(token, "tsz_")
	prefix, secretPart, ok := strings.Cut(rest, "_")
	if !ok || len(prefix) != 12 {
		return nil, ErrInvalidToken
	}
	raw, err := b64.DecodeString(secretPart)
	if err != nil || len(raw) != 32 {
		return nil, ErrInvalidToken
	}
	p := &Principal{Via: "personal_token"}
	var expires, revoked *time.Time
	var hash []byte
	var status string
	err = s.DB.QueryRow(ctx, `SELECT t.id, t."user", t.secret_hash, t.surfaces, t.read_only, t.collections, t.expires_at, t.revoked_at, u.status
		FROM public.tsuzuri_tokens t JOIN public.tsuzuri_users u ON u.id = t."user" WHERE t.prefix = $1`, prefix).
		Scan(&p.TokenID, &p.User, &hash, &p.Surfaces, &p.ReadOnly, &p.Collections, &expires, &revoked, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if !equalHash(hash, domainHash(kindPAT, raw)) || revoked != nil || status != "active" {
		return nil, ErrInvalidToken
	}
	if expires != nil && !expires.After(s.now()) {
		return nil, ErrTokenExpired
	}
	var ip *string
	if c.IP.IsValid() {
		v := c.IP.String()
		ip = &v
	}
	if _, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_tokens SET last_used_at = $2, last_used_ip = $3 WHERE id = $1`, p.TokenID, s.now(), ip); err != nil {
		return nil, err
	}
	return p, nil
}

// ListTokens returns user's tokens, newest first, without secrets.
func (s *Service) ListTokens(ctx context.Context, user string) ([]TokenInfo, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, name, note, prefix, surfaces, read_only, collections, created_at, expires_at, last_used_at, host(last_used_ip), revoked_at
		FROM public.tsuzuri_tokens WHERE "user" = $1 ORDER BY created_at DESC, id`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (TokenInfo, error) {
		var t TokenInfo
		err := r.Scan(&t.ID, &t.Name, &t.Note, &t.Prefix, &t.Surfaces, &t.ReadOnly, &t.Collections, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.LastUsedIP, &t.RevokedAt)
		return t, err
	})
}

// RevokeToken revokes one of user's tokens; "" revokes all of them.
func (s *Service) RevokeToken(ctx context.Context, user, id string) (int64, error) {
	sql := `UPDATE public.tsuzuri_tokens SET revoked_at = $2 WHERE "user" = $1 AND revoked_at IS NULL`
	args := []any{user, s.now()}
	if id != "" {
		sql += ` AND id = $3`
		args = append(args, id)
	}
	tag, err := s.DB.Exec(ctx, sql, args...)
	return tag.RowsAffected(), err
}

// RegenerateToken gives a token a new secret and expiry, keeping its name
// and scopes. The old secret stops working.
func (s *Service) RegenerateToken(ctx context.Context, user, id string, expires *time.Time) (TokenInfo, string, error) {
	var r TokenRequest
	var note *string
	err := s.DB.QueryRow(ctx, `SELECT name, note, surfaces, read_only, collections FROM public.tsuzuri_tokens
		WHERE "user" = $1 AND id = $2 AND revoked_at IS NULL`, user, id).Scan(&r.Name, &note, &r.Surfaces, &r.ReadOnly, &r.Collections)
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenInfo{}, "", &Error{404, "not_found", "token not found"}
	}
	if err != nil {
		return TokenInfo{}, "", err
	}
	if note != nil {
		r.Note = *note
	}
	r.ExpiresAt = expires
	if _, err := s.DB.Exec(ctx, `DELETE FROM public.tsuzuri_tokens WHERE "user" = $1 AND id = $2`, user, id); err != nil {
		return TokenInfo{}, "", err
	}
	return s.CreateToken(ctx, user, r)
}

func equalHash(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// ---------------------------------------------------------------- two-factor

// GenerateTFA returns a new secret and otpauth URL for enrollment. Nothing is
// stored until EnableTFA confirms a code.
func (s *Service) GenerateTFA(ctx context.Context, user, issuer string) (secret, url string, err error) {
	var email string
	if err := s.DB.QueryRow(ctx, `SELECT coalesce(email, id::text) FROM public.tsuzuri_users WHERE id = $1`, user).Scan(&email); err != nil {
		return "", "", err
	}
	secret = newTOTPSecret()
	url = fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s", pathEscape(issuer), pathEscape(email), secret, pathEscape(issuer))
	return secret, url, nil
}

// EnableTFA stores secret after the user proves possession with a code.
func (s *Service) EnableTFA(ctx context.Context, user, secret, otp string) error {
	if !verifyTOTP(secret, otp, s.now()) {
		return ErrInvalidOTP
	}
	_, err := s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET tfa_secret = $2 WHERE id = $1`, user, s.Box.Seal([]byte(secret)))
	return err
}

// DisableTFA removes two-factor after a valid code. Users whose policies
// enforce 2FA can't disable it.
func (s *Service) DisableTFA(ctx context.Context, user, otp string) error {
	var sealed []byte
	if err := s.DB.QueryRow(ctx, `SELECT tfa_secret FROM public.tsuzuri_users WHERE id = $1`, user).Scan(&sealed); err != nil {
		return err
	}
	if len(sealed) == 0 {
		return nil
	}
	secret, err := s.Box.Open(sealed)
	if err != nil {
		return err
	}
	if !verifyTOTP(string(secret), otp, s.now()) {
		return ErrInvalidOTP
	}
	if enforced, err := s.tfaEnforced(ctx, user); err != nil {
		return err
	} else if enforced {
		return &Error{403, "forbidden", "a policy requires two-factor authentication for this account"}
	}
	_, err = s.DB.Exec(ctx, `UPDATE public.tsuzuri_users SET tfa_secret = NULL WHERE id = $1`, user)
	return err
}

func pathEscape(s string) string {
	return strings.NewReplacer(" ", "%20", ":", "%3A", "/", "%2F", "?", "%3F", "&", "%26", "#", "%23").Replace(s)
}
