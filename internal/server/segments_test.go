package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSegmentsHTTPCRUD(t *testing.T) {
	app, srv := newTestApp(t)
	_ = app
	status, body := do(t, srv, "PUT", "/api/segments/beta", `{"name":"Beta","description":"","project":"","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	if status != 200 {
		t.Fatalf("put status = %d body=%s", status, body)
	}
	status, body = do(t, srv, "GET", "/api/segments", "")
	if status != 200 {
		t.Fatalf("list status = %d body=%s", status, body)
	}
	var segments []map[string]any
	if err := json.Unmarshal([]byte(body), &segments); err != nil {
		t.Fatal(err)
	}
	if len(segments) != 1 || segments[0]["key"] != "beta" {
		t.Fatalf("segments = %+v", segments)
	}
	status, body = do(t, srv, "DELETE", "/api/segments/beta", "")
	if status != 200 {
		t.Fatalf("delete status = %d body=%s", status, body)
	}
}

func TestGlobalSegmentHidesPrivateProjects(t *testing.T) {
	a, srv := newTestApp(t)
	const beta = `{"project":"","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`
	const rule = `{"enabled":true,"default":false,"rules":[{"segments":["beta"],"value":true}]}`
	put(t, srv, "/api/segments/beta", beta)
	put(t, srv, "/api/projects/private", `{"visibility":"private"}`)
	put(t, srv, "/api/flags/secret", `{"project":"private"}`)
	put(t, srv, "/api/environments/production/flags/secret", rule)
	editor, _ := serviceAccountKey(t, a, "editor")

	if code, body := doAs(t, srv, editor, "GET", "/api/segments/beta/usage", ""); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Errorf("usage: %d %s, want an empty list", code, body)
	}
	if _, body := do(t, srv, "GET", "/api/segments/beta/usage", ""); !strings.Contains(body, "secret") {
		t.Errorf("usage as admin: %s", body)
	}
	protect(t, srv, "private", "production", 1)
	for _, tc := range []struct{ method, body string }{
		{"DELETE", ""},
		{"PUT", `{"project":"default","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`},
		{"PUT", `{"project":"","conditions":[{"attr":"plan","op":"eq","value":"free"}]}`},
	} {
		if code, body := doAs(t, srv, editor, tc.method, "/api/segments/beta", tc.body); code != 409 || strings.Contains(body, "secret") {
			t.Errorf("%s %s: %d %s", tc.method, tc.body, code, body)
		}
	}
	put(t, srv, "/api/flags/aaa", `{}`)
	put(t, srv, "/api/environments/production/flags/aaa", rule)
	if code, body := doAs(t, srv, editor, "DELETE", "/api/segments/beta", ""); code != 409 || !strings.Contains(body, "aaa") {
		t.Errorf("delete with a visible flag: %d %s", code, body)
	}
}
