// Package identity owns accounts, sessions, read tokens and the login throttle.
// Every credential is validated against the database on each call; nothing is cached,
// so logout, revocation, disable and role changes apply to the next request.
package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tsuzuri/internal/database"
)

type Role string

const (
	RoleEditor    Role = "editor"
	RolePublisher Role = "publisher"
	RoleAdmin     Role = "admin"
)

const (
	KindAnonymous = "anonymous"
	KindSession   = "session"
	KindToken     = "token"
)

const (
	sessionLifetime  = 12 * time.Hour
	throttleWindow   = 15 * time.Minute
	throttleAttempts = 10
	maxActiveTokens  = 50
)

var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
)

type RateLimitedError struct{ RetryAfter time.Duration }

func (e RateLimitedError) Error() string { return "too many attempts" }

// ValidationError carries safe messages keyed by request field.
type ValidationError struct{ Fields map[string]string }

func (e ValidationError) Error() string {
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k+" "+e.Fields[k])
	}
	sort.Strings(keys)
	return "invalid " + strings.Join(keys, "; ")
}

func (e ValidationError) err() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

func invalid(field, message string) error {
	return ValidationError{Fields: map[string]string{field: message}}
}

type Principal struct {
	Kind               string
	AccountID, Email   string
	Role               Role
	SessionID, TokenID string
	TokenCollections   []string // nil = no scope restriction (tokens only)
	// A pointer keeps the CSRF material out of %v/%+v output.
	csrf *sessionCSRF
}

type sessionCSRF struct {
	token string
	hash  [sha256.Size]byte
}

func (p Principal) PolicyRole() string {
	if p.Kind == KindAnonymous || p.Kind == "" {
		return KindAnonymous
	}
	return string(p.Role)
}

func (p Principal) ReadOnly() bool { return p.Kind != KindSession }

func (p Principal) adminSession() bool { return p.Kind == KindSession && p.Role == RoleAdmin }

type Session struct {
	Token, CSRFToken string
	ExpiresAt        time.Time
	Principal        Principal
}

type Token struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Collections []string   `json:"collections"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   *time.Time `json:"expiresAt"`
}

type Account struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      Role      `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
}

type Service struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Service { return &Service{pool} }

// Authenticate resolves the request credential. Both empty → anonymous; both present,
// malformed, unknown, expired or disabled → ErrUnauthorized (never a downgrade).
// bearer is the token value after "Bearer ".
func (s *Service) Authenticate(ctx context.Context, sessionCookie, bearer string) (Principal, error) {
	switch {
	case sessionCookie == "" && bearer == "":
		return Principal{Kind: KindAnonymous}, nil
	case sessionCookie != "" && bearer != "":
		return Principal{}, ErrUnauthorized
	case sessionCookie != "":
		secret := parseSessionSecret(sessionCookie)
		if secret == nil {
			return Principal{}, ErrUnauthorized
		}
		p := Principal{Kind: KindSession}
		sessions, accounts := goqu.T("s"), goqu.T("a")
		query, args, buildErr := database.Dialect.From(database.CMS(database.Sessions).As("s")).
			Join(database.CMS(database.Accounts).As("a"), goqu.On(accounts.Col("id").Eq(sessions.Col("account_id")))).
			Select(goqu.Cast(sessions.Col("id"), "text"), goqu.Cast(accounts.Col("id"), "text"),
				accounts.Col("email"), accounts.Col("role")).
			Where(sessions.Col("secret_hash").Eq(domainHash(kindSession, secret)),
				sessions.Col("expires_at").Gt(goqu.Func("clock_timestamp")), accounts.Col("disabled").IsFalse()).
			Prepared(true).ToSQL()
		if buildErr != nil {
			return Principal{}, buildErr
		}
		err := s.pool.QueryRow(ctx, query, args...).Scan(&p.SessionID, &p.AccountID, &p.Email, &p.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, ErrUnauthorized
		}
		if err != nil {
			return Principal{}, err
		}
		token := csrfToken(secret)
		p.csrf = &sessionCSRF{token, sha256.Sum256([]byte(token))}
		return p, nil
	default:
		secret := parseTokenSecret(bearer)
		if secret == nil {
			return Principal{}, ErrUnauthorized
		}
		p := Principal{Kind: KindToken}
		tokens, accounts := goqu.T("t"), goqu.T("a")
		query, args, buildErr := database.Dialect.From(database.CMS(database.ReadTokens).As("t")).
			Join(database.CMS(database.Accounts).As("a"), goqu.On(accounts.Col("id").Eq(tokens.Col("account_id")))).
			Select(goqu.Cast(tokens.Col("id"), "text"), tokens.Col("collections"), goqu.Cast(accounts.Col("id"), "text"),
				accounts.Col("email"), accounts.Col("role")).
			Where(tokens.Col("secret_hash").Eq(domainHash(kindToken, secret)),
				goqu.Or(tokens.Col("expires_at").IsNull(), tokens.Col("expires_at").Gt(goqu.Func("clock_timestamp"))),
				accounts.Col("disabled").IsFalse()).Prepared(true).ToSQL()
		if buildErr != nil {
			return Principal{}, buildErr
		}
		err := s.pool.QueryRow(ctx, query, args...).Scan(&p.TokenID, &p.TokenCollections, &p.AccountID, &p.Email, &p.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, ErrUnauthorized
		}
		if err != nil {
			return Principal{}, err
		}
		return p, nil
	}
}

// CheckCSRF compares in constant time; false for anything but a session principal.
func (s *Service) CheckCSRF(p Principal, header string) bool {
	if p.Kind != KindSession || p.csrf == nil || header == "" {
		return false
	}
	h := sha256.Sum256([]byte(header))
	return subtle.ConstantTimeCompare(h[:], p.csrf.hash[:]) == 1
}

// CSRFToken returns the session's CSRF token (stable for the session, e.g. after a reload).
func (s *Service) CSRFToken(_ context.Context, p Principal) (string, error) {
	if p.Kind != KindSession || p.csrf == nil {
		return "", ErrForbidden
	}
	return p.csrf.token, nil
}

// Login verifies credentials with a uniform failure (ErrUnauthorized) for unknown,
// disabled and wrong-password cases. Attempts are throttled per normalized email.
func (s *Service) Login(ctx context.Context, email, password string) (Session, error) {
	email = normalizeEmail(email)
	fields := make(map[string]string)
	if email == "" || len(email) > maxEmail {
		fields["email"] = "must be 1-254 bytes"
	}
	if password == "" || len(password) > maxPassword {
		fields["password"] = "must be 1-256 bytes"
	}
	if err := (ValidationError{fields}).err(); err != nil {
		return Session{}, err
	}
	emailHash := domainHash(kindLogin, []byte(email))
	// Count the attempt before verifying, so concurrent guesses cannot exceed the limit.
	var attempts int
	var retry time.Duration
	throttle := database.CMS(database.LoginThrottle).As("t")
	expired := goqu.T("t").Col("window_start").Lte(
		goqu.L("? - ?::interval", goqu.Func("clock_timestamp"), throttleWindow.String()))
	query, args, buildErr := database.Dialect.Insert(throttle).
		Rows(goqu.Record{"email_hash": emailHash, "attempts": 1, "window_start": goqu.Func("clock_timestamp")}).
		OnConflict(exp.NewDoUpdateConflictExpression("email_hash", goqu.Record{
			"attempts":     goqu.Case().When(expired, 1).Else(goqu.L("? + 1", goqu.T("t").Col("attempts"))),
			"window_start": goqu.Case().When(expired, goqu.Func("clock_timestamp")).Else(goqu.T("t").Col("window_start")),
		})).Returning(goqu.C("attempts"),
		goqu.L("? + ?::interval - ?", goqu.T("t").Col("window_start"), throttleWindow.String(), goqu.Func("clock_timestamp"))).
		Prepared(true).ToSQL()
	if buildErr != nil {
		return Session{}, buildErr
	}
	err := s.pool.QueryRow(ctx, query, args...).Scan(&attempts, &retry)
	if err != nil {
		return Session{}, err
	}
	if attempts > throttleAttempts {
		return Session{}, RateLimitedError{RetryAfter: max(retry, time.Second)}
	}

	var accountID, hash string
	var disabled bool
	query, args, buildErr = database.Dialect.From(database.CMS(database.Accounts)).
		Select(goqu.Cast(goqu.C("id"), "text"), "password_hash", "disabled").
		Where(goqu.C("email").Eq(email)).Prepared(true).ToSQL()
	if buildErr != nil {
		return Session{}, buildErr
	}
	err = s.pool.QueryRow(ctx, query, args...).Scan(&accountID, &hash, &disabled)
	found := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		hash = dummyHash()
	} else if err != nil {
		return Session{}, err
	}
	ok, err := verifyPassword(ctx, hash, password)
	if err != nil {
		if errors.Is(err, errMalformedHash) {
			return Session{}, fmt.Errorf("account password hash: %w", err)
		}
		return Session{}, err
	}
	if !found || disabled || !ok {
		return Session{}, ErrUnauthorized
	}

	secret, err := newSecret()
	if err != nil {
		return Session{}, err
	}
	sess := Session{Token: encodeSessionSecret(secret), CSRFToken: csrfToken(secret)}
	p := Principal{Kind: KindSession}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		clearThrottle, args, buildErr := database.Dialect.Delete(database.CMS(database.LoginThrottle)).
			Where(goqu.Or(goqu.C("email_hash").Eq(emailHash),
				goqu.C("window_start").Lte(goqu.L("? - ?::interval", goqu.Func("clock_timestamp"), throttleWindow.String())))).
			Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, clearThrottle, args...); err != nil {
			return err
		}
		clearSessions, args, buildErr := database.Dialect.Delete(database.CMS(database.Sessions)).
			Where(goqu.C("account_id").Eq(accountID),
				goqu.C("expires_at").Lte(goqu.Func("clock_timestamp"))).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		if _, err := tx.Exec(ctx, clearSessions, args...); err != nil {
			return err
		}
		// Re-check the account inside the insert: a concurrent disable or password change wins.
		accounts := database.Dialect.From(database.CMS(database.Accounts)).
			Select("id", "email", "role").Where(goqu.C("id").Eq(accountID),
			goqu.C("disabled").IsFalse(), goqu.C("password_hash").Eq(hash))
		sessions := database.Dialect.Insert(database.CMS(database.Sessions)).
			Cols("account_id", "secret_hash", "expires_at").
			FromQuery(database.Dialect.From(goqu.T("a")).Select(goqu.C("id"),
				goqu.V(domainHash(kindSession, secret)),
				goqu.L("? + ?::interval", goqu.Func("clock_timestamp"), sessionLifetime.String()))).
			Returning("id", "account_id", "expires_at")
		a, session := goqu.T("a"), goqu.T("s")
		login, args, buildErr := database.Dialect.From(session).With("a", accounts).With("s", sessions).
			Join(a, goqu.On(a.Col("id").Eq(session.Col("account_id")))).
			Select(goqu.Cast(session.Col("id"), "text"), goqu.Cast(a.Col("id"), "text"),
				a.Col("email"), a.Col("role"), session.Col("expires_at")).Prepared(true).ToSQL()
		if buildErr != nil {
			return buildErr
		}
		return tx.QueryRow(ctx, login, args...).Scan(&p.SessionID, &p.AccountID, &p.Email, &p.Role, &sess.ExpiresAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrUnauthorized
	}
	if err != nil {
		return Session{}, err
	}
	p.csrf = &sessionCSRF{sess.CSRFToken, sha256.Sum256([]byte(sess.CSRFToken))}
	sess.Principal = p
	return sess, nil
}

// Logout deletes the principal's session; the cookie stops working immediately.
func (s *Service) Logout(ctx context.Context, p Principal) error {
	if p.Kind != KindSession {
		return ErrForbidden
	}
	query, args, buildErr := database.Dialect.Delete(database.CMS(database.Sessions)).
		Where(goqu.C("id").Eq(p.SessionID)).Prepared(true).ToSQL()
	if buildErr != nil {
		return buildErr
	}
	_, err := s.pool.Exec(ctx, query, args...)
	return err
}

// audit records an identity event; details must never contain secrets.
func audit(ctx context.Context, tx pgx.Tx, action string, actor *string, accountID string, tokenID *string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	query, args, buildErr := database.Dialect.Insert(database.CMS(database.IdentityAudit)).Rows(goqu.Record{
		"action": action, "actor_account_id": actor, "account_id": accountID, "token_id": tokenID, "details": details,
	}).Prepared(true).ToSQL()
	if buildErr != nil {
		return buildErr
	}
	_, err := tx.Exec(ctx, query, args...)
	return err
}

func pageLimit(limit int) error {
	if limit < 1 || limit > 100 {
		return invalid("limit", "must be between 1 and 100")
	}
	return nil
}
