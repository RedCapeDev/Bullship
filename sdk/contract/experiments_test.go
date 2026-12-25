package contract

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/config"
	bullship "github.com/redcapedev/bullship/internal/server"
)

const (
	batchLimit = 500
	queueLimit = 10_000
)

type assignment struct {
	Experiment string   `json:"experiment"`
	Unit       string   `json:"unit"`
	Variant    int      `json:"variant"`
	Metrics    []string `json:"metrics"`
}

type event struct {
	Experiment string   `json:"experiment"`
	Unit       string   `json:"unit"`
	Variant    *int     `json:"variant"`
	Metric     string   `json:"metric"`
	Value      *float64 `json:"value"`
	At         int64    `json:"at"`
}

type post struct {
	path      string
	header    http.Header
	body      string
	ID        string  `json:"id"`
	Exposures []event `json:"exposures"`
	Values    []event `json:"values"`
}

func (s *server) receive(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	p := post{path: r.URL.Path, header: r.Header.Clone(), body: string(body)}
	if json.Unmarshal(body, &p) != nil {
		p.ID = "not JSON"
	}
	if p.path == "/api/metrics" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.posts <- p
	if answer := s.answer.Load(); answer != nil {
		(*answer)(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) answerEvents(answer http.HandlerFunc) {
	plain := (func(http.ResponseWriter, *http.Request))(answer)
	s.answer.Store(&plain)
}

func (s *server) answerStatus(status int) {
	s.answerEvents(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
}

func (s *server) nextPost(t *testing.T, limit time.Duration) post {
	t.Helper()
	select {
	case p := <-s.posts:
		return p
	case <-time.After(limit):
		t.Fatalf("no experiment events within %s", limit)
		return post{}
	}
}

func (s *server) noPost(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case p := <-s.posts:
		t.Fatalf("unexpected experiment events: %.500s", p.body)
	case <-time.After(d):
	}
}

func (s *server) remainingPosts(sent ...post) []post {
	out := sent
	for {
		select {
		case p := <-s.posts:
			if !slices.ContainsFunc(out, func(known post) bool { return known.ID == p.ID }) {
				out = append(out, p)
			}
		default:
			return out
		}
	}
}

func (c *stream) assigned(t *testing.T, assignments map[string]assignment, values map[string]any) {
	t.Helper()
	if !c.local {
		raw, err := json.Marshal(assignments)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.write("event: experiments\ndata: " + string(raw) + "\n\n"); err != nil {
			t.Fatal(err)
		}
		c.flags(t, values)
		return
	}
	var cfg eval.Config
	if err := json.Unmarshal([]byte(c.data(t, values)), &cfg); err != nil {
		t.Fatal(err)
	}
	for flag, a := range assignments {
		f := cfg.Flags[flag]
		variants := make([]eval.Variant, a.Variant+1)
		for i := range variants {
			variants[i] = eval.Variant{Value: json.RawMessage(`"other"`)}
		}
		variants[a.Variant] = eval.Variant{Value: f.Default, Weight: 1000}
		f.Rules = []eval.Rule{{Variants: variants}}
		f.Experiment = &eval.Experiment{Key: a.Experiment, UnitAttr: "userId", Metrics: a.Metrics}
		cfg.Flags[flag] = f
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.write("event: config\ndata: " + string(raw) + "\n\n"); err != nil {
		t.Fatal(err)
	}
}

func buttonTest(unit string) map[string]assignment {
	return map[string]assignment{"button": {Experiment: "exp", Unit: unit, Variant: 1, Metrics: []string{"buy", "visit"}}}
}

func measured(t *testing.T, s sdk) (*server, *driver, *stream) {
	t.Helper()
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{experiments: true})
	c := srv.next(t)
	c.assigned(t, buttonTest("42"), map[string]any{"button": "green", "on": true})
	d.ready(t)
	return srv, d, c
}

func (d *driver) track(t *testing.T, metric string, value any, count int) {
	t.Helper()
	d.must(t, map[string]any{"op": "track", "metric": metric, "value": value, "count": count})
}

func numbers(events []event) []float64 {
	out := []float64{}
	for _, e := range events {
		if e.Value != nil {
			out = append(out, *e.Value)
		}
	}
	return out
}

func testExperimentEvents(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{experiments: true})
	c := srv.next(t)
	if got := c.header.Get("Bullship-Experiments"); !c.local && got != "1" {
		t.Errorf("Bullship-Experiments = %q", got)
	}
	d.value(t, "button", "early")
	d.track(t, "buy", 1, 1)
	c.assigned(t, buttonTest("42"), map[string]any{"button": "green", "on": true})
	d.ready(t)
	before := time.Now().UnixMilli()
	for range 5 {
		if got := d.value(t, "button", "blue"); got != "green" {
			t.Errorf("button = %v", got)
		}
	}
	d.enabled(t, "button")
	d.enabled(t, "on")
	d.value(t, "missing", nil)
	d.track(t, "buy", 12.5, 1)
	d.close(t)
	d.close(t)
	d.track(t, "buy", 2, 1)
	d.value(t, "button", "blue")
	p := srv.nextPost(t, time.Second)
	srv.noPost(t, 300*time.Millisecond)
	if p.path != "/api/experiment-events" || p.header.Get("Authorization") != "Bearer bs_test_key" || !strings.HasPrefix(p.header.Get("Content-Type"), "application/json") {
		t.Errorf("request to %s with %v", p.path, p.header)
	}
	if !s.hidesIdentity && (!strings.HasPrefix(p.header.Get("User-Agent"), "bullship-"+s.name+"/") || p.header.Get("X-Bullship-Instance") != c.header.Get("X-Bullship-Instance")) {
		t.Errorf("identity headers = %v", p.header)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(p.ID) {
		t.Errorf("id = %q", p.ID)
	}
	if len(p.Exposures) != 1 || len(p.Values) != 1 {
		t.Fatalf("events = %s", p.body)
	}
	exposure, value := p.Exposures[0], p.Values[0]
	if exposure.Experiment != "exp" || exposure.Unit != "42" || exposure.Variant == nil || *exposure.Variant != 1 {
		t.Errorf("exposure in %s", p.body)
	}
	if value.Experiment != "exp" || value.Unit != "42" || value.Metric != "buy" || value.Value == nil || *value.Value != 12.5 {
		t.Errorf("value in %s", p.body)
	}
	if now := time.Now().UnixMilli(); exposure.At < before || value.At < exposure.At || value.At > now {
		t.Errorf("times %d and %d are not between %d and %d", exposure.At, value.At, before, now)
	}
}

func testExperimentEventsOff(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	c := srv.next(t)
	if got := c.header.Get("Bullship-Experiments"); got != "" {
		t.Errorf("Bullship-Experiments = %q", got)
	}
	c.assigned(t, buttonTest("42"), map[string]any{"button": "green"})
	d.ready(t)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, 1)
	d.close(t)
	srv.noPost(t, 300*time.Millisecond)
}

func testNoRunningExperiment(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{experiments: true})
	srv.next(t).assigned(t, map[string]assignment{}, map[string]any{"button": "green"})
	d.ready(t)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, 1)
	d.close(t)
	srv.noPost(t, 300*time.Millisecond)
}

func testExperimentValues(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{experiments: true})
	assignments := buttonTest("42")
	assignments["title"] = assignment{Experiment: "other", Unit: "42", Metrics: []string{"visit"}}
	srv.next(t).assigned(t, assignments, map[string]any{"button": "green", "title": "a"})
	d.ready(t)
	for _, value := range []any{nil, 0, -3, 1e12, -1e12, 1.1e12, -1.1e12, "NaN", "Infinity", "-Infinity"} {
		d.track(t, "buy", value, 1)
	}
	d.track(t, "unknown", 5, 1)
	d.track(t, "visit", 7, 1)
	d.close(t)
	p := srv.nextPost(t, time.Second)
	if got, want := printed(numbers(p.Values)), printed([]float64{1, 0, -3, 1e12, -1e12, 7, 7}); got != want {
		t.Fatalf("values = %s, want %s", got, want)
	}
	if visits := p.Values[5:]; visits[0].Experiment == visits[1].Experiment {
		t.Errorf("a metric of two experiments gave %s", p.body)
	}
}

func testConcurrentReads(t *testing.T, s sdk) {
	srv, d, _ := measured(t, s)
	d.must(t, map[string]any{"op": "readMany", "flag": "button", "count": 2000})
	d.close(t)
	if p := srv.nextPost(t, time.Second); len(p.Exposures) != 1 {
		t.Fatalf("%d exposures of one user", len(p.Exposures))
	}
}

func testLongUnits(t *testing.T, s sdk) {
	for unit, want := range map[string]int{strings.Repeat("a", 128): 1, strings.Repeat("a", 129): 0, strings.Repeat("ż", 64): 1, strings.Repeat("ż", 65): 0} {
		srv := newServer(t)
		d := s.start(t)
		d.connect(t, srv.URL, options{experiments: true, context: map[string]any{"userId": unit}})
		srv.next(t).assigned(t, buttonTest(unit), map[string]any{"button": "green"})
		d.ready(t)
		d.value(t, "button", "blue")
		d.track(t, "buy", 1, 1)
		d.close(t)
		events := 0
		for _, p := range srv.remainingPosts() {
			events += len(p.Exposures) + len(p.Values)
		}
		if events != 2*want {
			t.Errorf("a unit of %d bytes gave %d events", len(unit), events)
		}
	}
}

func testRestartedExperiment(t *testing.T, s sdk) {
	srv, d, c := measured(t, s)
	d.value(t, "button", "blue")
	c.assigned(t, buttonTest("42"), map[string]any{"button": "green", "round": 1})
	d.waitValue(t, "round", 1)
	d.value(t, "button", "blue")
	c.assigned(t, map[string]assignment{}, map[string]any{"button": "green", "round": 2})
	d.waitValue(t, "round", 2)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, 1)
	c.assigned(t, buttonTest("42"), map[string]any{"button": "green", "round": 3})
	d.waitValue(t, "round", 3)
	d.value(t, "button", "blue")
	d.close(t)
	if p := srv.nextPost(t, time.Second); len(p.Exposures) != 2 || len(p.Values) != 0 {
		t.Fatalf("events = %s", p.body)
	}
}

func testEarlyAssignments(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{experiments: true})
	c := srv.next(t)
	c.flags(t, map[string]any{"button": "green"})
	d.ready(t)
	early, err := json.Marshal(buttonTest("42"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.write("event: experiments\ndata: " + string(early) + "\n\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	d.value(t, "button", "blue")
	c.end()
	srv.next(t).flags(t, map[string]any{"button": "green", "round": 2})
	d.waitValue(t, "round", 2)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, 1)
	d.close(t)
	srv.noPost(t, 300*time.Millisecond)
}

func testExperimentOutage(t *testing.T, s sdk) {
	srv, d, c := measured(t, s)
	c.end()
	srv.next(t).refuse(http.StatusBadGateway)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, 1)
	d.close(t)
	if p := srv.nextPost(t, time.Second); len(p.Exposures) != 1 || len(p.Values) != 1 {
		t.Fatalf("events = %s", p.body)
	}
}

func testFlushOnTimer(t *testing.T, s sdk) {
	srv, d, _ := measured(t, s)
	d.track(t, "buy", 1, 1)
	srv.noPost(t, 5*time.Second)
	srv.nextPost(t, 8*time.Second)
	d.track(t, "buy", 2, 1)
	if p := srv.nextPost(t, 13*time.Second); printed(numbers(p.Values)) != "[2]" {
		t.Fatalf("second batch = %s", p.body)
	}
}

func testManyEvents(t *testing.T, s sdk) {
	srv, d, _ := measured(t, s)
	d.value(t, "button", "blue")
	d.track(t, "buy", 1, batchLimit)
	first := srv.nextPost(t, soon)
	d.track(t, "buy", 1, 700)
	d.close(t)
	ids, exposures, values := map[string]bool{}, 0, 0
	for _, p := range srv.remainingPosts(first) {
		if n := len(p.Exposures) + len(p.Values); n == 0 || n > batchLimit {
			t.Errorf("a batch of %d events", n)
		}
		ids[p.ID] = true
		exposures += len(p.Exposures)
		values += len(p.Values)
	}
	if exposures != 1 || values != batchLimit+700 || len(ids) < 3 {
		t.Fatalf("%d exposures and %d values in %d batches", exposures, values, len(ids))
	}
}

func testRetriedBatch(t *testing.T, s sdk) {
	for name, answer := range map[string]http.HandlerFunc{
		"500": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"408": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(408) },
		"429": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) },
		"no response": func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, d, _ := measured(t, s)
			srv.answerEvents(answer)
			d.track(t, "buy", 1, batchLimit)
			failed := srv.nextPost(t, soon)
			d.track(t, "buy", 2, batchLimit+100)
			srv.noPost(t, time.Second)
			srv.answerStatus(http.StatusNoContent)
			d.close(t)
			again := srv.nextPost(t, time.Second)
			if again.body != failed.body {
				t.Fatalf("the retry has another body: id %s and %s", failed.ID, again.ID)
			}
			values := 0
			for _, p := range srv.remainingPosts() {
				values += len(p.Values)
			}
			if want := 2*batchLimit + 100 - len(again.Values); values != want {
				t.Fatalf("%d later values, want %d", values, want)
			}
		})
	}
}

func testRefusedBatch(t *testing.T, s sdk) {
	for _, status := range []int{400, 401, 403, 413} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv, d, _ := measured(t, s)
			srv.answerStatus(status)
			d.track(t, "buy", 1, batchLimit)
			srv.nextPost(t, soon)
			time.Sleep(200 * time.Millisecond)
			d.close(t)
			for _, p := range srv.remainingPosts() {
				t.Errorf("a refused batch was followed by %d values", len(p.Values))
			}
		})
	}
}

func testFullQueue(t *testing.T, s sdk) {
	srv, d, _ := measured(t, s)
	srv.answerStatus(http.StatusServiceUnavailable)
	d.track(t, "buy", 1, 3*queueLimit)
	srv.nextPost(t, soon)
	time.Sleep(200 * time.Millisecond)
	srv.answerStatus(http.StatusNoContent)
	d.close(t)
	values := 0
	for _, p := range srv.remainingPosts() {
		values += len(p.Values)
	}
	if values < queueLimit || values > queueLimit+batchLimit {
		t.Fatalf("%d values arrived, want %d to %d", values, queueLimit, queueLimit+batchLimit)
	}
}

func testHangingEvents(t *testing.T, s sdk) {
	srv, d, c := measured(t, s)
	srv.answerEvents(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	d.track(t, "buy", 1, batchLimit)
	srv.nextPost(t, soon)
	c.assigned(t, buttonTest("42"), map[string]any{"button": "red"})
	d.waitValue(t, "button", "red")
	if took := d.close(t); took > 7*time.Second {
		t.Fatalf("close took %s", took)
	}
}

func testRedirectedEvents(t *testing.T, s sdk) {
	var reached atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer other.Close()
	srv, d, _ := measured(t, s)
	srv.answerEvents(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	d.track(t, "buy", 1, 1)
	d.close(t)
	srv.nextPost(t, time.Second)
	if reached.Load() > 0 {
		t.Fatal("the events reached the other origin")
	}
}

func testRealServer(t *testing.T, s sdk) {
	const admin = "bs_admin_testtoken0000000000000000"
	app, err := bullship.New(config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	call := func(method, path, body string) string {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode > 299 {
			t.Fatalf("%s %s: %d %s %v", method, path, res.StatusCode, out, err)
		}
		return string(out)
	}
	call("PUT", "/api/flags/button", `{"project":"default"}`)
	call("PUT", "/api/environments/production/flags/button", `{"enabled":true,"default":"off","rules":[{"variants":[{"value":"blue","weight":500},{"value":"green","weight":500}]}]}`)
	call("PUT", "/api/experiments/exp", `{"flag":"button","env":"production","rule":0,"control":0,"metrics":[{"key":"buy","kind":"value","direction":"increase","primary":true}]}`)
	call("POST", "/api/experiments/exp/start", "")
	var key struct{ Token string }
	if err := json.Unmarshal([]byte(call("POST", "/api/api-keys", `{"name":"k","type":"server","env":"production"}`)), &key); err != nil {
		t.Fatal(err)
	}
	for _, unit := range []any{"zażółć", 42} {
		d := s.start(t)
		d.connect(t, srv.URL, options{key: key.Token, experiments: true, context: map[string]any{"userId": unit}})
		d.ready(t)
		if got := d.value(t, "button", "off"); got != "blue" && got != "green" {
			t.Fatalf("button = %v", got)
		}
		d.track(t, "buy", 2.5, 1)
		d.close(t)
	}
	var results struct {
		Mismatched int64
		Metrics    []struct {
			Arms []struct {
				Units int64
				Sum   float64
			}
		}
	}
	if err := json.Unmarshal([]byte(call("GET", "/api/experiments/exp/results", "")), &results); err != nil {
		t.Fatal(err)
	}
	units, sum := int64(0), 0.0
	for _, arm := range results.Metrics[0].Arms {
		units += arm.Units
		sum += arm.Sum
	}
	if units != 2 || sum != 5 || results.Mismatched != 0 {
		t.Fatalf("results: %d units, sum %v, %d mismatched", units, sum, results.Mismatched)
	}
}
