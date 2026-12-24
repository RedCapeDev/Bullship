package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
)

func ofrepDo(t *testing.T, srv *httptest.Server, path, body string, hdr map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, strings.TrimSpace(string(b))
}

func ofrepObject(t *testing.T, header http.Header, body string) map[string]any {
	t.Helper()
	if ct := header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q, body %s", ct, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return out
}

func ofrepSetup(t *testing.T) (*App, *httptest.Server, string) {
	t.Helper()
	app, srv := newTestApp(t)
	put(t, srv, "/api/projects/other", `{"name":"Other"}`)
	for key, project := range map[string]string{"b-off": "", "a-rules": "", "c-split": "", "d-hidden": "other", "e-null": "", "f-object": ""} {
		put(t, srv, "/api/flags/"+key, `{"project":"`+project+`"}`)
	}
	put(t, srv, "/api/environments/production/flags/b-off", `{"enabled":false,"default":"off"}`)
	put(t, srv, "/api/environments/production/flags/a-rules", `{"enabled":true,"default":1.5,"rules":[
		{"conditions":[{"attr":"userId","op":"eq","value":"u1"}],"value":7},
		{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":8}]}`)
	put(t, srv, "/api/environments/production/flags/c-split", `{"enabled":true,"default":false,"rules":[
		{"conditions":[{"attr":"plan","op":"eq","value":"v"}],"variants":[{"value":"x","weight":0},{"value":"y","weight":1000}]},
		{"conditions":[],"rollout":{"percent":100},"value":true}]}`)
	put(t, srv, "/api/environments/production/flags/e-null", `{"enabled":true,"default":null}`)
	put(t, srv, "/api/environments/production/flags/f-object", `{"enabled":true,"default":{"n":1}}`)
	return app, srv, mkKey(t, srv, `{"name":"k","type":"client","env":"production","projects":["default"]}`)
}

func TestOFREPEvaluate(t *testing.T) {
	_, srv, key := ofrepSetup(t)
	auth := map[string]string{"Authorization": "Bearer " + key}
	for _, tc := range []struct{ flag, context, want string }{
		{"a-rules", `{"targetingKey":"u1"}`, `{"key":"a-rules","value":7,"reason":"TARGETING_MATCH","variant":"rule-0"}`},
		{"a-rules", `{"targetingKey":"u1","userId":"u2","country":"PL"}`, `{"key":"a-rules","value":8,"reason":"TARGETING_MATCH","variant":"rule-1"}`},
		{"a-rules", `{"targetingKey":"u1","userId":null}`, `{"key":"a-rules","value":1.5,"reason":"STATIC","variant":"default"}`},
		{"a-rules", `{}`, `{"key":"a-rules","value":1.5,"reason":"STATIC","variant":"default"}`},
		{"b-off", `{}`, `{"key":"b-off","value":"off","reason":"DISABLED","variant":"default"}`},
		{"c-split", `{"targetingKey":"u1","plan":"v"}`, `{"key":"c-split","value":"y","reason":"SPLIT","variant":"rule-0-variant-1"}`},
		{"c-split", `{"targetingKey":"u1"}`, `{"key":"c-split","value":true,"reason":"SPLIT","variant":"rule-1"}`},
		{"e-null", `{}`, `{"key":"e-null","reason":"STATIC","variant":"default"}`},
		{"f-object", `{}`, `{"key":"f-object","value":{"n":1},"reason":"STATIC","variant":"default"}`},
	} {
		code, header, body := ofrepDo(t, srv, ofrepFlagsPath+"/"+tc.flag, `{"context":`+tc.context+`}`, auth)
		ofrepObject(t, header, body)
		if code != 200 || body != tc.want {
			t.Errorf("%s %s: %d %s", tc.flag, tc.context, code, body)
		}
	}
}

func TestOFREPErrors(t *testing.T) {
	_, srv, key := ofrepSetup(t)
	auth := map[string]string{"X-API-Key": key}

	for _, tc := range []struct{ body, code string }{
		{`{`, "PARSE_ERROR"},
		{`nonsense`, "PARSE_ERROR"},
		{`[1]`, "PARSE_ERROR"},
		{`{"context":{"a":"` + strings.Repeat("x", 1<<20) + `"}}`, "PARSE_ERROR"},
		{``, "INVALID_CONTEXT"},
		{`null`, "INVALID_CONTEXT"},
		{`{}`, "INVALID_CONTEXT"},
		{`{"Context":{}}`, "INVALID_CONTEXT"},
		{`{"context":null}`, "INVALID_CONTEXT"},
		{`{"context":[]}`, "INVALID_CONTEXT"},
		{`{"context":"a"}`, "INVALID_CONTEXT"},
	} {
		for path, flag := range map[string]any{ofrepFlagsPath: nil, ofrepFlagsPath + "/a-rules": "a-rules"} {
			code, header, body := ofrepDo(t, srv, path, tc.body, auth)
			out := ofrepObject(t, header, body)
			if code != 400 || out["errorCode"] != tc.code || out["key"] != flag {
				t.Errorf("%s %.40s: %d %s", path, tc.body, code, body)
			}
		}
	}

	code, header, hidden := ofrepDo(t, srv, ofrepFlagsPath+"/d-hidden", `{"context":{}}`, auth)
	out := ofrepObject(t, header, hidden)
	if code != 404 || out["errorCode"] != "FLAG_NOT_FOUND" || out["key"] != "d-hidden" {
		t.Fatalf("hidden: %d %s", code, hidden)
	}
	code, _, unknown := ofrepDo(t, srv, ofrepFlagsPath+"/z-hidden", `{"context":{}}`, auth)
	if code != 404 || unknown != strings.ReplaceAll(hidden, "d-hidden", "z-hidden") {
		t.Fatalf("unknown %d %s, hidden %s", code, unknown, hidden)
	}
}

func TestOFREPAuth(t *testing.T) {
	app, srv, client := ofrepSetup(t)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	admin := mkKey(t, srv, `{"name":"a","type":"admin"}`)
	session, _ := sessionToken(t, app, "admin")
	for _, path := range []string{ofrepFlagsPath, ofrepFlagsPath + "/a-rules", ofrepFlagsPath + "/stream"} {
		for name, tc := range map[string]struct {
			hdr   map[string]string
			query string
			want  int
		}{
			"none":          {nil, "", 401},
			"unknown":       {map[string]string{"X-API-Key": "nope"}, "", 401},
			"query client":  {nil, "?key=" + client, 401},
			"query server":  {nil, "?key=" + server, 401},
			"bad session":   {map[string]string{"Cookie": "bullship_session=nope"}, "", 401},
			"admin token":   {map[string]string{"Authorization": "Bearer " + testAdminToken}, "", 403},
			"admin key":     {map[string]string{"X-API-Key": admin}, "", 403},
			"session":       {map[string]string{"Cookie": "bullship_session=" + session}, "", 403},
			"bearer server": {map[string]string{"Authorization": "Bearer " + server}, "", 200},
			"bearer client": {map[string]string{"Authorization": "Bearer " + client}, "", 200},
			"header server": {map[string]string{"X-API-Key": server}, "", 200},
			"header client": {map[string]string{"X-API-Key": client}, "", 200},
			"basic and key": {map[string]string{"Authorization": "Basic eDp5", "X-API-Key": client}, "", 200},
			"bearer wins":   {map[string]string{"Authorization": "Bearer nope", "X-API-Key": client}, "", 401},
		} {
			code, header, body := ofrepDo(t, srv, path+tc.query, `{"context":{}}`, tc.hdr)
			want := tc.want
			if want == 200 && strings.HasSuffix(path, "/stream") {
				want = 404
			}
			if code != want {
				t.Errorf("%s %s: %d %s", path, name, code, body)
				continue
			}
			if code == 401 || code == 403 {
				out := ofrepObject(t, header, body)
				if details, _ := out["errorDetails"].(string); details == "" || len(out) != 1 {
					t.Errorf("%s %s: %s", path, name, body)
				}
			}
		}
	}
	if code, body := doAs(t, srv, "", "GET", "/api/environments/production/config", ""); code != 401 {
		t.Fatalf("config %d %s", code, body)
	}
	res := rawReq(t, srv, "GET", "/api/environments/production/config", "", map[string]string{"X-API-Key": server})
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("X-API-Key outside OFREP: %d", res.StatusCode)
	}
}

func TestOFREPEvaluateBulk(t *testing.T) {
	app, srv, key := ofrepSetup(t)
	auth := map[string]string{"Authorization": "Bearer " + key}
	app.counters.Swap()

	code, header, body := ofrepDo(t, srv, ofrepFlagsPath, `{"context":{"targetingKey":"u1"}}`, auth)
	out := ofrepObject(t, header, body)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var keys []string
	for _, item := range out["flags"].([]any) {
		flag := item.(map[string]any)
		if flag["reason"] == nil || flag["variant"] == nil {
			t.Fatalf("missing fields %v", flag)
		}
		keys = append(keys, flag["key"].(string))
	}
	if want := []string{"a-rules", "b-off", "c-split", "e-null", "f-object"}; !slices.Equal(keys, want) {
		t.Fatalf("keys %v", keys)
	}
	etag := header.Get("ETag")
	if len(etag) < 3 || etag[0] != '"' || etag[len(etag)-1] != '"' {
		t.Fatalf("etag %q", etag)
	}

	for _, match := range []string{etag, "W/" + etag, `"old", ` + etag} {
		auth["If-None-Match"] = match
		code, header, body = ofrepDo(t, srv, ofrepFlagsPath, `{"context":{"targetingKey":"u1"}}`, auth)
		if code != 304 || body != "" || header.Get("ETag") != etag {
			t.Fatalf("%s: %d %q %q", match, code, body, header.Get("ETag"))
		}
	}
	counts := app.counters.Swap()
	if n := counts[counterKey{"production", "a-rules", "rule:0"}]; n != 4 {
		t.Fatalf("counted %d: %v", n, counts)
	}
	if len(counts) != 5 {
		t.Fatalf("counts %v", counts)
	}
	if clients := app.clients.List(); len(clients) != 1 || clients[0].RequestsLastHour != 4 {
		t.Fatalf("clients %+v", clients)
	}

	auth["If-None-Match"] = etag
	code, header, _ = ofrepDo(t, srv, ofrepFlagsPath, `{"context":{"targetingKey":"u2"}}`, auth)
	if code != 200 || header.Get("ETag") == etag {
		t.Fatalf("context change: %d %q", code, header.Get("ETag"))
	}
	put(t, srv, "/api/environments/production/flags/b-off", `{"enabled":false,"default":"changed"}`)
	code, header, body = ofrepDo(t, srv, ofrepFlagsPath, `{"context":{"targetingKey":"u1"}}`, auth)
	if code != 200 || header.Get("ETag") == etag || !strings.Contains(body, "changed") {
		t.Fatalf("flag change: %d %s", code, body)
	}

	app.counters.Swap()
	ofrepDo(t, srv, ofrepFlagsPath+"/b-off", `{"context":{}}`, map[string]string{"X-API-Key": key})
	if counts := app.counters.Swap(); counts[counterKey{"production", "b-off", "disabled"}] != 1 || len(counts) != 1 {
		t.Fatalf("single counts %v", counts)
	}

	empty := mkKey(t, srv, `{"name":"e","type":"client","env":"production","projects":["nothing"]}`)
	code, _, body = ofrepDo(t, srv, ofrepFlagsPath, `{"context":{}}`, map[string]string{"X-API-Key": empty})
	if code != 200 || body != `{"flags":[]}` {
		t.Fatalf("empty: %d %s", code, body)
	}
}

func TestOFREPCORS(t *testing.T) {
	_, srv := newTestApp(t, func(c *config.Config) { c.CORSOrigins = []string{"https://app.example"} })
	key := mkKey(t, srv, `{"name":"k","type":"client","env":"production"}`)
	origin := map[string]string{"Origin": "https://app.example"}
	for _, path := range []string{ofrepFlagsPath, ofrepFlagsPath + "/x"} {
		res := rawReq(t, srv, "OPTIONS", path, "", origin)
		res.Body.Close()
		allow := res.Header.Get("Access-Control-Allow-Headers")
		if res.StatusCode != 204 || res.Header.Get("Access-Control-Allow-Origin") != "https://app.example" {
			t.Fatalf("%s: %d %v", path, res.StatusCode, res.Header)
		}
		for _, name := range []string{"Authorization", "Content-Type", "If-None-Match", "X-API-Key"} {
			if !strings.Contains(allow, name) {
				t.Fatalf("%s: allow-headers %q", path, allow)
			}
		}
	}
	hdr := map[string]string{"Origin": "https://app.example", "X-API-Key": key}
	_, header, _ := ofrepDo(t, srv, ofrepFlagsPath, `{"context":{}}`, hdr)
	hdr["If-None-Match"] = header.Get("ETag")
	code, header, _ := ofrepDo(t, srv, ofrepFlagsPath, `{"context":{}}`, hdr)
	if code != 304 || header.Get("Access-Control-Allow-Origin") == "" || !strings.Contains(header.Get("Access-Control-Expose-Headers"), "ETag") {
		t.Fatalf("%d %v", code, header)
	}
	code, header, _ = ofrepDo(t, srv, ofrepFlagsPath, `{"context":{}}`, map[string]string{"Origin": "https://evil.example", "X-API-Key": key})
	if code != 200 || header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign origin: %d %v", code, header)
	}
}
