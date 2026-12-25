package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/server"
)

func newFlagServer(t *testing.T, before func(*http.Request)) *httptest.Server {
	t.Helper()
	app, err := server.New(config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: refsToken})
	if err != nil {
		t.Fatal(err)
	}
	handler := app.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if before != nil {
			before(r)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.Close()
		app.Close()
	})
	return srv
}

func flagCommand(t *testing.T, srv *httptest.Server, key, stdin, name string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runFlagFile(context.Background(), name, append([]string{"--url", srv.URL}, args...), key, strings.NewReader(stdin), &stdout, &stderr)
	if strings.Contains(stdout.String()+stderr.String(), key) {
		t.Fatalf("the key was printed: %s %s", stdout.String(), stderr.String())
	}
	return code, stdout.String(), stderr.String()
}

func flagDocument(flags string) string {
	return `{"format":1,"project":"default","segments":{},"flags":` + flags + `}`
}

func TestExportDiffApply(t *testing.T) {
	writes := 0
	from := newFlagServer(t, nil)
	to := newFlagServer(t, func(r *http.Request) {
		if r.Method != http.MethodGet {
			writes++
		}
	})
	refsCall(t, from, "PUT", "/api/segments/beta", `{"name":"Beta","project":"default","conditions":[{"attr":"plan","op":"in","value":["pro","team"]}]}`)
	refsCall(t, from, "PUT", "/api/segments/everywhere", `{"conditions":[{"attr":"country","op":"eq","value":"PL"}]}`)
	refsCall(t, from, "PUT", "/api/flags/checkout", `{"description":"<New> & \"fast\""}`)
	refsCall(t, from, "PUT", "/api/environments/production/flags/checkout", `{"enabled":true,"default":{"z":12345678901234567890,"a":"<b>"},"rules":[
		{"segments":["beta","everywhere"],"value":1.50,"rollout":{"percent":12.5}},
		{"conditions":[{"attr":"id","op":"gt","value":9007199254740993}],"variants":[{"value":"a","weight":400},{"value":"b","weight":600}]}]}`)

	code, exported, stderr := flagCommand(t, from, refsToken, "", "export", "--project", "default")
	if code != 0 || !strings.Contains(exported, "12345678901234567890") || !strings.Contains(exported, `"<New> & \"fast\""`) {
		t.Fatalf("export %d %s %s", code, exported, stderr)
	}
	if code, stdout, stderr := flagCommand(t, from, refsToken, exported, "diff", "--file", "-"); code != 0 || stdout != "no differences\n" {
		t.Fatalf("diff after export %d %s %s", code, stdout, stderr)
	}

	if code, _, stderr := flagCommand(t, to, refsToken, exported, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, "segment everywhere is neither in the file nor usable") || writes != 0 {
		t.Fatalf("missing segment %d %s, %d writes", code, stderr, writes)
	}
	refsCall(t, to, "PUT", "/api/segments/everywhere", `{"conditions":[{"attr":"country","op":"eq","value":"PL"}]}`)
	refsCall(t, to, "PUT", "/api/flags/by-hand", `{}`)
	writes = 0
	if code, stdout, stderr := flagCommand(t, to, refsToken, exported, "diff", "--file", "-"); code != 3 || writes != 0 || !strings.Contains(stdout, "change flag checkout in production") || !strings.Contains(stderr, "flag by-hand is not in the file") {
		t.Fatalf("diff %d %s %s, %d writes", code, stdout, stderr, writes)
	}
	if code, stdout, stderr := flagCommand(t, to, refsToken, exported, "apply", "--file", "-"); code != 0 || writes != 3 {
		t.Fatalf("apply %d %s %s, %d writes", code, stdout, stderr, writes)
	}
	writes = 0
	if code, stdout, stderr := flagCommand(t, to, refsToken, exported, "apply", "--file", "-"); code != 0 || writes != 0 || stdout != "no differences\n" {
		t.Fatalf("second apply %d %s %s, %d writes", code, stdout, stderr, writes)
	}
	if flags := refsCall(t, to, "GET", "/api/flags", ""); !strings.Contains(flags, "by-hand") || !strings.Contains(flags, "12345678901234567890") {
		t.Fatalf("flags %s", flags)
	}
}

func TestApplyFlagDetails(t *testing.T) {
	srv := newFlagServer(t, nil)
	refsCall(t, srv, "PUT", "/api/flags/f", `{"description":"d","owner":"Ops","purpose":"release","remove_by":"2030-01-31"}`)
	apply := func(flag string) (int, string, string) {
		return flagCommand(t, srv, refsToken, flagDocument(`{"f":`+flag+`}`), "apply", "--file", "-")
	}
	if code, stdout, stderr := apply(`{"description":"d"}`); code != 0 || stdout != "no differences\n" {
		t.Fatalf("details that the file leaves out: %d %s %s", code, stdout, stderr)
	}
	if code, stdout, stderr := apply(`{"description":"d","owner":"Web","remove_by":""}`); code != 0 ||
		!strings.Contains(stdout, "  - \"d\", owner \"Ops\", remove_by \"2030-01-31\"\n  + \"d\", owner \"Web\", remove_by \"\"\n") {
		t.Fatalf("changed details: %d %s %s", code, stdout, stderr)
	}
	if flags := refsCall(t, srv, "GET", "/api/flags", ""); !strings.Contains(flags, `"owner":"Web","purpose":"release","remove_by":""`) {
		t.Fatalf("flags %s", flags)
	}
	_, exported, _ := flagCommand(t, srv, refsToken, "", "export", "--project", "default")
	if code, stdout, _ := flagCommand(t, srv, refsToken, exported, "diff", "--file", "-"); code != 0 || !strings.Contains(exported, `"owner": "Web"`) {
		t.Fatalf("diff after export: %d %s %s", code, stdout, exported)
	}
	if code, _, stderr := apply(`{"purpose":"temporary"}`); code != 1 || !strings.Contains(stderr, "flag f: ") {
		t.Fatalf("unknown purpose: %d %s", code, stderr)
	}
}

func TestApplyKeepsConcurrentEdit(t *testing.T) {
	var srv *httptest.Server
	edit := false
	srv = newFlagServer(t, func(r *http.Request) {
		if edit && r.Method == http.MethodPut && r.Header.Get("If-Match") != "" {
			edit = false
			refsCall(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":"by hand"}`)
		}
	})
	refsCall(t, srv, "PUT", "/api/flags/f", `{}`)
	refsCall(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":"old"}`)
	edit = true
	file := flagDocument(`{"f":{"description":"","environments":{"production":{"enabled":true,"default":"from file"}}}}`)
	if code, stdout, stderr := flagCommand(t, srv, refsToken, file, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, "412") {
		t.Fatalf("apply %d %s %s", code, stdout, stderr)
	}
	if flags := refsCall(t, srv, "GET", "/api/flags", ""); !strings.Contains(flags, "by hand") {
		t.Fatalf("flags %s", flags)
	}
}

func TestApplyProtectedEnvironment(t *testing.T) {
	srv := newFlagServer(t, nil)
	refsCall(t, srv, "PUT", "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	flags := make([]string, 101)
	for i := range flags {
		flags[i] = fmt.Sprintf(`"f%03d":{"description":"","environments":{"production":{"enabled":true,"default":%d}}}`, i, i)
	}
	file := flagDocument("{" + strings.Join(flags, ",") + "}")
	requests := func() string {
		var list []struct {
			ID      int64  `json:"id"`
			State   string `json:"state"`
			Changes []any  `json:"changes"`
		}
		if err := json.Unmarshal([]byte(refsCall(t, srv, "GET", "/api/change-requests", "")), &list); err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, cr := range list {
			out += fmt.Sprintf("%d %s %d;", cr.ID, cr.State, len(cr.Changes))
		}
		return out
	}
	const opened = "2 in_review 1;1 in_review 100;"
	for range 2 {
		code, stdout, stderr := flagCommand(t, srv, refsToken, file, "apply", "--file", "-")
		if got := requests(); code != 3 || got != opened {
			t.Fatalf("apply %d %s %s, requests %s", code, stdout, stderr, got)
		}
	}
	if list := refsCall(t, srv, "GET", "/api/flags", ""); strings.Contains(list, `"enabled":true`) {
		t.Fatalf("a protected state was written: %s", list)
	}
	other := strings.Replace(file, `"default":7}`, `"default":"x"}`, 1)
	if code, _, stderr := flagCommand(t, srv, refsToken, other, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, "change request 1 is open for flag") || requests() != opened {
		t.Fatalf("overlap %d %s", code, stderr)
	}
}

func TestApplyFindsOpenRequests(t *testing.T) {
	writes := 0
	srv := newFlagServer(t, func(r *http.Request) {
		if r.Method != http.MethodGet {
			writes++
		}
	})
	refsCall(t, srv, "PUT", "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	file := func(plan string, flags string) string {
		return `{"format":1,"project":"default","segments":{"beta":{"conditions":[{"attr":"plan","op":"eq","value":"` + plan + `"}]}},"flags":{` + flags + `}}`
	}
	untouched := `"a":{"environments":{"production":{"enabled":false,"default":false}}}`
	targeted := `,"b":{"environments":{"production":{"enabled":true,"default":false,"rules":[{"segments":["beta"],"value":true}]}}}`
	added := `,"c":{"environments":{"production":{"enabled":true,"default":1}}}`
	for _, step := range []struct {
		name, file   string
		code, writes int
		want         string
	}{
		{"default state", file("x", untouched), 0, 2, "wrote flag a"},
		{"first request", file("x", untouched+targeted), 3, 2, "opened change request 1 for production with 1 changes"},
		{"same file", file("x", untouched+targeted), 3, 0, "change request 1 already holds"},
		{"one more flag", file("x", untouched+targeted+added), 3, 2, "opened change request 2 for production with 1 changes"},
		{"segment of an open request", file("y", untouched+targeted+added), 1, 0, "change request 1 for production uses segment beta"},
	} {
		writes = 0
		if code, stdout, stderr := flagCommand(t, srv, refsToken, step.file, "apply", "--file", "-"); code != step.code || writes != step.writes || !strings.Contains(stdout+stderr, step.want) {
			t.Fatalf("%s: %d %s %s, %d writes", step.name, code, stdout, stderr, writes)
		}
	}
}

func TestApplyLargeStatesNeedSeveralRequests(t *testing.T) {
	srv := newFlagServer(t, nil)
	refsCall(t, srv, "PUT", "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	flags := make([]string, 5)
	for i := range flags {
		flags[i] = fmt.Sprintf(`"f%d":{"environments":{"production":{"enabled":true,"default":"%s"}}}`, i, strings.Repeat("x", 400<<10))
	}
	code, stdout, stderr := flagCommand(t, srv, refsToken, flagDocument("{"+strings.Join(flags, ",")+"}"), "apply", "--file", "-")
	if code != 3 || strings.Count(stdout, "opened change request") != 3 {
		t.Fatalf("apply %d %s", code, stderr)
	}
}

func TestApplyDoesNotTakeFromAnotherProject(t *testing.T) {
	for path, file := range map[string]string{
		"/api/flags/x":    flagDocument(`{"x":{"description":"mine"}}`),
		"/api/segments/x": `{"format":1,"project":"default","segments":{"x":{"name":"mine","conditions":[{"attr":"a","op":"eq","value":"b"}]}}}`,
	} {
		var srv *httptest.Server
		create := false
		srv = newFlagServer(t, func(r *http.Request) {
			if create && r.Method == http.MethodPut {
				create = false
				refsCall(t, srv, "PUT", path, `{"project":"other","description":"theirs","conditions":[{"attr":"a","op":"eq","value":"c"}]}`)
			}
		})
		refsCall(t, srv, "PUT", "/api/projects/other", `{}`)
		create = true
		if code, stdout, stderr := flagCommand(t, srv, refsToken, file, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, "409") {
			t.Errorf("%s: %d %s %s", path, code, stdout, stderr)
		}
		if list := refsCall(t, srv, "GET", strings.TrimSuffix(path, "/x"), ""); !strings.Contains(list, `"project":"other"`) || !strings.Contains(list, "theirs") {
			t.Errorf("%s: %s", path, list)
		}
	}
}

func TestApplyRefusesActiveRelease(t *testing.T) {
	srv := newFlagServer(t, nil)
	refsCall(t, srv, "PUT", "/api/flags/f", `{}`)
	refsCall(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[{"value":true}]}`)
	refsCall(t, srv, "PUT", "/api/release-templates/slow", `{"name":"Slow","milestones":[{"name":"Start","rules":[{"value":true,"rollout":{"percent":10}}]},{"name":"All","rules":[{"value":true}]}]}`)
	refsCall(t, srv, "POST", "/api/environments/production/flags/f/release", `{"template":"slow"}`)
	before := refsCall(t, srv, "GET", "/api/flags", "")
	file := flagDocument(`{"f":{"description":"changed","environments":{"production":{"enabled":false,"default":false}}}}`)
	if code, stdout, stderr := flagCommand(t, srv, refsToken, file, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, "has a release plan in state active") {
		t.Fatalf("apply %d %s %s", code, stdout, stderr)
	}
	if after := refsCall(t, srv, "GET", "/api/flags", ""); after != before {
		t.Fatalf("flags changed: %s", after)
	}
}

func TestApplyWithNarrowKey(t *testing.T) {
	srv := newFlagServer(t, nil)
	refsCall(t, srv, "PUT", "/api/projects/secret", `{"name":"Secret","visibility":"private"}`)
	refsCall(t, srv, "PUT", "/api/flags/hidden", `{"project":"secret"}`)
	var account struct {
		ID int64 `json:"id"`
	}
	var key struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(refsCall(t, srv, "POST", "/api/service-accounts", `{"name":"ci","root_role":"viewer"}`)), &account); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(refsCall(t, srv, "POST", fmt.Sprintf("/api/service-accounts/%d/keys", account.ID), `{"name":"ci"}`)), &key); err != nil || key.Token == "" {
		t.Fatalf("key %v %v", key, err)
	}
	if code, stdout, stderr := flagCommand(t, srv, key.Token, "", "export", "--project", "secret"); code != 1 || strings.Contains(stdout+stderr, "hidden") {
		t.Fatalf("export %d %s %s", code, stdout, stderr)
	}
	for flag, want := range map[string]string{"mine": "403", "hidden": "404"} {
		file := flagDocument(`{"` + flag + `":{"description":"taken","environments":{"production":{"enabled":true,"default":true}}}}`)
		if code, stdout, stderr := flagCommand(t, srv, key.Token, file, "apply", "--file", "-"); code != 1 || !strings.Contains(stderr, want) {
			t.Fatalf("apply %s %d %s %s", flag, code, stdout, stderr)
		}
	}
	if flags := refsCall(t, srv, "GET", "/api/flags", ""); strings.Contains(flags, "mine") || strings.Contains(flags, "taken") {
		t.Fatalf("flags %s", flags)
	}
}

func TestFlagFileArguments(t *testing.T) {
	srv := newFlagServer(t, func(r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	state := func(body string) string {
		return flagDocument(`{"f":{"description":"","environments":{"production":` + body + `}}}`)
	}
	for name, c := range map[string]struct {
		file string
		args []string
		code int
		want string
	}{
		"no file":          {"", nil, 2, "--file is required"},
		"unknown flag":     {"", []string{"--prune"}, 2, "unknown or incomplete"},
		"missing file":     {"", []string{"--file", filepath.Join(t.TempDir(), "none")}, 1, "no such file"},
		"format":           {`{"format":2,"project":"default"}`, nil, 1, "reads format 1"},
		"unknown project":  {`{"format":1,"project":"none"}`, nil, 1, "no project none"},
		"unknown field":    {state(`{"enabled":true,"default":1,"version":3}`), nil, 1, "version"},
		"duplicate flag":   {flagDocument(`{"f":{},"f":{}}`), nil, 1, "duplicate"},
		"no enabled":       {state(`{"default":1}`), nil, 1, "enabled is missing"},
		"no default":       {state(`{"enabled":true}`), nil, 1, "default is missing"},
		"unknown operator": {state(`{"enabled":true,"default":1,"rules":[{"conditions":[{"attr":"a","op":"like","value":"x"}],"value":2}]}`), nil, 1, `rule 1: operator "like" is not supported`},
		"operand type":     {state(`{"enabled":true,"default":1,"rules":[{"conditions":[{"attr":"a","op":"in","value":"x"}],"value":2}]}`), nil, 1, `rule 1: operator "in" needs a list`},
		"unknown env":      {flagDocument(`{"f":{"environments":{"moon":{"enabled":true,"default":1}}}}`), nil, 1, "no environment moon"},
	} {
		if c.args == nil && c.file != "" {
			c.args = []string{"--file", "-"}
		}
		if code, stdout, stderr := flagCommand(t, srv, refsToken, c.file, "apply", c.args...); code != c.code || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: %d %s %s", name, code, stdout, stderr)
		}
	}
	if code := runFlagFile(context.Background(), "diff", []string{"--url", srv.URL, "--file", "-"}, "", strings.NewReader(""), io.Discard, io.Discard); code != 2 {
		t.Errorf("no key: %d", code)
	}
}

func TestApplyKeepsStoredConditionThatNeverMatches(t *testing.T) {
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: refsToken}
	app, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	refsCall(t, srv, "PUT", "/api/environments/production", `{"name":"Production"}`)
	refsCall(t, srv, "PUT", "/api/segments/beta", `{"project":"default","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	refsCall(t, srv, "PUT", "/api/flags/f", `{}`)
	refsCall(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":1,"rules":[{"conditions":[{"attr":"plan","op":"eq","value":"pro"}],"value":2}]}`)
	srv.Close()
	app.Close()

	db, err := database.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`UPDATE segments SET conditions=replace(conditions,'"eq"','"equals"')`,
		`UPDATE flag_env SET rules=replace(rules,'"eq"','"equals"')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	if app, err = server.New(cfg); err != nil {
		t.Fatal(err)
	}
	srv = httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		srv.Close()
		app.Close()
	})
	file := `{"format":1,"project":"default","segments":{"beta":{"name":"Beta","conditions":[{"attr":"plan","op":"equals","value":"pro"}]}},
		"flags":{"f":{"environments":{"production":{"enabled":false,"default":1,"rules":[{"conditions":[{"attr":"plan","op":"equals","value":"pro"}],"value":2}]}}}}}`
	if code, stdout, stderr := flagCommand(t, srv, refsToken, file, "apply", "--file", "-"); code != 0 {
		t.Fatalf("%d %s %s", code, stdout, stderr)
	}
}
