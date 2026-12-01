//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"tsuzuri/internal/api"
)

// A session cookie that no longer resolves (signed out, revoked, or from a
// recreated database) is cleared and the request goes on as anonymous, so
// the studio can still reach the sign-in page. Bearer tokens keep their 401.
func TestStaleSessionCookie(t *testing.T) {
	c, _ := admin(t)
	send := func(method, path, body, cookie string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, c.url+"/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://studio.test") // the test server's public origin
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: api.SessionCookie, Value: cookie})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	cleared := func(res *http.Response) bool {
		for _, ck := range res.Cookies() {
			if ck.Name == api.SessionCookie && ck.MaxAge < 0 {
				return true
			}
		}
		return false
	}
	login := `{"email":"admin@example.com","password":"correct horse battery staple","mode":"session"}`

	// A real session, then signed out: the cookie is now revoked.
	res := send("POST", "/auth/login", login, "")
	var session string
	for _, ck := range res.Cookies() {
		if ck.Name == api.SessionCookie {
			session = ck.Value
		}
	}
	if res.StatusCode != 200 || session == "" {
		t.Fatalf("session login: %d", res.StatusCode)
	}
	if res := send("GET", "/users/me", "", session); res.StatusCode != 200 {
		t.Fatalf("me with session: %d", res.StatusCode)
	}
	if res := send("POST", "/auth/logout", `{"mode":"session"}`, session); res.StatusCode >= 300 {
		t.Fatalf("logout: %d", res.StatusCode)
	}

	for _, stale := range []string{session, "never-issued"} {
		if res := send("GET", "/server/info", "", stale); res.StatusCode != 200 || !cleared(res) {
			t.Errorf("server info with a stale cookie: %d, cleared %v", res.StatusCode, cleared(res))
		}
		if res := send("GET", "/users/me", "", stale); res.StatusCode != 401 && res.StatusCode != 403 {
			t.Errorf("me with a stale cookie: %d", res.StatusCode)
		}
		if res := send("POST", "/auth/login", login, stale); res.StatusCode != 200 {
			t.Errorf("login with a stale cookie: %d", res.StatusCode)
		}
	}

	// A bad bearer token is still refused, cookie or not.
	req, _ := http.NewRequest("GET", c.url+"/api/v1/server/info", nil)
	req.Header.Set("Authorization", "Bearer tsz_nope_nope")
	req.AddCookie(&http.Cookie{Name: api.SessionCookie, Value: "never-issued"})
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 401 {
		t.Errorf("bad bearer: %v %v", res.StatusCode, err)
	}
}
