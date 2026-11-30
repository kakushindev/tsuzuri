package content

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"

	"tsuzuri/internal/identity"
)

// A cursor is the last row's sort values and primary key, sealed with
// AES-256-GCM under a key derived (HMAC-SHA256) from cms.content_keys. The
// associated data binds it to the principal, collection, normalized sort,
// filters and search. Encryption (not only a MAC) keeps the primary-key
// tiebreaker opaque to principals who cannot read the primary key.

const (
	cursorInfo = "tsuzuri/content/cursor/v1"
	maxCursor  = 16 << 10
)

var errCursor = errors.New("invalid cursor")

func cursorAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) < 32 {
		return nil, errors.New("content key is too short")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(cursorInfo))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// principalBinding identifies whose page a cursor continues.
func principalBinding(p identity.Principal) string {
	switch p.Kind {
	case identity.KindSession:
		return "session:" + p.AccountID + ":" + string(p.Role)
	case identity.KindToken:
		return "token:" + p.TokenID + ":" + string(p.Role)
	}
	return "anonymous"
}

func cursorAAD(p identity.Principal, binding []byte) []byte {
	return canonical(map[string]any{"p": principalBinding(p), "q": json.RawMessage(binding)})
}

func canonical(v any) []byte {
	data, err := json.Marshal(v) // map keys are sorted
	if err != nil {
		panic(err)
	}
	return data
}

func sealCursor(key, aad []byte, values []*string) (string, error) {
	aead, err := cursorAEAD(key)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plain)+aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, aad)), nil
}

// openCursor returns exactly n values, the last (primary key) non-null.
func openCursor(key, aad []byte, token string, n int) ([]*string, error) {
	aead, err := cursorAEAD(key)
	if err != nil {
		return nil, err
	}
	if len(token) > maxCursor {
		return nil, errCursor
	}
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(data) < aead.NonceSize()+aead.Overhead() {
		return nil, errCursor
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], aad)
	if err != nil {
		return nil, errCursor
	}
	var values []*string
	if err := json.Unmarshal(plain, &values); err != nil || len(values) != n || values[n-1] == nil {
		return nil, errCursor
	}
	return values, nil
}
