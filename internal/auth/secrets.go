package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Each secret kind hashes under its own domain, so one kind can never
// authenticate as another (a refresh token isn't an access token).
const (
	kindSession = "tsuzuri v2 session\x00"
	kindAccess  = "tsuzuri v2 access token\x00"
	kindPAT     = "tsuzuri v2 personal access token\x00"
	kindReset   = "tsuzuri v2 password reset\x00"
)

var b64 = base64.RawURLEncoding.Strict()

func domainHash(kind string, data []byte) []byte {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write(data)
	return h.Sum(nil)
}

func newSecret() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS random source never fails on supported platforms
	}
	return b
}

// Box encrypts small secrets at rest (TOTP seeds, OIDC client secrets) with
// AES-256-GCM under the instance key. The key comes from TSUZURI_SECRET_KEY
// and is never stored in the database.
type Box struct{ aead cipher.AEAD }

// NewBox takes a 32-byte key, raw or base64.
func NewBox(key string) (*Box, error) {
	raw := []byte(key)
	if len(raw) != 32 {
		dec, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(dec) != 32 {
			return nil, errors.New("TSUZURI_SECRET_KEY must be 32 bytes or base64 of 32 bytes")
		}
		raw = dec
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Seal(plain []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return b.aead.Seal(nonce, nonce, plain, nil)
}

func (b *Box) Open(sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("sealed value too short")
	}
	return b.aead.Open(nil, sealed[:n], sealed[n:], nil)
}

// ---------------------------------------------------------------- TOTP (RFC 6238)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret returns a 160-bit secret in base32.
func newTOTPSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b32.EncodeToString(b)
}

func totpCode(secret string, counter uint64) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1_000_000), nil
}

// verifyTOTP accepts the current 30-second step and one step either side.
func verifyTOTP(secret, code string, now time.Time) bool {
	if len(code) != 6 {
		return false
	}
	step := uint64(now.Unix() / 30)
	ok := false
	for _, c := range []uint64{step - 1, step, step + 1} {
		want, err := totpCode(secret, c)
		if err == nil && hmac.Equal([]byte(want), []byte(code)) {
			ok = true
		}
	}
	return ok
}

// TOTPCode returns the current code for secret (used by tests and tools).
func TOTPCode(secret string, now time.Time) string {
	c, _ := totpCode(secret, uint64(now.Unix()/30))
	return c
}
