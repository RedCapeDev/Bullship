package server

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
	if code != 200 || strings.TrimSpace(body) != `{"enabled":true,"default":false,"rules":[],"version":1}` {
		t.Fatalf("%d %s", code, body)
	}
	_, list := do(t, srv, "GET", "/api/flags", "")
	if !strings.Contains(list, `"production":{"enabled":true,"default":false,"rules":[],"version":1}`) {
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

func TestStoreConfigSnapshotImmutable(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	c1, ok := a.store.Config("production", nil)
	if !ok {
		t.Fatal("production missing")
	}
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	c2, _ := a.store.Config("production", nil)
	if c1 == c2 || c2.Version <= c1.Version {
		t.Fatalf("versions %d -> %d", c1.Version, c2.Version)
	}
	if c1.Flags["f"].Enabled {
		t.Fatal("old snapshot mutated")
	}
	if _, ok := a.store.Config("nope", nil); ok {
		t.Fatal("unknown env ok")
	}
}

func TestStoreConfigProjectFilter(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/a", `{"name":"A"}`)
	put(t, srv, "/api/projects/b", `{"name":"B"}`)
	put(t, srv, "/api/flags/fa", `{"project":"a"}`)
	put(t, srv, "/api/flags/fb", `{"project":"b"}`)
	for _, tc := range []struct {
		projects []string
		want     int
	}{
		{nil, 2}, {[]string{}, 0}, {[]string{"*"}, 2}, {[]string{"a"}, 1}, {[]string{"a", "b"}, 2}, {[]string{"zzz"}, 0},
	} {
		c, _ := a.store.Config("production", tc.projects)
		if len(c.Flags) != tc.want {
			t.Fatalf("%v: %d flags, want %d", tc.projects, len(c.Flags), tc.want)
		}
	}
	c1, _ := a.store.Config("production", []string{"a"})
	c2, _ := a.store.Config("production", []string{"a"})
	if c1 != c2 {
		t.Fatal("scoped view not memoised")
	}
}
