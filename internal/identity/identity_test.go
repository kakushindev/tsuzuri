package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashVerify(t *testing.T) {
	ctx := context.Background()
	hash, err := hashPassword(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") || strings.Contains(hash, "correct") {
		t.Fatalf("unexpected encoding %q", hash)
	}
	if ok, err := verifyPassword(ctx, hash, "correct horse battery"); !ok || err != nil {
		t.Fatalf("correct password rejected: %v", err)
	}
	if ok, err := verifyPassword(ctx, hash, "correct horse batterY"); ok || err != nil {
		t.Fatalf("wrong password accepted: %v", err)
	}
	other, err := hashPassword(ctx, "correct horse battery")
	if err != nil || other == hash {
		t.Fatal("hashes must be salted")
	}
	if ok, err := verifyPassword(ctx, dummyHash(), "correct horse battery"); ok || err != nil {
		t.Fatalf("dummy hash must never match: %v", err)
	}
	if _, err := decodeHash(dummyHash()); err != nil {
		t.Fatalf("dummy hash must use the normal parameters: %v", err)
	}
}

func TestMalformedHashesRejected(t *testing.T) {
	valid, err := hashPassword(context.Background(), "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(valid, "$")
	for _, h := range []string{
		"",
		"plain",
		strings.Replace(valid, "argon2id", "argon2i", 1),
		strings.Replace(valid, "v=19", "v=16", 1),
		strings.Replace(valid, "m=19456", "m=0", 1),
		strings.Replace(valid, "m=19456", "m=019456", 1),
		strings.Replace(valid, "m=19456", "m=4194304", 1),
		strings.Replace(valid, "t=2", "t=99", 1),
		strings.Replace(valid, "p=1", "p=1,x=2", 1),
		strings.Replace(valid, "p=1", "p=0", 1),
		strings.Join(append(parts[:4:4], "!!", parts[5]), "$"),
		strings.Join(append(parts[:5:5], ""), "$"),
		valid + "$",
	} {
		if _, err := decodeHash(h); !errors.Is(err, errMalformedHash) {
			t.Errorf("accepted malformed hash %q", h)
		}
		if ok, err := verifyPassword(context.Background(), h, "correct horse battery"); ok || err == nil {
			t.Errorf("malformed hash verified: %q", h)
		}
	}
}

func TestHashingHonoursCancellation(t *testing.T) {
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := hashPassword(ctx, "correct horse battery"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected bounded wait, got %v", err)
	}
}

func TestSecretFormats(t *testing.T) {
	secret, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	cookie, bearer := encodeSessionSecret(secret), encodeTokenSecret(secret)
	if len(cookie) != 43 || !strings.HasPrefix(bearer, "tsz_") || len(bearer) != 47 {
		t.Fatalf("unexpected formats %d %d", len(cookie), len(bearer))
	}
	if !bytes.Equal(parseSessionSecret(cookie), secret) || !bytes.Equal(parseTokenSecret(bearer), secret) {
		t.Fatal("round trip failed")
	}
	// The two kinds are not interchangeable.
	if parseSessionSecret(bearer) != nil || parseTokenSecret(cookie) != nil {
		t.Fatal("secret kinds must not cross-parse")
	}
	if bytes.Equal(domainHash(kindSession, secret), domainHash(kindToken, secret)) {
		t.Fatal("secret kinds must hash under separate domains")
	}
	for _, s := range []string{"", "tsz_", cookie[:42], cookie + "A", strings.Replace(cookie, cookie[:1], "+", 1),
		cookie[:42] + "=", "TSZ_" + cookie, "tsz_" + cookie[:42], " " + cookie} {
		if parseSessionSecret(s) != nil {
			t.Errorf("accepted session %q", s)
		}
		if parseTokenSecret(s) != nil {
			t.Errorf("accepted token %q", s)
		}
	}
	// Non-canonical trailing bits are rejected by strict decoding: 32 zero bytes end in "A", not "B".
	zero := encodeSessionSecret(make([]byte, secretBytes))
	if parseSessionSecret(zero) == nil || parseSessionSecret(zero[:42]+"B") != nil {
		t.Fatal("strict decoding")
	}
}

func TestCSRF(t *testing.T) {
	secret, _ := newSecret()
	token := csrfToken(secret)
	if token != csrfToken(secret) || strings.Contains(token, encodeSessionSecret(secret)) {
		t.Fatal("csrf token must be stable and distinct from the cookie")
	}
	p := Principal{Kind: KindSession, csrf: &sessionCSRF{token, sha256.Sum256([]byte(token))}}
	s := &Service{}
	if !s.CheckCSRF(p, token) || s.CheckCSRF(p, token+"x") || s.CheckCSRF(p, "") {
		t.Fatal("csrf comparison wrong")
	}
	if got, err := s.CSRFToken(context.Background(), p); got != token || err != nil {
		t.Fatal("csrf token not returned")
	}
	p.Kind = KindToken
	if s.CheckCSRF(p, token) {
		t.Fatal("csrf must fail for non-session principals")
	}
	if _, err := s.CSRFToken(context.Background(), p); !errors.Is(err, ErrForbidden) {
		t.Fatal("csrf token for non-session")
	}
	if out := fmt.Sprintf("%+v %#v", p, p); strings.Contains(out, token) {
		t.Fatal("csrf token leaked through formatting")
	}
}

func TestPrincipal(t *testing.T) {
	for _, c := range []struct {
		p        Principal
		role     string
		readOnly bool
	}{
		{Principal{Kind: KindAnonymous}, "anonymous", true},
		{Principal{}, "anonymous", true},
		{Principal{Kind: KindSession, Role: RoleEditor}, "editor", false},
		{Principal{Kind: KindToken, Role: RoleAdmin}, "admin", true},
	} {
		if c.p.PolicyRole() != c.role || c.p.ReadOnly() != c.readOnly {
			t.Errorf("%+v: got %s %v", c.p, c.p.PolicyRole(), c.p.ReadOnly())
		}
	}
	if (Principal{Kind: KindToken, Role: RoleAdmin}).adminSession() {
		t.Fatal("admin tokens must not manage accounts")
	}
}

func TestServiceRejectsWrongPrincipalWithoutDatabase(t *testing.T) {
	s, ctx := &Service{}, context.Background()
	token := Principal{Kind: KindToken, AccountID: "x", Role: RoleAdmin}
	editor := Principal{Kind: KindSession, AccountID: "x", Role: RoleEditor}
	if _, _, err := s.CreateToken(ctx, token, "n", nil, nil); !errors.Is(err, ErrForbidden) {
		t.Error("token minted a token")
	}
	if _, _, err := s.ListTokens(ctx, token, 10, ""); !errors.Is(err, ErrForbidden) {
		t.Error("token listed tokens")
	}
	if err := s.RevokeToken(ctx, token, "x"); !errors.Is(err, ErrForbidden) {
		t.Error("token revoked a token")
	}
	if err := s.RevokeToken(ctx, editor, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Error("malformed id must be not found")
	}
	if _, _, err := s.ListAccounts(ctx, editor, 10, ""); !errors.Is(err, ErrForbidden) {
		t.Error("editor listed accounts")
	}
	if _, err := s.CreateAccount(ctx, token, "a@b.c", RoleEditor, "long enough password"); !errors.Is(err, ErrForbidden) {
		t.Error("admin token created an account")
	}
	if err := s.Logout(ctx, token); !errors.Is(err, ErrForbidden) {
		t.Error("token logged out")
	}
	if p, err := s.Authenticate(ctx, "", ""); err != nil || p.Kind != KindAnonymous {
		t.Error("no credentials must be anonymous")
	}
	for _, c := range [][2]string{{"a", "b"}, {"malformed", ""}, {"", "malformed"}, {"", "Bearer tsz_x"}} {
		if _, err := s.Authenticate(ctx, c[0], c[1]); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%q: expected unauthorized, got %v", c, err)
		}
	}
	var ve ValidationError
	if _, err := s.Login(ctx, "", strings.Repeat("x", 257)); !errors.As(err, &ve) || ve.Fields["email"] == "" || ve.Fields["password"] == "" {
		t.Errorf("login bounds: %v", err)
	}
	admin := Principal{Kind: KindSession, AccountID: "x", Role: RoleAdmin}
	if _, err := s.CreateAccount(ctx, admin, " A@B ", "owner", "short"); !errors.As(err, &ve) || len(ve.Fields) != 2 {
		t.Errorf("account validation: %v", err)
	}
	bad := Role("root")
	if _, err := s.UpdateAccount(ctx, admin, "x", &bad, nil); !errors.As(err, &ve) {
		t.Errorf("role validation: %v", err)
	}
	if _, err := s.UpdateAccount(ctx, admin, "x", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("malformed account id: %v", err)
	}
	if _, _, err := s.ListTokens(ctx, editor, 0, ""); !errors.As(err, &ve) || ve.Fields["limit"] == "" {
		t.Errorf("limit validation: %v", err)
	}
	if _, _, err := s.ListAccounts(ctx, admin, 10, "%%%"); !errors.As(err, &ve) || ve.Fields["cursor"] == "" {
		t.Errorf("cursor validation: %v", err)
	}
}

func TestEmailAndPasswordValidation(t *testing.T) {
	if normalizeEmail("  Editor@Example.TEST \n") != "editor@example.test" {
		t.Fatal("normalization")
	}
	for email, ok := range map[string]bool{
		"a@b": true, "editor@example.test": true, "ab": false, "@b.c": false, "a@": false, "a@b@c": false,
		"a b@c": false, "a\x00@b": false, strings.Repeat("a", 250) + "@b.cd": false,
	} {
		if validEmail(email) != ok {
			t.Errorf("validEmail(%q) != %v", email, ok)
		}
	}
	for pw, ok := range map[string]bool{
		strings.Repeat("x", 11): false, strings.Repeat("x", 12): true, strings.Repeat("x", 256): true,
		strings.Repeat("x", 257): false, strings.Repeat("x", 11) + "\xff": false,
	} {
		if validPassword(pw) != ok {
			t.Errorf("validPassword(len %d) != %v", len(pw), ok)
		}
	}
}

func TestTokenRequestValidation(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	if err := validateTokenRequest("CI reader", []string{"articles", "authors"}, &future, now).err(); err != nil {
		t.Fatal(err)
	}
	if err := validateTokenRequest("all", nil, nil, now).err(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name        string
		collections []string
		expires     *time.Time
		field       string
	}{
		{"", nil, nil, "name"},
		{" padded", nil, nil, "name"},
		{"bell\a", nil, nil, "name"},
		{strings.Repeat("n", 101), nil, nil, "name"},
		{"ok", []string{}, nil, "collections"},
		{"ok", []string{"a", "a"}, nil, "collections"},
		{"ok", []string{"bad-name"}, nil, "collections"},
		{"ok", make([]string, 129), nil, "collections"},
		{"ok", nil, &past, "expiresAt"},
	} {
		v := validateTokenRequest(c.name, c.collections, c.expires, now)
		if v.Fields[c.field] == "" {
			t.Errorf("%+v: expected %s error, got %v", c, c.field, v.Fields)
		}
	}
}

func TestCursor(t *testing.T) {
	at := time.Date(2026, 11, 30, 1, 2, 3, 456789000, time.UTC)
	id := "0b8a5c64-2f41-4d4c-9a51-0f3b1d0f2c11"
	gotAt, gotID, ok := decodeCursor(encodeCursor(at, id))
	if !ok || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("round trip: %v %v %v", gotAt, gotID, ok)
	}
	for _, c := range []string{"", "%%%", b64.EncodeToString([]byte("1." + strings.ToUpper(id))),
		b64.EncodeToString([]byte("01." + id)), b64.EncodeToString([]byte("1")), b64.EncodeToString([]byte("x." + id)),
		strings.Repeat("A", 200)} {
		if _, _, ok := decodeCursor(c); ok {
			t.Errorf("accepted cursor %q", c)
		}
	}
}

func TestReadPassword(t *testing.T) {
	for in, want := range map[string]string{
		"secret password\nignored\n": "secret password",
		"secret password\r\n":        "secret password",
		"secret password":            "secret password",
		"":                           "",
	} {
		got, err := readPassword(strings.NewReader(in))
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	long, _ := readPassword(strings.NewReader(strings.Repeat("x", 1000)))
	if validPassword(long) {
		t.Fatal("over-long stdin must not validate")
	}
	err := Command(context.Background(), nil, []string{"bootstrap"}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("usage: %v", err)
	}
	err = Command(context.Background(), nil, []string{"bootstrap", "admin@example.test"}, strings.NewReader("short\n"), &bytes.Buffer{})
	var ve ValidationError
	if !errors.As(err, &ve) || ve.Fields["password"] == "" {
		t.Fatalf("short password: %v", err)
	}
}
