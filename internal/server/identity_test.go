package server

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/config"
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

func TestAuthMethods(t *testing.T) {
	for issuer, want := range map[string]string{"": `{"oidc":false}`, "https://login.example.test": `{"oidc":true}`} {
		_, srv := newTestApp(t, func(c *config.Config) { c.OIDIssuer = issuer })
		if code, body := doAs(t, srv, "", "GET", "/api/auth/methods", ""); code != http.StatusOK || strings.TrimSpace(body) != want {
			t.Errorf("issuer %q: %d %s, want %s", issuer, code, body, want)
		}
	}
}
