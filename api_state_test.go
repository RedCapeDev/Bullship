package main

import (
	"strings"
	"testing"
)

const ruleState = `{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"in","value":["PL","DE"]}],"value":true}]}`

func TestSpecExample(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/new-checkout", `{"description":"New checkout flow"}`)
	put(t, srv, "/api/environments/staging/flags/new-checkout", ruleState)
	code, body := do(t, srv, "POST", "/api/environments/staging/evaluate/new-checkout", `{"country":"PL"}`)
	if code != 200 || strings.TrimSpace(body) != `{"key":"new-checkout","value":true,"reason":"rule:0"}` {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "POST", "/api/environments/production/evaluate/new-checkout", `{"country":"PL"}`)
	if code != 200 || strings.TrimSpace(body) != `{"key":"new-checkout","value":false,"reason":"disabled"}` {
		t.Fatalf("%d %s", code, body)
	}
}

func TestPutStateResponseAndDefaults(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	code, body := do(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true}`)
	if code != 200 || strings.TrimSpace(body) != `{"enabled":true,"default":false,"rules":[]}` {
		t.Fatalf("%d %s", code, body)
	}
	_, list := do(t, srv, "GET", "/api/flags", "")
	if !strings.Contains(list, `"production":{"enabled":true,"default":false,"rules":[]}`) {
		t.Fatal(list)
	}
}

func TestEvaluateEmptyBodyAndAll(t *testing.T) {
	_, srv := newTestApp(t)
	if code, body := do(t, srv, "POST", "/api/environments/production/evaluate", ""); code != 200 || strings.TrimSpace(body) != `{}` {
		t.Fatalf("%d %s", code, body)
	}
	put(t, srv, "/api/flags/a", `{}`)
	put(t, srv, "/api/flags/b", `{}`)
	put(t, srv, "/api/environments/production/flags/b", `{"enabled":true,"default":7}`)
	code, body := do(t, srv, "POST", "/api/environments/production/evaluate", "")
	if code != 200 || strings.TrimSpace(body) != `{"a":false,"b":7}` {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "POST", "/api/environments/production/evaluate/a", "")
	if code != 200 || strings.TrimSpace(body) != `{"key":"a","value":false,"reason":"disabled"}` {
		t.Fatalf("%d %s", code, body)
	}
}

func TestStateAndEvaluateErrors(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	cases := []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "/api/environments/nope/flags/f", `{}`, 404},
		{"PUT", "/api/environments/production/flags/nope", `{}`, 404},
		{"PUT", "/api/environments/production/flags/f", `{bad`, 400},
		{"PUT", "/api/environments/production/flags/F", `{}`, 400},
		{"POST", "/api/environments/nope/evaluate", "", 404},
		{"POST", "/api/environments/nope/evaluate/f", "", 404},
		{"POST", "/api/environments/production/evaluate/missing", "", 404},
		{"POST", "/api/environments/production/evaluate/f", `[1]`, 400},
		{"POST", "/api/environments/production/evaluate", `{oops`, 400},
		{"POST", "/api/environments/production/evaluate/f", `{"x":"` + strings.Repeat("a", 1<<20) + `"}`, 400},
	}
	for _, c := range cases {
		if code, _ := do(t, srv, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, code, c.want)
		}
	}
}
