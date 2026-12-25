package server

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/pipeline"
)

const approvalGraph = `{"nodes":[{"id":"start","type":"start"},{"id":"ok","type":"approval"}],
	"edges":[{"id":"e1","source":"start","target":"ok"}]}`

func mkPipeline(t *testing.T, srv *httptest.Server, name, graph string) pipeline.Pipeline {
	t.Helper()
	code, resp := do(t, srv, "POST", "/api/pipelines", `{"project":"default","name":"`+name+`","graph":`+graph+`}`)
	if code != 200 {
		t.Fatalf("create: %d %s", code, resp)
	}
	var p pipeline.Pipeline
	mustNil(t, json.Unmarshal([]byte(resp), &p))
	return p
}

func TestPipelineCRUD(t *testing.T) {
	_, srv := newTestApp(t)
	code, resp := do(t, srv, "POST", "/api/pipelines", `{"project":"default","name":"api","graph":`+approvalGraph+`}`)
	var p pipeline.Pipeline
	if code != 200 || json.Unmarshal([]byte(resp), &p) != nil || p.Version != 1 || p.ID == "" {
		t.Fatalf("create: %d %s", code, resp)
	}
	code, resp = do(t, srv, "PUT", "/api/pipelines/"+p.ID, `{"graph":{"nodes":[{"id":"start","type":"start"}],"edges":[]}}`)
	if code != 200 || !strings.Contains(resp, `"version":2`) {
		t.Fatalf("save: %d %s", code, resp)
	}
	code, resp = do(t, srv, "GET", "/api/pipelines/"+p.ID+"/versions/1", "")
	if code != 200 || !strings.Contains(resp, `"approval"`) {
		t.Fatalf("version 1: %d %s", code, resp)
	}
	if code, resp = do(t, srv, "GET", "/api/pipelines", ""); code != 200 || strings.Contains(resp, `"graph"`) || !strings.Contains(resp, p.ID) {
		t.Fatalf("list: %d %s", code, resp)
	}
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	if code, _ := doAs(t, srv, server, "GET", "/api/pipelines", ""); code != 403 {
		t.Fatalf("server key: %d", code)
	}
	if code, resp = do(t, srv, "DELETE", "/api/pipelines/"+p.ID, ""); code != 200 || strings.TrimSpace(resp) != "{}" {
		t.Fatalf("delete: %d %s", code, resp)
	}
	if code, _ = do(t, srv, "GET", "/api/pipelines/"+p.ID, ""); code != 404 {
		t.Fatalf("after delete: %d", code)
	}
}

func TestPipelinePlanRoute(t *testing.T) {
	_, srv := newTestApp(t)
	p := mkPipeline(t, srv, "plan", `{"nodes":[{"id":"start","type":"start","params":{"params":[{"name":"env","default":"dev"}]}},
		{"id":"ship","type":"wait","params":{"seconds":1}}],
		"edges":[{"id":"e1","source":"start","target":"ship","when":{"param":"env","op":"==","value":"prod"}}]}`)
	code, resp := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/plan", `{"params":{"env":"dev"}}`)
	var out struct{ Nodes []pipeline.PlanNode }
	if code != 200 || json.Unmarshal([]byte(resp), &out) != nil || len(out.Nodes) != 2 {
		t.Fatalf("plan: %d %s", code, resp)
	}
	ship := out.Nodes[1]
	if ship.ID != "ship" || ship.WillRun || ship.Reason == "" {
		t.Fatalf("ship: %+v", ship)
	}
	if code, _ := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/plan", `{"params":{"nope":"x"}}`); code != 400 {
		t.Fatalf("bad params: %d", code)
	}
	if code, _ := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/plan", `{"version":9}`); code != 404 {
		t.Fatalf("unknown version: %d", code)
	}
}

func TestRunRouteAndStream(t *testing.T) {
	_, srv := newTestApp(t)
	p := mkPipeline(t, srv, "gate", approvalGraph)
	if code, _ := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{"version":7}`); code != 404 {
		t.Fatalf("unknown version: %d", code)
	}
	if code, _ := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{"params":{"x":"1"}}`); code != 400 {
		t.Fatalf("bad params: %d", code)
	}
	code, resp := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{}`)
	var run pipeline.Run
	if code != 200 || json.Unmarshal([]byte(resp), &run) != nil || run.ID == "" {
		t.Fatalf("start: %d %s", code, resp)
	}
	if code, _ := doAs(t, srv, "", "GET", "/api/runs/"+run.ID+"/stream", ""); code != 401 {
		t.Fatalf("stream without key: %d", code)
	}
	rd, _ := openSSE(t, srv, "/api/runs/"+run.ID+"/stream", testAdminToken)
	next := func() pipeline.Run {
		t.Helper()
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("stream: %v", err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var r pipeline.Run
				mustNil(t, json.Unmarshal([]byte(data), &r))
				return r
			}
		}
	}
	for r := next(); !waitingOn(r, "ok"); r = next() {
	}
	if code, resp := do(t, srv, "POST", "/api/runs/"+run.ID+"/steps/ok/approve", `{"approve":true,"comment":"go"}`); code != 200 || strings.TrimSpace(resp) != "{}" {
		t.Fatalf("approve: %d %s", code, resp)
	}
	for r := next(); r.Status != "succeeded"; r = next() {
	}
	if rest, err := io.ReadAll(rd); err != nil || strings.Contains(string(rest), "data:") {
		t.Fatalf("stream did not end: %q %v", rest, err)
	}
	code, resp = do(t, srv, "GET", "/api/runs/"+run.ID, "")
	if code != 200 || !strings.Contains(resp, `"node_id":"ok"`) || strings.Contains(resp, `"log"`) {
		t.Fatalf("get run: %d %s", code, resp)
	}
	if code, resp = do(t, srv, "GET", "/api/runs/"+run.ID+"/steps/ok/log", ""); code != 200 || !strings.Contains(resp, `"log":`) {
		t.Fatalf("log: %d %s", code, resp)
	}
	if code, resp = do(t, srv, "GET", "/api/runs?pipeline="+p.ID+"&limit=10", ""); code != 200 || !strings.Contains(resp, run.ID) || strings.Contains(resp, `"steps"`) {
		t.Fatalf("list runs: %d %s", code, resp)
	}
	if code, _ = do(t, srv, "GET", "/api/runs?limit=x", ""); code != 400 {
		t.Fatalf("bad limit: %d", code)
	}
	if code, _ = do(t, srv, "POST", "/api/runs/"+run.ID+"/cancel", ""); code != 409 {
		t.Fatalf("cancel finished run: %d", code)
	}
}

func TestRunCancelRoute(t *testing.T) {
	_, srv := newTestApp(t)
	p := mkPipeline(t, srv, "gate", approvalGraph)
	_, resp := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{}`)
	var run pipeline.Run
	mustNil(t, json.Unmarshal([]byte(resp), &run))
	if code, resp := do(t, srv, "POST", "/api/runs/"+run.ID+"/cancel", ""); code != 200 || strings.TrimSpace(resp) != "{}" {
		t.Fatalf("cancel: %d %s", code, resp)
	}
	if _, resp := do(t, srv, "GET", "/api/runs/"+run.ID, ""); !strings.Contains(resp, `"status":"cancelled"`) {
		t.Fatalf("after cancel: %s", resp)
	}
}

func waitingOn(r pipeline.Run, node string) bool {
	for _, s := range r.Steps {
		if s.NodeID == node && s.Status == "waiting" {
			return true
		}
	}
	return false
}

func TestExportYAML(t *testing.T) {
	_, srv := newTestApp(t)
	mkPipeline(t, srv, "deploy-api", `{"nodes":[{"id":"start","type":"start"},
		{"id":"helm","type":"helm","label":"Deploy: api","params":{"release":"api","chart":"oci://x/api","namespace":"prod","values":{"replicas":2,"tag":"true"}}}],
		"edges":[{"id":"e1","source":"start","target":"helm"}]}`)
	mkPipeline(t, srv, "other", approvalGraph)
	res := rawReq(t, srv, "GET", "/api/pipelines/export", testAdminToken, nil)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	got := string(body)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/yaml" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	for _, want := range []string{"name: deploy-api\n", "type: helm\n", `label: "Deploy: api"`, `tag: "true"`, "replicas: 2\n", "version: 1\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "---\n") != 2 {
		t.Fatalf("documents:\n%s", got)
	}
}

func TestReleasesRoute(t *testing.T) {
	app, srv := newTestApp(t)
	mustNil(t, app.pipes.AddRelease(bg, pipeline.Release{PipelineID: "p1", Env: "production", Version: "1.2.0", RunID: "r1"}, pipeline.Actor{Name: "tester"}))
	code, resp := do(t, srv, "GET", "/api/releases", "")
	if code != 200 || !strings.Contains(resp, `"envs":[{"key":"production"`) || !strings.Contains(resp, `"version":"1.2.0"`) {
		t.Fatalf("%d %s", code, resp)
	}
}

func TestEventsRoute(t *testing.T) {
	_, srv := newTestApp(t)
	mkPipeline(t, srv, "a", approvalGraph)
	code, resp := do(t, srv, "GET", "/api/events?type=pipeline.created", "")
	var evs []pipeline.Event
	if code != 200 || json.Unmarshal([]byte(resp), &evs) != nil || len(evs) != 1 || evs[0].ActorID != "env-token" {
		t.Fatalf("%d %s", code, resp)
	}
}

func TestExportYAMLHostile(t *testing.T) {
	_, srv := newTestApp(t)
	name := "a: b # c\n- d"
	params := map[string]any{"seconds": 1, "dash": "-x", "quoted": `"q"`, "yes": "Yes", "clock": "1:30", "tilde": "~",
		"del": "x\x7fy", "nel": "x\u0085y", "big": 1e21, "m": map[string]any{"": "v"}}
	body, err := json.Marshal(map[string]any{"project": "default", "name": name, "graph": map[string]any{
		"nodes": []any{map[string]any{"id": "start", "type": "start"}, map[string]any{"id": "w", "type": "wait", "params": params}},
		"edges": []any{map[string]any{"id": "e1", "source": "start", "target": "w"}},
	}})
	mustNil(t, err)
	if code, resp := do(t, srv, "POST", "/api/pipelines", string(body)); code != 200 {
		t.Fatalf("create: %d %s", code, resp)
	}
	_, got := do(t, srv, "GET", "/api/pipelines/export", "")
	for _, want := range []string{`name: "a: b # c\n- d"` + "\n", `dash: "-x"`, `quoted: "\"q\""`, `"yes": "Yes"`, `clock: "1:30"`,
		`tilde: "~"`, `"": v`, `del: "x\x7fy"`, `nel: "x\u0085y"`, "big: 1.0e+21\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "# c\n") || strings.ContainsAny(got, "\x7f\u0085") {
		t.Fatalf("raw control character in a scalar:\n%s", got)
	}
}

func TestPipelineChangesNeedTheirAuditEvent(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"project":"default"}`)
	graph := func(node string) string {
		return `{"nodes":[{"id":"start","type":"start"},` + node + `],"edges":[{"id":"e1","source":"start","target":"n"}]}`
	}
	gate := mkPipeline(t, srv, "gate", graph(`{"id":"n","type":"approval"}`))
	flag := mkPipeline(t, srv, "flag", graph(`{"id":"n","type":"flag","params":{"env":"production","flag":"f","enabled":true}}`))
	promote := mkPipeline(t, srv, "promote", graph(`{"id":"n","type":"promote","params":{"env":"production","version":"1.0"}}`))
	block := func(event string) (unblock func()) {
		t.Helper()
		_, err := app.db.Exec(`CREATE TRIGGER block BEFORE INSERT ON events WHEN NEW.type = '` + event + `' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		mustNil(t, err)
		return func() {
			t.Helper()
			_, err := app.db.Exec(`DROP TRIGGER block`)
			mustNil(t, err)
		}
	}
	start := func(p pipeline.Pipeline) (run pipeline.Run) {
		t.Helper()
		code, resp := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{}`)
		if code != 200 {
			t.Fatalf("start: %d %s", code, resp)
		}
		mustNil(t, json.Unmarshal([]byte(resp), &run))
		return run
	}
	waitFor := func(run pipeline.Run, status string) {
		t.Helper()
		var got pipeline.Run
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			_, resp := do(t, srv, "GET", "/api/runs/"+run.ID, "")
			mustNil(t, json.Unmarshal([]byte(resp), &got))
			if got.Status == status {
				return
			}
		}
		t.Fatalf("run is %q, want %q", got.Status, status)
	}

	unblock := block("run.started")
	if code, _ := do(t, srv, "POST", "/api/pipelines/"+gate.ID+"/runs", `{}`); code != 500 {
		t.Fatalf("start without its event: %d", code)
	}
	if runs, err := app.pipes.ListRuns(bg, gate.ID, 0); err != nil || len(runs) != 0 {
		t.Fatalf("runs without a start event: %+v %v", runs, err)
	}
	unblock()

	run := start(gate)
	waitFor(run, "waiting")
	unblock = block("step.approved")
	approve := "/api/runs/" + run.ID + "/steps/n/approve"
	if code, _ := do(t, srv, "POST", approve, `{"approve":true}`); code != 500 {
		t.Fatalf("approve without its event: %d", code)
	}
	unblock()
	if code, resp := do(t, srv, "POST", approve, `{"approve":true}`); code != 200 {
		t.Fatalf("approve again: %d %s", code, resp)
	}
	waitFor(run, "succeeded")

	unblock = block("flag.set_by_pipeline")
	waitFor(start(flag), "failed")
	if st, _ := app.store.StateOf("production", "f"); st.Enabled {
		t.Fatal("the flag changed without its event")
	}
	unblock()
	waitFor(start(flag), "succeeded")
	if st, _ := app.store.StateOf("production", "f"); !st.Enabled {
		t.Fatal("the flag did not change")
	}

	unblock = block("release.promoted")
	waitFor(start(promote), "failed")
	if rels, err := app.pipes.Releases(bg); err != nil || len(rels) != 0 {
		t.Fatalf("releases without an event: %+v %v", rels, err)
	}
	unblock()
}
