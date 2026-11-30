//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
	"tsuzuri/internal/auth"
	"tsuzuri/internal/testpg"
)

// userClient creates an active user with a role whose policy grants the
// given permissions, and returns a client for them.
func userClient(t *testing.T, c client, svc *auth.Service, email string, perms []map[string]any) (client, string) {
	t.Helper()
	pol := c.ok("POST", "/policies", map[string]any{"name": email, "app_access": true})
	var p struct{ ID string }
	_ = json.Unmarshal(pol, &p)
	for _, perm := range perms {
		perm["policy"] = p.ID
		c.ok("POST", "/permissions", perm)
	}
	u := c.ok("POST", "/users", map[string]any{"email": email, "password": "a long password 1"})
	var user struct{ ID string }
	_ = json.Unmarshal(u, &user)
	c.ok("POST", "/access", map[string]any{"user": user.ID, "policy": p.ID})
	_, tok, err := svc.CreateToken(context.Background(), user.ID, auth.TokenRequest{Name: "t", Surfaces: allSurfaces})
	if err != nil {
		t.Fatal(err)
	}
	return client{t, c.url, tok}, user.ID
}

func waitMail(t *testing.T, to string, n int) []string {
	t.Helper()
	for i := 0; i < 50; i++ {
		var bodies []string
		for _, m := range testMail.Sent() {
			if m.To == to {
				bodies = append(bodies, m.Subject+"\n"+m.Text)
			}
		}
		if len(bodies) >= n {
			return bodies
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no mail for %s", to)
	return nil
}

// TestAccountability: activity and revisions in the write's transaction,
// field-filtered revisions, comments with mentions, notifications.
func TestAccountability(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "pages", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"}, map[string]any{"field": "secret", "type": "string"},
	}})
	c.ok("POST", "/items/pages", map[string]any{"title": "v1", "secret": "s1"})
	c.ok("PATCH", "/items/pages/1", map[string]any{"title": "v2"})
	c.ok("PATCH", "/items/pages/1", map[string]any{}) // no-op: no revision
	revs := c.ok("GET", "/items/pages/1/revisions", nil)
	var list []struct {
		Action string
		Data   map[string]any
		Delta  map[string]any
		User   struct{ Name *string }
	}
	_ = json.Unmarshal(revs, &list)
	if len(list) != 2 || list[0].Action != "update" || list[0].Delta["title"] != "v2" || len(list[0].Delta) != 1 || list[1].Action != "create" ||
		list[0].Data["secret"] != "s1" {
		t.Fatalf("revisions: %s", revs)
	}
	// A reader without the secret field sees revisions without it.
	reader, readerID := userClient(t, c, svc, "reader@example.com", []map[string]any{{"collection": "pages", "action": "read", "fields": []string{"id", "title"}}})
	var rl []struct{ Data map[string]any }
	_ = json.Unmarshal(reader.ok("GET", "/items/pages/1/revisions", nil), &rl)
	if len(rl) != 2 || rl[0].Data["secret"] != nil || rl[0].Data["title"] != "v2" {
		t.Errorf("filtered revisions: %+v", rl)
	}
	outsider, _ := userClient(t, c, svc, "outsider@example.com", nil)
	if s, _, _ := outsider.do("GET", "/items/pages/1/revisions", nil); s != 404 {
		t.Errorf("revisions of an unreadable item: %d", s)
	}
	// Credentials never reach revisions.
	c.ok("PATCH", "/users/"+readerID, map[string]any{"password": "changed password 22", "first_name": "Rita"})
	if got := string(c.ok("GET", "/revisions?filter[collection][_eq]=tsuzuri_users&fields=data", nil)); strings.Contains(got, "argon2") || strings.Contains(got, "tfa_secret") {
		t.Errorf("credentials in revisions: %s", got)
	}
	if got := c.ok("GET", "/activity?filter[collection][_eq]=pages&fields=action&sort=id", nil); !sameJSONText(got, `[{"action":"create"},{"action":"update"}]`) {
		t.Errorf("activity: %s", got)
	}
	if s, _, _ := c.do("POST", "/activity", map[string]any{"action": "create", "collection": "x", "item": "1"}); s != 405 && s != 404 {
		t.Errorf("activity is written only by the system: %d", s)
	}

	// Comments with a mention: the reader gets a notification (and an
	// email); the outsider, who can't read the item, gets nothing.
	c.ok("PATCH", "/users/"+readerID, map[string]any{"email_notifications": true})
	comment := "Please review @" + readerID + " (and @" + outsiderID(t, c) + ")"
	c.ok("POST", "/items/pages/1/comments", map[string]any{"comment": comment})
	got := reader.ok("GET", "/items/pages/1/comments", nil)
	if !strings.Contains(string(got), "Please review") {
		t.Errorf("comments: %s", got)
	}
	notes := reader.ok("GET", "/notifications?fields=subject,collection,item,status", nil)
	if !strings.Contains(string(notes), "mentioned you") || !strings.Contains(string(notes), `"item":"1"`) {
		t.Errorf("notification: %s", notes)
	}
	waitMail(t, "reader@example.com", 1)
	if n := outsider.ok("GET", "/notifications", nil); string(n) != "[]" {
		t.Errorf("outsider notified: %s", n)
	}
	var notesList []struct{ ID json.Number }
	_ = json.Unmarshal(reader.ok("GET", "/notifications?fields=id", nil), &notesList)
	reader.ok("PATCH", "/notifications/"+notesList[0].ID.String(), map[string]any{"status": "archived"})
	if s, _, _ := outsider.do("PATCH", "/notifications/"+notesList[0].ID.String(), map[string]any{"status": "inbox"}); s == 200 {
		t.Error("someone else's notification updated")
	}
	// Only the author edits or deletes a comment.
	var comments []struct{ ID string }
	_ = json.Unmarshal(got, &comments)
	if s, _, _ := reader.do("DELETE", "/comments/"+comments[0].ID, nil); s != 404 {
		t.Errorf("deleting someone else's comment: %d", s)
	}
	c.ok("PATCH", "/comments/"+comments[0].ID, map[string]any{"comment": "Edited"})
	c.ok("DELETE", "/comments/"+comments[0].ID, nil)
}

func outsiderID(t *testing.T, c client) string {
	var u []struct{ ID string }
	_ = json.Unmarshal(c.ok("GET", "/users?filter[email][_eq]=outsider@example.com&fields=id", nil), &u)
	return u[0].ID
}

// TestShares: links with password, window and max uses, read as the
// creator; only callers with share permission create them.
func TestShares(t *testing.T) {
	c, svc := admin(t)
	c.ok("POST", "/collections", map[string]any{"collection": "docs", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "title", "type": "string"},
	}})
	c.ok("POST", "/items/docs", map[string]any{"title": "Plan"})
	created := c.ok("POST", "/shares", map[string]any{"collection": "docs", "item": "1", "name": "Plan for review", "password": "open sesame", "max_uses": 2})
	var share struct{ ID, URL string }
	_ = json.Unmarshal(created, &share)
	if !strings.HasPrefix(share.URL, "http://studio.test/admin/shared/") {
		t.Errorf("share url: %s", share.URL)
	}
	anon := client{t, c.url, ""}
	if info := anon.ok("GET", "/shares/"+share.ID+"/info", nil); !sameJSONText(info, `{"name":"Plan for review","collection":"docs","password":true,"valid":true,"reason":null}`) {
		t.Errorf("info: %s", info)
	}
	if s, _, _ := anon.do("POST", "/shares/"+share.ID+"/view", map[string]any{"password": "wrong"}); s != 401 {
		t.Errorf("wrong password: %d", s)
	}
	for i := 0; i < 2; i++ {
		if v := anon.ok("POST", "/shares/"+share.ID+"/view", map[string]any{"password": "open sesame"}); !strings.Contains(string(v), `"title":"Plan"`) {
			t.Fatalf("view: %s", v)
		}
	}
	if s, _, msg := anon.do("POST", "/shares/"+share.ID+"/view", map[string]any{"password": "open sesame"}); s != 410 || !strings.Contains(msg, "used up") {
		t.Errorf("max uses: %d %s", s, msg)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	expired := c.ok("POST", "/shares", map[string]any{"collection": "docs", "item": "1", "date_end": past})
	_ = json.Unmarshal(expired, &share)
	if s, _, msg := anon.do("POST", "/shares/"+share.ID+"/view", nil); s != 410 || !strings.Contains(msg, "expired") {
		t.Errorf("expired: %d %s", s, msg)
	}
	reader, _ := userClient(t, c, svc, "r@example.com", []map[string]any{{"collection": "docs", "action": "read", "fields": []string{"*"}}})
	if s, _, _ := reader.do("POST", "/shares", map[string]any{"collection": "docs", "item": "1"}); s != 403 {
		t.Errorf("share without permission: %d", s)
	}
	sharer, _ := userClient(t, c, svc, "s@example.com", []map[string]any{
		{"collection": "docs", "action": "read", "fields": []string{"id"}}, {"collection": "docs", "action": "share", "fields": []string{"*"}}})
	sh := sharer.ok("POST", "/shares", map[string]any{"collection": "docs", "item": "1"})
	_ = json.Unmarshal(sh, &share)
	// Read as the creator: only the fields they can read.
	if v := anon.ok("POST", "/shares/"+share.ID+"/view", nil); strings.Contains(string(v), "Plan") {
		t.Errorf("share widened access: %s", v)
	}
	if list := sharer.ok("GET", "/items/docs/1/shares", nil); strings.Count(string(list), `"id"`) != 1 {
		t.Errorf("own shares only: %s", list)
	}
	if s, _, _ := reader.do("DELETE", "/shares/"+share.ID, nil); s != 404 {
		t.Errorf("revoking someone else's share: %d", s)
	}
	sharer.ok("DELETE", "/shares/"+share.ID, nil)
}

// TestPasswordResetAndInvite: one-time links by email; the same answer for
// unknown addresses; links work once.
func TestPasswordResetAndInvite(t *testing.T) {
	c, _ := admin(t)
	anon := client{t, c.url, ""}
	token := regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)

	anon.ok("POST", "/auth/password/request", map[string]any{"email": "nobody@example.com"})
	anon.ok("POST", "/auth/password/request", map[string]any{"email": "ADMIN@example.com"})
	mails := waitMail(t, "admin@example.com", 1)
	tok, _ := url.QueryUnescape(token.FindStringSubmatch(mails[len(mails)-1])[1])
	if s, _, _ := anon.do("POST", "/auth/password/reset", map[string]any{"token": tok, "password": "short"}); s != 400 {
		t.Errorf("weak password: %d", s)
	}
	// A failed attempt used the link up: ask again.
	anon.ok("POST", "/auth/password/request", map[string]any{"email": "admin@example.com"})
	mails = waitMail(t, "admin@example.com", 2)
	tok, _ = url.QueryUnescape(token.FindStringSubmatch(mails[len(mails)-1])[1])
	anon.ok("POST", "/auth/password/reset", map[string]any{"token": tok, "password": "a brand new password 9"})
	if s, _, _ := anon.do("POST", "/auth/password/reset", map[string]any{"token": tok, "password": "another password 99"}); s != 400 {
		t.Errorf("reused link: %d", s)
	}
	if s, _, _ := anon.do("POST", "/auth/login", map[string]any{"email": "admin@example.com", "password": "a brand new password 9"}); s != 200 {
		t.Errorf("login after reset: %d", s)
	}

	// Invite: the user exists as invited, can't sign in, accepts, signs in.
	c.ok("POST", "/users/invite", map[string]any{"email": "new@example.com"})
	inv := waitMail(t, "new@example.com", 1)
	if s, _, _ := anon.do("POST", "/auth/login", map[string]any{"email": "new@example.com", "password": "anything goes 123"}); s != 401 {
		t.Errorf("invited user signs in: %d", s)
	}
	itok, _ := url.QueryUnescape(token.FindStringSubmatch(inv[0])[1])
	anon.ok("POST", "/users/invite/accept", map[string]any{"token": itok, "password": "welcome aboard 123"})
	if s, _, _ := anon.do("POST", "/auth/login", map[string]any{"email": "new@example.com", "password": "welcome aboard 123"}); s != 200 {
		t.Errorf("login after accepting: %d", s)
	}
	if s, _, _ := anon.do("POST", "/users/invite", map[string]any{"email": "x@example.com"}); s != 401 && s != 403 {
		t.Errorf("anonymous invite: %d", s)
	}
}

// TestLogStream: admins only; the backlog arrives first.
func TestLogStream(t *testing.T) {
	c, svc := admin(t)
	zap.New(testLogs).Info("http request", zap.String("route", "/api/v1/items/*"), zap.Int("status", 200))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url+"/api/v1/server/logs", nil)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, _ := res.Body.Read(buf)
	res.Body.Close()
	if res.Header.Get("Content-Type") != "text/event-stream" || !strings.Contains(string(buf[:n]), `"route":"/api/v1/items/*"`) {
		t.Errorf("stream: %v %s", res.Header, buf[:n])
	}
	other, _ := userClient(t, c, svc, "x@example.com", nil)
	if s, _, _ := other.do("GET", "/server/logs", nil); s != 403 {
		t.Errorf("non-admin log stream: %d", s)
	}
}

// TestConcurrentWritesSmallPool: writes record activity inside their
// transaction without asking the pool for a second connection, so a small
// pool can't deadlock under concurrent writes.
func TestConcurrentWritesSmallPool(t *testing.T) {
	ctx := context.Background()
	name := testpg.Database(t)
	cfg, _ := pgxpool.ParseConfig(testpg.URL(name))
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	srv, svc := server(t, pool)
	id, _ := svc.Bootstrap(ctx, "admin@example.com", "correct horse battery staple")
	_, tok, _ := svc.CreateToken(ctx, id, auth.TokenRequest{Name: "c"})
	c := client{t, srv.URL, tok}
	c.ok("POST", "/collections", map[string]any{"collection": "counters", "schema": map[string]any{}, "fields": []any{
		map[string]any{"field": "id", "type": "integer", "schema": map[string]any{"is_primary_key": true, "has_auto_increment": true}},
		map[string]any{"field": "n", "type": "integer"},
	}})
	done := make(chan int, 12)
	for i := 0; i < 12; i++ {
		go func(i int) {
			s, _, _ := c.do("POST", "/items/counters", map[string]any{"n": i})
			done <- s
		}(i)
	}
	timeout := time.After(20 * time.Second)
	for i := 0; i < 12; i++ {
		select {
		case s := <-done:
			if s != 200 {
				t.Errorf("write %d: %d", i, s)
			}
		case <-timeout:
			t.Fatal("concurrent writes deadlocked on a small pool")
		}
	}
}
