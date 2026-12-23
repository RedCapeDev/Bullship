package server

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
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
