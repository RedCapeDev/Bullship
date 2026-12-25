package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/store"
)

func TestFlagAndEnvCRUD(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/new-checkout", `{"description":"New checkout flow"}`)
	code, body := do(t, srv, "GET", "/api/flags", "")
	want := `[{"key":"new-checkout","description":"New checkout flow","project":"default","owner":"","purpose":"","remove_by":"","environments":{"production":{"enabled":false,"default":false,"rules":[],"version":0},"staging":{"enabled":false,"default":false,"rules":[],"version":0}}}]`
	if code != 200 || strings.TrimSpace(body) != want {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/environments", "")
	if code != 200 || strings.TrimSpace(body) != `[{"key":"production","name":"production","production":true},{"key":"staging","name":"Staging","production":false}]` {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/flags/new-checkout", ""); code != 200 {
		t.Fatal(code)
	}
	if _, body := do(t, srv, "GET", "/api/flags", ""); strings.TrimSpace(body) != `[]` {
		t.Fatalf("flags = %s", body)
	}
}

func TestEnvProductionMark(t *testing.T) {
	a, srv := newTestApp(t)
	for _, step := range []struct {
		body string
		want bool
	}{{`{}`, false}, {`{"production":true}`, true}, {`{"name":"Live"}`, true}, {`{"production":null}`, true}, {`{"production":false}`, false}} {
		code, body := do(t, srv, "PUT", "/api/environments/live", step.body)
		var saved store.Env
		mustNil(t, json.Unmarshal([]byte(body), &saved))
		reopened, err := store.New(a.db)
		mustNil(t, err)
		if code != 200 || saved.Production != step.want || a.store.Envs()[0] != saved || reopened.Envs()[0] != saved {
			t.Fatalf("%s: %d %s, memory %+v, stored %+v", step.body, code, body, a.store.Envs()[0], reopened.Envs()[0])
		}
	}
	if name := a.store.Envs()[0].Name; name != "Live" {
		t.Fatalf("a write without a name changed it to %q", name)
	}
	token, _ := sessionToken(t, a, "viewer")
	if code, _ := doSession(t, srv, token, "PUT", "/api/environments/live", `{"production":true}`); code != 403 {
		t.Fatalf("viewer: %d, want 403", code)
	}
}

func TestEnvNameDefaultsToKeyOnEmptyBody(t *testing.T) {
	_, srv := newTestApp(t)
	code, body := do(t, srv, "PUT", "/api/environments/qa", "")
	if code != 200 || strings.TrimSpace(body) != `{"key":"qa","name":"qa","production":false}` {
		t.Fatalf("%d %s", code, body)
	}
}

func TestDeleteLastEnvIs409(t *testing.T) {
	_, srv := newTestApp(t)
	if code, _ := do(t, srv, "DELETE", "/api/environments/production", ""); code != 409 {
		t.Fatal(code)
	}
}

func TestRouteErrors(t *testing.T) {
	_, srv := newTestApp(t)
	cases := []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "/api/flags/Bad_Key", `{}`, 400},
		{"PUT", "/api/environments/has space", `{}`, 400},
		{"PUT", "/api/flags/x", `{nope`, 400},
		{"PUT", "/api/flags/x", `{"description":"` + strings.Repeat("a", 1<<20) + `"}`, 400},
		{"DELETE", "/api/flags/missing", "", 404},
		{"DELETE", "/api/environments/missing", "", 404},
		{"GET", "/api/flags/x", "", 404},   // removed route
		{"POST", "/api/evaluate", "", 404}, // removed route; falls through to the static file server
	}
	for _, c := range cases {
		code, _ := do(t, srv, c.method, c.path, c.body)
		if code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, code, c.want)
		}
	}
}

func TestRedefineFlagKeepsOtherEnvState(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"one"}`)
	mustNil(t, a.store.PutState(bg, "production", "f", store.State{Enabled: true}))
	put(t, srv, "/api/flags/f", `{"description":"two"}`)
	put(t, srv, "/api/environments/production", `{"name":"Prod"}`)
	if f, _ := a.store.Get("production", "f"); !f.Enabled || f.Description != "two" {
		t.Fatalf("%+v", f)
	}
}
