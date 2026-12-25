package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/store"
)

func TestPasswordLoginSessionLogout(t *testing.T) {
	app, srv := newTestApp(t)
	_, err := app.authz.CreateUser(t.Context(), "admin@example.com", "Admin", "correct horse", "admin")
	if err != nil {
		t.Fatal(err)
	}

	jar, _ := cookiejar.New(nil)
	client := *srv.Client()
	client.Jar = jar
	base, _ := url.Parse(srv.URL)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/login", strings.NewReader(`{"email":"admin@example.com","password":"correct horse"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("login status = %d", res.StatusCode)
	}
	if len(jar.Cookies(base)) == 0 {
		t.Fatal("login did not set session cookie")
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "Admin") {
		t.Fatalf("me status=%d body=%s", res.StatusCode, body)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/auth/logout", nil)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == 200 {
		t.Fatal("me succeeded after logout")
	}
}

func TestLoginAnswersTooManyRequests(t *testing.T) {
	_, srv := newTestApp(t)
	for i := range 11 {
		res, err := srv.Client().Post(srv.URL+"/api/auth/login", "application/json", strings.NewReader(`{"email":"u@example.com","password":"wrong password"}`))
		mustNil(t, err)
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if i < 10 {
			if res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("attempt %d: %d %s", i, res.StatusCode, body)
			}
			continue
		}
		if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); res.StatusCode != http.StatusTooManyRequests || err != nil || seconds < 1 || seconds > 900 {
			t.Fatalf("%d %s, Retry-After %q", res.StatusCode, body, res.Header.Get("Retry-After"))
		}
	}
	if code, _ := do(t, srv, "GET", "/api/flags", ""); code != http.StatusOK {
		t.Fatalf("admin token: %d", code)
	}
}

func TestChangeOwnPassword(t *testing.T) {
	a, srv := newTestApp(t)
	const first, second = "correct-horse-battery", "another-horse-battery"
	viewer, id := newUser(t, a, "viewer@example.com", "viewer")
	other, _, err := a.authz.Login(bg, "viewer@example.com", first, "127.0.0.1", "other")
	mustNil(t, err)
	bystander, _ := newUser(t, a, "bystander@example.com", "viewer")
	change := func(session, current, next string) (int, string) {
		return doUser(t, srv, session, "POST", "/api/auth/password", fmt.Sprintf(`{"current_password":%q,"new_password":%q}`, current, next))
	}
	for name, tt := range map[string]struct {
		current, next string
		want          int
	}{
		"wrong current password": {"wrong password", second, 403},
		"short new password":     {first, "short", 400},
	} {
		if code, body := change(viewer, tt.current, tt.next); code != tt.want {
			t.Errorf("%s: %d %s, want %d", name, code, body, tt.want)
		}
	}
	if code, body := do(t, srv, "POST", "/api/auth/password", `{"current_password":"`+first+`","new_password":"`+second+`"}`); code != 403 {
		t.Errorf("admin key: %d %s, want 403", code, body)
	}
	if code, _ := doUser(t, srv, other, "GET", "/api/flags", ""); code != 200 {
		t.Fatalf("a refused change ended a session: %d", code)
	}
	stream, cancel := openSSE(t, srv, "/api/environments/production/config/stream", testAdminToken)
	defer cancel()
	if ev, _, err := readEvent(t, stream); err != nil || ev != "config" {
		t.Fatalf("stream: %q %v", ev, err)
	}

	req, err := http.NewRequest("POST", srv.URL+"/api/auth/password", strings.NewReader(`{"current_password":"`+first+`","new_password":"`+second+`"}`))
	mustNil(t, err)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: viewer})
	res, err := srv.Client().Do(req)
	mustNil(t, err)
	res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) != 1 {
		t.Fatalf("change: %d, cookies %v", res.StatusCode, res.Cookies())
	}
	put(t, srv, "/api/flags/after", `{}`)
	if ev, _, err := readEvent(t, stream); err != nil || ev != "config" {
		t.Errorf("a viewer's new password ended an SDK stream: %q %v", ev, err)
	}
	for name, tt := range map[string]struct {
		session string
		want    int
	}{
		"new session": {res.Cookies()[0].Value, 200}, "old session": {viewer, 401}, "other session": {other, 401}, "other user": {bystander, 200},
	} {
		if code, _ := doUser(t, srv, tt.session, "GET", "/api/flags", ""); code != tt.want {
			t.Errorf("%s: %d, want %d", name, code, tt.want)
		}
	}
	if _, _, err := a.authz.Login(bg, "viewer@example.com", first, "127.0.0.1", ""); !errors.Is(err, auth.ErrUnauthorized) {
		t.Errorf("the old password still works: %v", err)
	}
	if _, u, err := a.authz.Login(bg, "viewer@example.com", second, "127.0.0.1", ""); err != nil || u.ID != id || u.RootRole != "viewer" {
		t.Errorf("sign in with the new password: %+v %v", u, err)
	}
	events, err := a.store.Events(store.EventQuery{Type: "user.updated"})
	if err != nil || len(events) != 1 || events[0].Target != "viewer@example.com" {
		t.Errorf("audit events: %+v %v", events, err)
	}
}

func TestChangeOwnPasswordIsThrottled(t *testing.T) {
	a, srv := newTestApp(t)
	session, _ := newUser(t, a, "u@example.com", "viewer")
	body := func(current string) string {
		return `{"current_password":"` + current + `","new_password":"another-horse-battery"}`
	}
	for i := range 10 {
		if code, out := doUser(t, srv, session, "POST", "/api/auth/password", body("wrong password")); code != 403 {
			t.Fatalf("attempt %d: %d %s", i, code, out)
		}
	}
	if code, out := doUser(t, srv, session, "POST", "/api/auth/password", body("correct-horse-battery")); code != 429 {
		t.Fatalf("after 10 wrong passwords: %d %s, want 429", code, out)
	}
	failed := 0
	for _, e := range a.authz.LoginEvents(100) {
		if !e.OK && e.Reason == "wrong current password" && e.Email == "u@example.com" {
			failed++
		}
	}
	if failed != 10 {
		t.Fatalf("%d wrong passwords in the sign-in history, want 10", failed)
	}
}

func TestChangeOwnPasswordNeedsAPassword(t *testing.T) {
	a, srv := newTestApp(t)
	u, err := a.authz.CreateUser(bg, "sso@example.com", "SSO", "", "viewer")
	mustNil(t, err)
	session, err := a.authz.CreateSession(bg, u.ID, "127.0.0.1", "test")
	mustNil(t, err)
	if code, out := doUser(t, srv, session, "POST", "/api/auth/password", `{"current_password":"","new_password":"another-horse-battery"}`); code != 400 || !strings.Contains(out, "no password") {
		t.Fatalf("%d %s, want 400", code, out)
	}
}

func TestAuthMethods(t *testing.T) {
	for issuer, want := range map[string]string{"": `{"oidc":false}`, "https://login.example.test": `{"oidc":true}`} {
		_, srv := newTestApp(t, func(c *config.Config) { c.OIDIssuer = issuer })
		if code, body := doAs(t, srv, "", "GET", "/api/auth/methods", ""); code != http.StatusOK || strings.TrimSpace(body) != want {
			t.Errorf("issuer %q: %d %s, want %s", issuer, code, body, want)
		}
	}
}
