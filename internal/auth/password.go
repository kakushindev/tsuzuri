package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters for new hashes (RFC 9106 / OWASP second recommendation).
const (
	argonMemory  = 19 * 1024 // KiB
	argonTime    = 2
	argonThreads = 1
	argonSaltLen = 16
	argonKeyLen  = 32

	minPassword = 12
	maxPassword = 256
)

// Stored hashes are parsed with bounds so a corrupt row cannot exhaust memory or CPU.
const (
	maxArgonMemory  = 256 * 1024
	maxArgonTime    = 16
	maxArgonThreads = 16
)

// hashSlots bounds concurrent Argon2id work process-wide; each slot holds argonMemory KiB.
var hashSlots = make(chan struct{}, min(runtime.GOMAXPROCS(0), 4))

// dummyHash is verified for unknown or disabled accounts so login timing does not reveal them.
var dummyHash = sync.OnceValue(func() string {
	password := make([]byte, 32)
	if _, err := rand.Read(password); err != nil {
		panic(err)
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	return encodeHash(salt, argon2.IDKey(password, salt, argonTime, argonMemory, argonThreads, argonKeyLen))
})

var errMalformedHash = errors.New("malformed password hash")

func acquireHashSlot(ctx context.Context) error {
	select {
	case hashSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseHashSlot() { <-hashSlots }

func hashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if err := acquireHashSlot(ctx); err != nil {
		return "", err
	}
	defer releaseHashSlot()
	return encodeHash(salt, argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)), nil
}

// verifyPassword reports whether password matches encoded; a malformed hash is an error, never a match.
func verifyPassword(ctx context.Context, encoded, password string) (bool, error) {
	p, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}
	if err := acquireHashSlot(ctx); err != nil {
		return false, err
	}
	defer releaseHashSlot()
	key := argon2.IDKey([]byte(password), p.salt, p.time, p.memory, p.threads, uint32(len(p.key)))
	return subtle.ConstantTimeCompare(key, p.key) == 1, nil
}

func encodeHash(salt, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

type argonParams struct {
	memory, time uint32
	threads      uint8
	salt, key    []byte
}

func decodeHash(encoded string) (argonParams, error) {
	var p argonParams
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, errMalformedHash
	}
	params := strings.Split(parts[3], ",")
	if len(params) != 3 {
		return p, errMalformedHash
	}
	memory, okM := hashParam(params[0], "m=", maxArgonMemory)
	passes, okT := hashParam(params[1], "t=", maxArgonTime)
	threads, okP := hashParam(params[2], "p=", maxArgonThreads)
	if !okM || !okT || !okP || memory < 8*threads {
		return p, errMalformedHash
	}
	p.memory, p.time, p.threads = memory, passes, uint8(threads)
	var err error
	if p.salt, err = base64.RawStdEncoding.Strict().DecodeString(parts[4]); err != nil || len(p.salt) < 8 || len(p.salt) > 64 {
		return p, errMalformedHash
	}
	if p.key, err = base64.RawStdEncoding.Strict().DecodeString(parts[5]); err != nil || len(p.key) < 16 || len(p.key) > 64 {
		return p, errMalformedHash
	}
	return p, nil
}

// hashParam parses a canonical decimal "k=N" with 1 <= N <= limit.
func hashParam(s, prefix string, limit uint32) (uint32, bool) {
	digits, ok := strings.CutPrefix(s, prefix)
	if !ok || digits == "" || digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 32)
	if err != nil || n > uint64(limit) {
		return 0, false
	}
	return uint32(n), true
}

// HashPassword hashes a secret with Argon2id (hash fields, user passwords).
func HashPassword(ctx context.Context, password string) (string, error) {
	return hashPassword(ctx, password)
}

// VerifyPassword checks a password against an Argon2id hash (shares).
func VerifyPassword(ctx context.Context, encoded, password string) (bool, error) {
	return verifyPassword(ctx, encoded, password)
}
