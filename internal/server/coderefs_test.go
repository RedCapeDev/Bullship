package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/database"
)

func codeUploadBody(t *testing.T, branch string, flags map[string][]string) string {
	t.Helper()
	type place struct {
		Path string `json:"path"`
		Line int    `json:"line"`
	}
	out := map[string][]place{}
	for flag, paths := range flags {
		out[flag] = []place{}
		for i, p := range paths {
			out[flag] = append(out[flag], place{p, i + 1})
		}
	}
	data, err := json.Marshal(map[string]any{"branch": branch, "commit": "c-" + branch, "flags": out})
	mustNil(t, err)
	return string(data)
}

func codeRefsOf(t *testing.T, srv *httptest.Server, flag string) FlagCodeReferences {
	t.Helper()
	var out FlagCodeReferences
	mustNil(t, json.Unmarshal([]byte(want(t, srv, 200, "GET", "/api/flags/"+flag+"/code-references", "")), &out))
	return out
}

func serviceKey(t *testing.T, srv *httptest.Server, name, role string) (string, int64) {
	t.Helper()
	var account struct {
		ID int64 `json:"id"`
	}
	out := want(t, srv, 200, "POST", "/api/service-accounts", fmt.Sprintf(`{"name":%q,"root_role":%q}`, name, role))
	mustNil(t, json.Unmarshal([]byte(out), &account))
	var key struct{ Token string }
	out = want(t, srv, 200, "POST", fmt.Sprintf("/api/service-accounts/%d/keys", account.ID), `{"name":"k"}`)
	mustNil(t, json.Unmarshal([]byte(out), &key))
	return key.Token, account.ID
}

func TestCodeRefsReplaceAndDelete(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/one", `{}`)
	put(t, srv, "/api/flags/two", `{}`)
	out := want(t, srv, 200, "PUT", "/api/code-references/web", codeUploadBody(t, "main", map[string][]string{"one": {"a.go", "b/c.go"}, "two": {}, "nothing": {"x.go"}}))
	if out != `{"repo":"web","flags":2,"places":2,"skipped":1}`+"\n" {
		t.Fatalf("answer %s", out)
	}
	put(t, srv, "/api/flags/late", `{}`)
	if got := codeRefsOf(t, srv, "one"); !got.Covered || got.Places != 2 || got.Repos[0].Branch != "main" || got.Repos[0].Commit != "c-main" || got.Repos[0].Places[1].Path != "b/c.go" || got.Repos[0].Places[1].Line != 2 {
		t.Fatalf("one = %+v", got)
	}
	if got := codeRefsOf(t, srv, "two"); !got.Covered || got.Places != 0 || len(got.Repos) != 1 {
		t.Fatalf("two = %+v", got)
	}
	if got := codeRefsOf(t, srv, "late"); got.Covered || len(got.Repos) != 0 {
		t.Fatalf("late = %+v", got)
	}
	want(t, srv, 200, "PUT", "/api/code-references/web", codeUploadBody(t, "next", map[string][]string{"one": {"z.go"}}))
	if got := codeRefsOf(t, srv, "one"); got.Places != 1 || got.Repos[0].Places[0].Path != "z.go" || got.Repos[0].Branch != "next" {
		t.Fatalf("one after replace = %+v", got)
	}
	if got := codeRefsOf(t, srv, "two"); got.Covered {
		t.Fatalf("two after replace = %+v", got)
	}
	want(t, srv, 200, "PUT", "/api/code-references/empty", codeUploadBody(t, "main", map[string][]string{}))
	list := want(t, srv, 200, "GET", "/api/code-references", "")
	if !strings.Contains(list, `"repo":"empty"`) || !strings.Contains(list, `"repo":"web","branch":"next","commit":"c-next"`) || !strings.Contains(list, `"places":1`) {
		t.Fatalf("list %s", list)
	}
	want(t, srv, 200, "DELETE", "/api/code-references/web", "")
	want(t, srv, 404, "DELETE", "/api/code-references/web", "")
	want(t, srv, 200, "DELETE", "/api/code-references/empty", "")
	if list := want(t, srv, 200, "GET", "/api/code-references", ""); list != "[]\n" {
		t.Fatalf("list after delete %s", list)
	}
	events := want(t, srv, 200, "GET", "/api/events?type=code_references.put", "")
	if !strings.Contains(events, `"places":2`) || strings.Contains(events, "a.go") {
		t.Fatalf("events %s", events)
	}
	if events := want(t, srv, 200, "GET", "/api/events?type=code_references.deleted", ""); !strings.Contains(events, `"target":"web"`) {
		t.Fatalf("events %s", events)
	}
}

func TestCodeRefsFlagDeleteRemovesReferences(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/gone", `{}`)
	want(t, srv, 200, "PUT", "/api/code-references/web", codeUploadBody(t, "main", map[string][]string{"gone": {"a.go"}}))
	want(t, srv, 200, "DELETE", "/api/flags/gone", "")
	var n int
	mustNil(t, app.db.QueryRow(`SELECT (SELECT count(*) FROM code_refs)+(SELECT count(*) FROM code_repo_flags)`).Scan(&n))
	if n != 0 {
		t.Fatalf("%d rows left", n)
	}
	want(t, srv, 404, "GET", "/api/flags/gone/code-references", "")
	put(t, srv, "/api/flags/gone", `{}`)
	if got := codeRefsOf(t, srv, "gone"); got.Covered {
		t.Fatalf("recreated flag is covered: %+v", got)
	}
}

func TestCodeRefsPermissionsAndPrivateProjects(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/projects/hidden", `{"name":"Hidden","visibility":"private"}`)
	put(t, srv, "/api/flags/open", `{}`)
	put(t, srv, "/api/flags/secret", `{"project":"hidden"}`)
	body := codeUploadBody(t, "main", map[string][]string{"open": {"a.go"}, "secret": {"s.go"}})
	want(t, srv, 200, "PUT", "/api/code-references/web", body)
	want(t, srv, 200, "PUT", "/api/code-references/only-hidden", codeUploadBody(t, "main", map[string][]string{"secret": {"s.go"}}))

	editor, _ := serviceKey(t, srv, "editor", "editor")
	viewer, _ := serviceKey(t, srv, "viewer", "viewer")
	viewerUser, viewerID := newUser(t, app, "viewer@example.test", "viewer")
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	for token, status := range map[string]int{"": 401, client: 403, server: 403, viewer: 403} {
		for _, method := range []string{"PUT", "DELETE"} {
			if code, out := doAs(t, srv, token, method, "/api/code-references/web", body); code != status {
				t.Errorf("%s: %d %s, want %d", method, code, out, status)
			}
		}
	}
	if code, out := doUser(t, srv, viewerUser, "PUT", "/api/code-references/web", body); code != 403 {
		t.Errorf("viewer user: %d %s", code, out)
	}
	for _, path := range []string{"/api/code-references", "/api/flags/open/code-references"} {
		code, out := doUser(t, srv, viewerUser, "GET", path, "")
		if code != 200 || strings.Contains(out, "secret") || strings.Contains(out, "s.go") || strings.Contains(out, "only-hidden") {
			t.Errorf("viewer %s: %d %s", path, code, out)
		}
	}
	if code, out := doUser(t, srv, viewerUser, "GET", "/api/flags/secret/code-references", ""); code != 404 || strings.Contains(out, "hidden") {
		t.Errorf("viewer secret: %d %s", code, out)
	}

	code, out := doAs(t, srv, editor, "PUT", "/api/code-references/web", codeUploadBody(t, "dev", map[string][]string{"open": {"b.go"}, "secret": {"evil.go"}}))
	if code != 200 || !strings.Contains(out, `"flags":1,"places":1,"skipped":1`) || strings.Contains(out, "secret") {
		t.Fatalf("editor upload: %d %s", code, out)
	}
	if got := codeRefsOf(t, srv, "secret"); got.Places != 2 || got.Repos[1].Branch != "main" || got.Repos[1].Places[0].Path != "s.go" {
		t.Fatalf("hidden references changed: %+v", got)
	}
	code, out = doAs(t, srv, editor, "PUT", "/api/code-references/web", codeUploadBody(t, "dev2", map[string][]string{}))
	if code != 200 || codeRefsOf(t, srv, "secret").Places != 2 || codeRefsOf(t, srv, "open").Covered {
		t.Fatalf("empty upload: %d %s", code, out)
	}
	if code, out := doAs(t, srv, editor, "DELETE", "/api/code-references/only-hidden", ""); code != 404 || strings.Contains(out, "secret") {
		t.Fatalf("delete of an unseen repository: %d %s", code, out)
	}
	want(t, srv, 200, "PUT", "/api/code-references/web", body)
	if code, out := doAs(t, srv, editor, "DELETE", "/api/code-references/web", ""); code != 200 {
		t.Fatalf("editor delete: %d %s", code, out)
	}
	if codeRefsOf(t, srv, "secret").Places != 2 || codeRefsOf(t, srv, "open").Covered {
		t.Fatal("delete removed hidden references or kept the visible ones")
	}

	put(t, srv, "/api/roles/qa", `{"name":"QA","type":"project","grants":[{"perm":"flag.update"}]}`)
	put(t, srv, "/api/projects/hidden/access", fmt.Sprintf(`[{"principal_type":"user","principal_id":"%d","role":"qa"}]`, viewerID))
	if code, out := doUser(t, srv, viewerUser, "PUT", "/api/code-references/web", codeUploadBody(t, "m", map[string][]string{"secret": {"m.go"}})); code != 200 {
		t.Fatalf("member upload: %d %s", code, out)
	}
	if code, out := doUser(t, srv, viewerUser, "PUT", "/api/code-references/web", body); code != 403 {
		t.Fatalf("member upload with a flag it cannot update: %d %s", code, out)
	}
	if got := codeRefsOf(t, srv, "secret"); got.Repos[1].Places[0].Path != "m.go" {
		t.Fatalf("secret = %+v", got)
	}
}

func TestCodeRefsLimits(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	one := func(path string, line int) string {
		data, err := json.Marshal(map[string]any{"flags": map[string]any{"f": []any{map[string]any{"path": path, "line": line}}}})
		mustNil(t, err)
		return string(data)
	}
	for name, body := range map[string]string{
		"absolute":   one("/etc/passwd", 1),
		"parent":     one("../a", 1),
		"inner":      one("a/../b", 1),
		"long path":  one(strings.Repeat("a", 501), 1),
		"empty path": one("", 1),
		"control":    one("a\nb", 1),
		"line zero":  one("a", 0),
		"branch":     `{"branch":"` + strings.Repeat("b", 201) + `","flags":{}}`,
		"commit":     `{"commit":"` + strings.Repeat("b", 201) + `","flags":{}}`,
		"utf8":       "{\"flags\":{\"f\":[{\"path\":\"a\xff\",\"line\":1}]}}",
		"no flags":   `{}`,
		"not json":   `{`,
		"per flag":   codeUploadBody(t, "m", map[string][]string{"f": make101()}),
		"over 8 MiB": `{"flags":{},"pad":"` + strings.Repeat("a", 8<<20) + `"}`,
	} {
		if code, out := do(t, srv, "PUT", "/api/code-references/web", body); code != 400 {
			t.Errorf("%s: %d %.200s", name, code, out)
		}
	}
	want(t, srv, 200, "PUT", "/api/code-references/web", one(strings.Repeat("a", 500), 1))
	want(t, srv, 200, "PUT", "/api/code-references/web", `{"flags":{},"pad":"`+strings.Repeat("a", 2<<20)+`"}`)
	want(t, srv, 400, "PUT", "/api/code-references/Bad", `{"flags":{}}`)

	many := map[string][]string{}
	for i := range 201 {
		paths := make101()[:100]
		many[fmt.Sprintf("m%d", i)] = paths
	}
	want(t, srv, 400, "PUT", "/api/code-references/web", codeUploadBody(t, "m", many))

	for i := range 99 {
		want(t, srv, 200, "PUT", fmt.Sprintf("/api/code-references/r%d", i), `{"flags":{}}`)
	}
	want(t, srv, 409, "PUT", "/api/code-references/one-too-many", `{"flags":{}}`)
	want(t, srv, 200, "PUT", "/api/code-references/r1", `{"flags":{}}`)
}

func make101() []string {
	out := make([]string, 101)
	for i := range out {
		out[i] = fmt.Sprintf("p%d", i)
	}
	return out
}

func TestCodeRefsStaleAndBackupRestore(t *testing.T) {
	app, srv := newTestApp(t)
	for _, key := range []string{"used", "clean", "never"} {
		put(t, srv, "/api/flags/"+key, `{}`)
	}
	want(t, srv, 200, "PUT", "/api/code-references/web", codeUploadBody(t, "main", map[string][]string{"used": {"a.go"}, "clean": {}}))
	want(t, srv, 200, "PUT", "/api/code-references/api", codeUploadBody(t, "main", map[string][]string{"used": {"b.go", "c.go"}, "clean": {}}))
	_, err := app.db.Exec(`UPDATE flags SET created_at=0`)
	mustNil(t, err)
	var list []StaleFlag
	getJSON(t, srv, "/api/insights/stale", &list)
	got := map[string]*int{}
	for _, f := range list {
		got[f.Flag] = f.CodeRefs
	}
	if len(got) != 3 || got["used"] == nil || *got["used"] != 3 || got["clean"] == nil || *got["clean"] != 0 || got["never"] != nil {
		t.Fatalf("stale = %+v", list)
	}

	before := want(t, srv, 200, "GET", "/api/flags/used/code-references", "")
	backup := filepath.Join(t.TempDir(), "backup.db")
	mustNil(t, database.Backup(app.cfg.DBPath, backup))
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "r.db"), AdminToken: testAdminToken}
	mustNil(t, database.StageRestore(cfg.DBPath, backup))
	restored, err := New(cfg)
	mustNil(t, err)
	defer restored.Close()
	other := httptest.NewServer(restored.Handler())
	defer other.Close()
	if after := want(t, other, 200, "GET", "/api/flags/used/code-references", ""); after != before {
		t.Fatalf("before %s\nafter %s", before, after)
	}
}

func TestCodeRefsUploadDuringAccessChanges(t *testing.T) {
	_, srv := newTestApp(t)
	srv.Client().Timeout = 10 * time.Second
	put(t, srv, "/api/flags/one", `{}`)
	upload := codeUploadBody(t, "main", map[string][]string{"one": {"a.go"}})
	var wg sync.WaitGroup
	for _, call := range [][2]string{{"/api/code-references/web", upload}, {"/api/projects/default/access", `[]`}} {
		wg.Go(func() {
			for range 200 {
				req, err := http.NewRequest("PUT", srv.URL+call[0], strings.NewReader(call[1]))
				if err != nil {
					t.Error(err)
					return
				}
				req.Header.Set("Authorization", "Bearer "+testAdminToken)
				res, err := srv.Client().Do(req)
				if err != nil {
					t.Errorf("PUT %s: %v", call[0], err)
					return
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					t.Errorf("PUT %s = %d", call[0], res.StatusCode)
				}
			}
		})
	}
	wg.Wait()
}
