package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/store"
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

func TestSegmentRevision(t *testing.T) {
	app, srv := newTestApp(t)
	const body = `{"name":%q,"conditions":[{"attr":"plan","op":"in","value":["pro",12.5]}]}`
	put(t, srv, "/api/segments/beta", fmt.Sprintf(body, "First"))
	listed := func() string {
		t.Helper()
		_, out := do(t, srv, "GET", "/api/segments", "")
		var segments []segmentView
		mustNil(t, json.Unmarshal([]byte(out), &segments))
		return segments[0].Revision
	}
	first := listed()
	code, out := putIfMatch(t, srv, testAdminToken, "/api/segments/beta", fmt.Sprintf(body, "Second"), `"`+first+`"`)
	var saved segmentView
	mustNil(t, json.Unmarshal([]byte(out), &saved))
	if code != 200 || saved.Revision == first || saved.Revision != listed() {
		t.Fatalf("current revision: %d %s", code, out)
	}
	if code, out := putIfMatch(t, srv, testAdminToken, "/api/segments/beta", fmt.Sprintf(body, "Third"), `"`+first+`"`); code != 412 {
		t.Fatalf("old revision: %d %s", code, out)
	}
	if segment, _ := app.store.Segment("beta"); segment.Name != "Second" {
		t.Fatalf("a refused write changed the segment: %+v", segment)
	}
	for _, tag := range []string{"*", "", first, `W/"` + first + `"`, `"1"`} {
		if code, out := putIfMatch(t, srv, testAdminToken, "/api/segments/beta", fmt.Sprintf(body, "Third"), tag); code != 400 {
			t.Errorf("If-Match %q: %d %s", tag, code, out)
		}
	}
	reopened, err := store.New(app.db)
	mustNil(t, err)
	segment, _ := reopened.Segment("beta")
	if view, err := viewSegment(segment); err != nil || view.Revision != saved.Revision {
		t.Fatalf("revision after a restart: %+v %v", view, err)
	}

	do(t, srv, "DELETE", "/api/segments/beta", "")
	if code, out := putIfMatch(t, srv, testAdminToken, "/api/segments/beta", fmt.Sprintf(body, "Third"), `"`+saved.Revision+`"`); code != 412 {
		t.Fatalf("deleted segment: %d %s", code, out)
	}
	if _, ok := app.store.Segment("beta"); ok {
		t.Fatal("a refused write created the segment again")
	}
	if _, events := do(t, srv, "GET", "/api/events", ""); !strings.Contains(events, "segment.") || strings.Contains(events, "revision") {
		t.Fatalf("events: %s", events)
	}
}
