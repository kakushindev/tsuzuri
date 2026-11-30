package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	secretBytes  = 32
	secretChars  = 43 // RawURLEncoding of secretBytes
	tokenPrefix  = "tsz_"
	maxEmail     = 254
	maxTokenName = 100
)

// Each secret kind hashes under its own domain, so one kind can never authenticate as another.
const (
	kindSession = "tsuzuri session\x00"
	kindToken   = "tsuzuri read token\x00"
	kindCSRF    = "tsuzuri csrf\x00"
	kindLogin   = "tsuzuri login throttle\x00"
)

var b64 = base64.RawURLEncoding.Strict()

func domainHash(kind string, data []byte) []byte {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write(data)
	return h.Sum(nil)
}

func newSecret() ([]byte, error) {
	b := make([]byte, secretBytes)
	_, err := rand.Read(b)
	return b, err
}

func encodeSessionSecret(b []byte) string { return b64.EncodeToString(b) }
func encodeTokenSecret(b []byte) string   { return tokenPrefix + b64.EncodeToString(b) }

// parseSessionSecret returns nil unless s is a well-formed session cookie value.
func parseSessionSecret(s string) []byte { return decodeSecret(s) }

// parseTokenSecret returns nil unless s is a well-formed "tsz_" bearer token.
func parseTokenSecret(s string) []byte {
	rest, ok := strings.CutPrefix(s, tokenPrefix)
	if !ok {
		return nil
	}
	return decodeSecret(rest)
}

func decodeSecret(s string) []byte {
	if len(s) != secretChars {
		return nil
	}
	b, err := b64.DecodeString(s)
	if err != nil || len(b) != secretBytes {
		return nil
	}
	return b
}

// csrfToken is derived one-way from the session secret: stable for the session's lifetime
// (so reloads and other tabs agree) without exposing the HttpOnly cookie value.
func csrfToken(sessionSecret []byte) string {
	return b64.EncodeToString(domainHash(kindCSRF, sessionSecret))
}

// normalizeEmail trims and lowercases; uniqueness is enforced on this form.
func normalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// validEmail checks a normalized address: one "@", non-empty parts, no spaces or controls.
func validEmail(email string) bool {
	if len(email) < 3 || len(email) > maxEmail || !utf8.ValidString(email) {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	for _, r := range email {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validPassword(password string) bool {
	return len(password) >= minPassword && len(password) <= maxPassword && utf8.ValidString(password)
}

func validRole(r Role) bool { return r == RoleEditor || r == RolePublisher || r == RoleAdmin }

// collectionName mirrors enrollment's API name rule.
var collectionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

const maxTokenCollections = 128

func validateTokenRequest(name string, collections []string, expiresAt *time.Time, now time.Time) ValidationError {
	fields := make(map[string]string)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxTokenName || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		fields["name"] = "must be 1-100 characters without leading or trailing whitespace"
	} else {
		for _, r := range name {
			if unicode.IsControl(r) {
				fields["name"] = "must not contain control characters"
				break
			}
		}
	}
	if collections != nil {
		seen := make(map[string]bool, len(collections))
		switch {
		case len(collections) == 0:
			fields["collections"] = "omit to allow all collections, or list at least one"
		case len(collections) > maxTokenCollections:
			fields["collections"] = "too many collections"
		default:
			for _, c := range collections {
				if !collectionName.MatchString(c) || seen[c] {
					fields["collections"] = "must be distinct collection names"
					break
				}
				seen[c] = true
			}
		}
	}
	if expiresAt != nil && !expiresAt.After(now) {
		fields["expiresAt"] = "must be in the future"
	}
	return ValidationError{Fields: fields}
}

// Cursors are opaque to clients: base64url("<created_at unix µs>.<uuid>").
func encodeCursor(createdAt time.Time, id string) string {
	return b64.EncodeToString([]byte(strconv.FormatInt(createdAt.UnixMicro(), 10) + "." + id))
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validUUID(id string) bool { return uuidPattern.MatchString(id) }

func decodeCursor(cursor string) (time.Time, string, bool) {
	if len(cursor) > 128 {
		return time.Time{}, "", false
	}
	raw, err := b64.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", false
	}
	micros, id, ok := strings.Cut(string(raw), ".")
	if !ok || !validUUID(id) {
		return time.Time{}, "", false
	}
	n, err := strconv.ParseInt(micros, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != micros {
		return time.Time{}, "", false
	}
	return time.UnixMicro(n).UTC(), id, true
}
