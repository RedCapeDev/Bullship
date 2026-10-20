package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func createKey(t *testing.T, srv *httptest.Server, body string) string {
	t.Helper()
	code, resp := do(t, srv, "POST", "/api/api-keys", body)
	if code != 200 {
		t.Fatalf("POST /api/api-keys: %d %s", code, resp)
	}
	var out struct{ Token string }
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		t.Fatal(err)
	}
	return out.Token
}

func TestCreateKeyTokenShape(t *testing.T) {
	a, srv := newTestApp(t)
	code, body := do(t, srv, "POST", "/api/api-keys", `{"name":"be","type":"server","env":"production"}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var out struct {
		Key   APIKey
		Token string
	}
	json.Unmarshal([]byte(body), &out)
	if !regexp.MustCompile(`^bs_server_[a-z2-7]{26}$`).MatchString(out.Token) {
		t.Fatal(out.Token)
	}
	if !strings.HasPrefix(out.Token, out.Key.Prefix) || len(out.Key.Prefix) != len("bs_server_")+4 {
		t.Fatal(out.Key.Prefix)
	}
	_, list := do(t, srv, "GET", "/api/api-keys", "")
	if strings.Contains(list, out.Token) {
		t.Fatal("list leaks token")
	}
	var h string
	a.db.QueryRow(`SELECT hash FROM api_keys WHERE id=?`, out.Key.ID).Scan(&h)
	sum := sha256.Sum256([]byte(out.Token))
	if h != hex.EncodeToString(sum[:]) {
		t.Fatalf("stored %q", h)
	}
}

func TestAuthStatusMatrix(t *testing.T) {
	_, srv := newTestApp(t)
	tok := func(typ, env string) string {
		body := fmt.Sprintf(`{"name":"k","type":"%s","env":"%s"}`, typ, env)
		return createKey(t, srv, body)
	}
	cases := []struct {
		name, token, method, path string
		want                      int
	}{
		{"admin flags", testAdminToken, "GET", "/api/flags", 200},
		{"server flags", tok("server", "production"), "GET", "/api/flags", 403},
		{"client flags", tok("client", "production"), "GET", "/api/flags", 403},
		{"client keys", tok("client", "production"), "GET", "/api/api-keys", 403},
		{"none", "", "GET", "/api/flags", 401},
		{"bogus", "bs_admin_nope", "GET", "/api/flags", 401},
		{"write without token", "", "PUT", "/api/flags/x", 401},
	}
	for _, c := range cases {
		code, _ := doAs(t, srv, c.token, c.method, c.path, "")
		if code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
	}
}

func TestRevokedKeyRejectedImmediately(t *testing.T) {
	_, srv := newTestApp(t)
	token := createKey(t, srv, `{"name":"k","type":"admin"}`)
	if code, _ := doAs(t, srv, token, "GET", "/api/flags", ""); code != 200 {
		t.Fatalf("before revoke: %d", code)
	}
	code, body := do(t, srv, "GET", "/api/api-keys", "")
	if code != 200 {
		t.Fatal(code, body)
	}
	var keys []APIKey
	json.Unmarshal([]byte(body), &keys)
	if len(keys) != 1 {
		t.Fatal(keys)
	}
	id := keys[0].ID
	if code, _ := do(t, srv, "DELETE", "/api/api-keys/"+id, ""); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := doAs(t, srv, token, "GET", "/api/flags", ""); code != 401 {
		t.Fatalf("after revoke: %d", code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/api-keys/"+id, ""); code != 200 {
		t.Fatalf("delete idempotent: %d", code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/api-keys/nope", ""); code != 404 {
		t.Fatalf("delete unknown: %d", code)
	}
}

func TestQueryKeyOnlyOnStreamRoutes(t *testing.T) {
	a, _ := newTestApp(t)
	for path, ok := range map[string]bool{
		"/api/flags?key=" + testAdminToken:                         false,
		"/api/environments/production/evaluate?key=" + testAdminToken: false,
		"/api/environments/production/stream?key=" + testAdminToken:   true,
		"/api/environments/production/config/stream?key=" + testAdminToken: true,
	} {
		_, err := a.auth.Authenticate(httptest.NewRequest("GET", "http://x"+path, nil))
		if (err == nil) != ok || (!ok && !errors.Is(err, ErrUnauthorized)) {
			t.Fatalf("%s: %v", path, err)
		}
	}
}

func TestCreateKeyValidation(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	cases := []struct {
		body string
		want int
	}{
		{`{"name":"x","type":"nope"}`, 400},
		{`{"name":"","type":"server","env":"production"}`, 400},
		{`{"name":"x","type":"server"}`, 400},
		{`{"name":"x","type":"server","env":"nope"}`, 400},
		{`{"name":"x","type":"admin","env":"production"}`, 400},
		{`{"name":"x","type":"server","env":"production","projects":["Bad Key"]}`, 400},
		{`{"name":"x","type":"server","env":"production","projects":["default"]}`, 200},
	}
	for _, c := range cases {
		code, _ := do(t, srv, "POST", "/api/api-keys", c.body)
		if code != c.want {
			t.Errorf("%s: %d, want %d", c.body, code, c.want)
		}
	}
}

func TestBootstrapAdminKey(t *testing.T) {
	db, _ := openDB(filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	// 1. env token: no stored keys, auth works.
	auth1, err := newAuth(db, "envtok")
	if err != nil {
		t.Fatal(err)
	}
	if len(auth1.Keys()) != 0 {
		t.Fatalf("keys %d", len(auth1.Keys()))
	}
	req1 := httptest.NewRequest("GET", "http://x/api/flags", nil)
	req1.Header.Set("Authorization", "Bearer envtok")
	p, err := auth1.Authenticate(req1)
	if err != nil {
		t.Fatal(err)
	}
	if p.KeyType != KeyAdmin || p.ID != "env-token" {
		t.Fatalf("%+v", p)
	}
	auth1.Close()

	// 2. no env token: creates one admin key.
	auth2, err := newAuth(db, "")
	if err != nil {
		t.Fatal(err)
	}
	keys := auth2.Keys()
	if len(keys) != 1 || keys[0].Type != KeyAdmin {
		t.Fatalf("%+v", keys)
	}
	m := regexp.MustCompile(`bs_admin_[a-z2-7]{26}`).FindString(logs.String())
	if m == "" {
		t.Fatalf("no token in logs: %q", logs.String())
	}
	req := httptest.NewRequest("GET", "http://x/api/flags", nil)
	req.Header.Set("Authorization", "Bearer "+m)
	if _, err := auth2.Authenticate(req); err != nil {
		t.Fatal(err)
	}
	auth2.Close()

	// 3. restart: still one key, no new log.
	before := logs.String()
	auth3, err := newAuth(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(auth3.Keys()) != 1 {
		t.Fatalf("keys %d", len(auth3.Keys()))
	}
	if logs.String() != before {
		t.Fatal("new log line emitted")
	}
	auth3.Close()

	// 4. revoke the only admin key and restart: a new key is created.
	id := auth3.Keys()[0].ID
	// use auth3 even though closed? Close stops flush only; RevokeKey still works.
	if err := auth3.RevokeKey(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	after := logs.String()
	auth4, err := newAuth(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(auth4.Keys()) != 2 {
		t.Fatalf("keys %d", len(auth4.Keys()))
	}
	if logs.String() == after {
		t.Fatal("no new bootstrap token logged")
	}
	auth4.Close()
}

func TestLastUsedFlushed(t *testing.T) {
	db, _ := openDB(filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	auth, err := newAuth(db, "admintok")
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	_, token, err := auth.CreateKey(context.Background(), "x", KeyServer, "production", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://x/api/environments/production/stream", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if _, err := auth.Authenticate(req); err != nil {
		t.Fatal(err)
	}
	if err := auth.flushUsed(context.Background()); err != nil {
		t.Fatal(err)
	}
	keys := auth.Keys()
	if len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("%+v", keys)
	}

	auth2, err := newAuth(db, "admintok")
	if err != nil {
		t.Fatal(err)
	}
	defer auth2.Close()
	keys2 := auth2.Keys()
	if len(keys2) != 1 || keys2[0].LastUsedAt == nil {
		t.Fatalf("%+v", keys2)
	}
}

func TestEnvBoundKeys(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	for _, typ := range []string{"server", "client"} {
		tk := mkKey(t, srv, `{"name":"k","type":"`+typ+`","env":"production"}`)
		for path, want := range map[string]int{
			"/api/environments/production/evaluate":   200,
			"/api/environments/production/evaluate/f": 200,
			"/api/environments/staging/evaluate":      403,
			"/api/environments/staging/evaluate/f":    403,
		} {
			if code, _ := doAs(t, srv, tk, "POST", path, `{}`); code != want {
				t.Fatalf("%s %s: %d", typ, path, code)
			}
		}
	}
}

func TestProjectScopedKeys(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/a", `{"name":"A"}`)
	put(t, srv, "/api/projects/b", `{"name":"B"}`)
	put(t, srv, "/api/flags/fa", `{"project":"a"}`)
	put(t, srv, "/api/flags/fb", `{"project":"b"}`)
	put(t, srv, "/api/environments/production/flags/fa", `{"enabled":true,"default":true}`)
	put(t, srv, "/api/environments/production/flags/fb", `{"enabled":true,"default":true}`)
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production","projects":["a"]}`)
	code, body := doAs(t, srv, tk, "POST", "/api/environments/production/evaluate", `{}`)
	if code != 200 || strings.TrimSpace(body) != `{"fa":true}` {
		t.Fatalf("%d %s", code, body)
	}
	code, _ = doAs(t, srv, tk, "POST", "/api/environments/production/evaluate/fa", `{}`)
	if code != 200 {
		t.Fatalf("evaluate fa: %d", code)
	}
	code, _ = doAs(t, srv, tk, "POST", "/api/environments/production/evaluate/fb", `{}`)
	if code != 404 {
		t.Fatalf("evaluate fb: %d", code)
	}

	r, cancel := openSSE(t, srv, "/api/environments/production/stream?key="+tk+"&context=%7B%7D")
	defer cancel()
	if ev, data, _ := readEvent(t, r); ev != "flags" || data != `{"fa":true}` {
		t.Fatalf("%q %q", ev, data)
	}
	put(t, srv, "/api/environments/production/flags/fb", `{"enabled":false,"default":false}`)
	noEvent(t, r, 200*time.Millisecond)
}

func TestClientKeyStreamsViaQueryKey(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production"}`)
	r, cancel := openSSE(t, srv, "/api/environments/production/stream?key="+tk+"&context=%7B%7D")
	defer cancel()
	if ev, data, _ := readEvent(t, r); ev != "flags" || data != `{"f":false}` {
		t.Fatalf("%q %q", ev, data)
	}
	if code, _ := doAs(t, srv, "", "GET", "/api/environments/production/stream?context=%7B%7D", ""); code != 401 {
		t.Fatalf("no key: %d", code)
	}
	if code, _ := doAs(t, srv, mkKey(t, srv, `{"name":"s","type":"client","env":"staging"}`), "GET", "/api/environments/production/stream?context=%7B%7D", ""); code != 403 {
		t.Fatalf("wrong env: %d", code)
	}
}

func TestCORS(t *testing.T) {
	_, srv := newTestApp(t, func(c *Config) { c.CORSOrigins = []string{"https://app.example"} })
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production"}`)
	o := map[string]string{"Origin": "https://app.example"}

	checkHeaders := func(res *http.Response, allowed bool) {
		_, has := res.Header["Access-Control-Allow-Origin"]
		if allowed && !has {
			t.Fatal("missing ACAO")
		}
		if !allowed && has {
			t.Fatal("unexpected ACAO")
		}
	}

	res := rawReq(t, srv, "OPTIONS", "/api/environments/production/evaluate", "", o)
	if res.StatusCode != 204 {
		t.Fatalf("options status %d", res.StatusCode)
	}
	checkHeaders(res, true)
	if h := res.Header.Get("Access-Control-Allow-Headers"); !strings.Contains(h, "Authorization") {
		t.Fatalf("allow-headers %q", h)
	}
	if h := res.Header.Get("Access-Control-Allow-Methods"); !strings.Contains(h, "POST") {
		t.Fatalf("allow-methods %q", h)
	}
	res.Body.Close()

	res = rawReq(t, srv, "OPTIONS", "/api/environments/production/evaluate", "", map[string]string{"Origin": "https://evil.example"})
	checkHeaders(res, false)
	res.Body.Close()

	res = rawReq(t, srv, "POST", "/api/environments/production/evaluate", tk, o)
	checkHeaders(res, true)
	res.Body.Close()

	res = rawReq(t, srv, "GET", "/api/environments/production/stream?key="+tk+"&context=%7B%7D", "", o)
	checkHeaders(res, true)
	res.Body.Close()

	res = rawReq(t, srv, "GET", "/api/flags", testAdminToken, o)
	checkHeaders(res, false)
	res.Body.Close()

	res = rawReq(t, srv, "OPTIONS", "/api/flags", testAdminToken, o)
	checkHeaders(res, false)
	res.Body.Close()
}

func TestReplyMapsAuthErrors(t *testing.T) {
	rec := httptest.NewRecorder()
	reply(rec, nil, fmt.Errorf("%w: x", ErrUnauthorized))
	if rec.Code != 401 {
		t.Fatalf("unauthorized %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	reply(rec, nil, fmt.Errorf("%w: x", ErrForbidden))
	if rec.Code != 403 {
		t.Fatalf("forbidden %d", rec.Code)
	}
}
