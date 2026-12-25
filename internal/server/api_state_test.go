package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/redcapedev/bullship/internal/store"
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

func putIfMatch(t *testing.T, srv *httptest.Server, token, path, body string, tags ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, srv.URL+path, strings.NewReader(body))
	mustNil(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header["If-Match"] = tags
	res, err := srv.Client().Do(req)
	mustNil(t, err)
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	mustNil(t, err)
	return res.StatusCode, string(answer)
}

func TestPutStateIfMatch(t *testing.T) {
	a, srv := newTestApp(t)
	const path = "/api/environments/production/flags/f"
	put(t, srv, "/api/flags/f", `{}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production","projects":["*"]}`)
	for _, tc := range []struct {
		name, token, path string
		tags              []string
		want              int
		version           int64
	}{
		{"never written has version 0", testAdminToken, path, []string{`"0"`}, 200, 1},
		{"stale", testAdminToken, path, []string{`"0"`}, 412, 1},
		{"ahead", testAdminToken, path, []string{`"2"`}, 412, 1},
		{"current", testAdminToken, path, []string{`"1"`}, 200, 2},
		{"unquoted", testAdminToken, path, []string{`2`}, 400, 2},
		{"weak", testAdminToken, path, []string{`W/"2"`}, 400, 2},
		{"any", testAdminToken, path, []string{`*`}, 400, 2},
		{"list", testAdminToken, path, []string{`"1", "2"`}, 400, 2},
		{"two headers", testAdminToken, path, []string{`"2"`, `"2"`}, 400, 2},
		{"empty", testAdminToken, path, []string{``}, 400, 2},
		{"no permission", client, path, []string{`"0"`}, 403, 2},
		{"unknown flag", testAdminToken, "/api/environments/production/flags/nope", []string{`"0"`}, 404, 2},
		{"no header", testAdminToken, path, nil, 200, 3},
	} {
		if code, body := putIfMatch(t, srv, tc.token, tc.path, `{"enabled":true}`, tc.tags...); code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, code, body, tc.want)
		}
		if got := stateOf(t, a, "production", "f").Version; got != tc.version {
			t.Fatalf("%s: version %d, want %d", tc.name, got, tc.version)
		}
	}
	events, err := a.store.Events(store.EventQuery{Type: "state.updated", Limit: 50})
	mustNil(t, err)
	if len(events) != 3 {
		t.Fatalf("%d state events, want one for each accepted write", len(events))
	}
}

func TestPutStateIfMatchConcurrent(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Go(func() {
			codes[i], _ = putIfMatch(t, srv, testAdminToken, "/api/environments/production/flags/f", `{"enabled":true}`, `"0"`)
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if want := []int{200, 412, 412, 412, 412, 412, 412, 412}; !slices.Equal(codes, want) {
		t.Fatalf("got %v, want %v", codes, want)
	}
}

func TestStateHistory(t *testing.T) {
	a, srv := newTestApp(t)
	const path = "/api/environments/production/flags/f/history"
	viewer, _ := newUser(t, a, "viewer@example.test", "viewer")
	put(t, srv, "/api/projects/hidden", `{"visibility":"private"}`)
	put(t, srv, "/api/environments/staging", `{}`)
	put(t, srv, "/api/flags/f", `{"project":"hidden"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"default":"private"}`)
	if code, body := doUser(t, srv, viewer, "GET", path, ""); code != http.StatusNotFound {
		t.Fatalf("private project: %d %s, want 404", code, body)
	}
	put(t, srv, "/api/flags/f", `{"project":"default"}`)
	put(t, srv, "/api/environments/staging/flags/f", `{"default":"staging"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"default":"second"}`)
	mustNil(t, a.store.ClearState(bg, "production", "f"))

	read := func(query string) []stateRecord {
		t.Helper()
		code, body := doUser(t, srv, viewer, "GET", path+query, "")
		var out []stateRecord
		if err := json.Unmarshal([]byte(body), &out); code != http.StatusOK || err != nil {
			t.Fatalf("%d %s", code, body)
		}
		if strings.Contains(body, "private") || strings.Contains(body, "staging") || strings.Contains(body, "user_agent") {
			t.Fatalf("history shows too much: %s", body)
		}
		return out
	}
	got := read("")
	if len(got) != 2 || string(got[0].State) != "null" || !strings.Contains(string(got[1].State), `"default":"second"`) || got[1].ActorName == "" {
		t.Fatalf("%+v", got)
	}
	if page := read(fmt.Sprintf("?cursor=%d", got[0].ID)); len(page) != 1 || page[0].ID != got[1].ID {
		t.Fatalf("second page: %+v", page)
	}
	for path, want := range map[string]int{
		path + "?cursor=x": 400,
		"/api/environments/production/flags/nope/history": 404,
		"/api/environments/nope/flags/f/history":          404,
	} {
		if code, body := doUser(t, srv, viewer, "GET", path, ""); code != want {
			t.Errorf("%s: %d %s, want %d", path, code, body, want)
		}
	}
}
