package contract

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var cases = []struct {
	name       string
	remoteOnly bool
	run        func(t *testing.T, s sdk)
}{
	{"request", false, testRequest},
	{"identity", false, testIdentity},
	{"values", false, testValues},
	{"framing", false, testFraming},
	{"unknown events", false, testUnknownEvents},
	{"large event", false, testLargeEvent},
	{"endless line", false, testEndlessLine},
	{"endless event", false, testEndlessEvent},
	{"broken event", false, testBrokenEvent},
	{"outage", false, testOutage},
	{"retried statuses", false, testRetriedStatuses},
	{"backoff", false, testBackoff},
	{"retry after", false, testRetryAfter},
	{"capped retry after", false, testCappedRetryAfter},
	{"invalid retry after", false, testInvalidRetryAfter},
	{"redirect", false, testRedirect},
	{"ready timeout", false, testReadyTimeout},
	{"denied", true, testDenied},
	{"denied later", true, testDeniedLater},
	{"silent stream", true, testSilentStream},
	{"silent connection", true, testSilentConnection},
	{"close", false, testClose},
	{"close before an answer", false, testCloseBeforeAnswer},
	{"close during a wait", false, testCloseDuringWait},
	{"experiment events", false, testExperimentEvents},
	{"experiment events off", false, testExperimentEventsOff},
	{"no running experiment", false, testNoRunningExperiment},
	{"experiment values", false, testExperimentValues},
	{"concurrent reads", false, testConcurrentReads},
	{"long units", false, testLongUnits},
	{"restarted experiment", false, testRestartedExperiment},
	{"early assignments", true, testEarlyAssignments},
	{"experiment outage", false, testExperimentOutage},
	{"flush on a timer", false, testFlushOnTimer},
	{"many events", false, testManyEvents},
	{"retried batch", false, testRetriedBatch},
	{"refused batch", false, testRefusedBatch},
	{"full queue", false, testFullQueue},
	{"hanging events", false, testHangingEvents},
	{"redirected events", false, testRedirectedEvents},
	{"real server", false, testRealServer},
}

func TestContract(t *testing.T) {
	selected := strings.Split(os.Getenv("BULLSHIP_CONTRACT_SDKS"), ",")
	for _, name := range selected {
		known := name == "" || name == "all" || slices.ContainsFunc(sdks, func(s sdk) bool { return s.name == name })
		if !known {
			t.Fatalf("BULLSHIP_CONTRACT_SDKS names an unknown SDK %q", name)
		}
	}
	for _, s := range sdks {
		if s.name != "go" && !slices.Contains(selected, s.name) && !slices.Contains(selected, "all") {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			s := s.prepare(t)
			for _, c := range cases {
				if c.remoteOnly && s.evaluatesConfig {
					continue
				}
				t.Run(c.name, func(t *testing.T) { c.run(t, s) })
			}
		})
	}
}

func connected(t *testing.T, s sdk, o options) (*server, *driver, *stream) {
	t.Helper()
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, o)
	c := srv.next(t)
	c.flags(t, map[string]any{"on": true, "count": 1})
	d.ready(t)
	return srv, d, c
}

func recovers(t *testing.T, srv *server, d *driver) {
	t.Helper()
	srv.next(t).flags(t, map[string]any{"count": 2})
	d.waitValue(t, "count", 2)
	if d.enabled(t, "on") {
		t.Fatal("a flag missing from the new snapshot is still on")
	}
}

func keepsValues(t *testing.T, d *driver) {
	t.Helper()
	if !d.enabled(t, "on") || !same(d.value(t, "count", 0), 1) {
		t.Fatal("the last values were lost")
	}
}

func testRequest(t *testing.T, s sdk) {
	want := map[string]any{"userId": "zażółć-🚩", "age": 42, "beta": true, "tags": []any{"a", "ü"}, "plan": map[string]any{"name": "pro"}}
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL+"/", options{env: "pre prod/ü", context: want})
	c := srv.next(t)
	path := "/api/environments/pre%20prod%2F%C3%BC/stream"
	if s.evaluatesConfig {
		path = "/api/environments/pre%20prod%2F%C3%BC/config/stream"
	}
	if c.uri != path {
		t.Errorf("request to %s, want %s", c.uri, path)
	}
	if got := c.header.Get("Authorization"); got != "Bearer bs_test_key" {
		t.Errorf("Authorization = %q", got)
	}
	if s.evaluatesConfig {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(c.header.Get("Bullship-Context"))
	if err != nil {
		t.Fatalf("Bullship-Context: %v", err)
	}
	var got any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Bullship-Context %q: %v", raw, err)
	}
	if !same(got, normalized(t, want)) {
		t.Errorf("Bullship-Context = %s", raw)
	}
}

func testIdentity(t *testing.T, s sdk) {
	if s.hidesIdentity {
		t.Skip("a browser cannot send the identity headers without a CORS change")
	}
	raw, err := os.ReadFile(filepath.Join(repositoryRoot(t), s.manifest))
	if err != nil {
		t.Fatal(err)
	}
	version := regexp.MustCompile(`(?i)(?:sdkVersion|\bversion)\s*(?:=\s*"|>)(\d+\.\d+\.\d+)`).FindSubmatch(raw)
	if version == nil {
		t.Fatalf("no version in %s", s.manifest)
	}
	first, _, c := connected(t, s, options{})
	if got, want := c.header.Get("User-Agent"), "bullship-"+s.name+"/"+string(version[1]); got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
	instance := c.header.Get("X-Bullship-Instance")
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(instance) {
		t.Errorf("X-Bullship-Instance = %q", instance)
	}
	c.end()
	if again := first.next(t).header.Get("X-Bullship-Instance"); again != instance {
		t.Errorf("X-Bullship-Instance changed from %q to %q", instance, again)
	}
	if _, _, other := connected(t, s, options{}); other.header.Get("X-Bullship-Instance") == instance {
		t.Error("two processes have the same X-Bullship-Instance")
	}
}

func testValues(t *testing.T, s sdk) {
	values := map[string]any{
		"yes": true, "no": false, "null": nil, "zero": 0, "one": 1, "price": 12.75, "large": 9007199254740991,
		"empty": "", "word": "true", "text": "zażółć 🚩 \"q\" \\ \n </script>", "list": []any{1, "a", nil},
		"object": map[string]any{"a": map[string]any{"b": []any{true}}}, "constructor": "own",
	}
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	c := srv.next(t)
	if d.enabled(t, "yes") || !same(d.value(t, "yes", "fallback"), "fallback") {
		t.Error("a flag has a value before the first snapshot")
	}
	c.flags(t, values)
	d.ready(t)
	for flag, want := range values {
		if got := d.value(t, flag, "fallback"); !same(got, normalized(t, want)) {
			t.Errorf("%s = %s, want %s", flag, printed(got), printed(want))
		}
		if got := d.enabled(t, flag); got != (flag == "yes") {
			t.Errorf("enabled %s = %v", flag, got)
		}
	}
	for _, flag := range []string{"missing", "toString", "__proto__"} {
		if got := d.value(t, flag, "fallback"); got != "fallback" || d.enabled(t, flag) {
			t.Errorf("the missing flag %s = %s", flag, printed(got))
		}
	}
}

func testFraming(t *testing.T, s sdk) {
	_, d, c := connected(t, s, options{})
	name := c.eventName()
	text := "zażółć 🚩"
	for i, frame := range []func(data string) string{
		func(data string) string { return "event: " + name + "\r\ndata: " + data + "\r\n\r\n" },
		func(data string) string { return "event:" + name + "\ndata:" + data + "\n\n" },
		func(data string) string {
			return ": ping\n\n: ping\nevent: " + name + "\n: event: other\ndata: " + data + "\n: ping\n\n: ping\n\n"
		},
		func(data string) string {
			return "event: " + name + "\ndata: " + strings.ReplaceAll(data, ",", ",\ndata: ") + "\n\n"
		},
		func(data string) string { return "id: 7\nretry: 1\nevent: " + name + "\ndata: " + data + "\nother\n\n" },
		func(data string) string { return "data: " + data + "\nevent: " + name + "\n\n" },
	} {
		raw := frame(c.data(t, map[string]any{"round": i, "text": text, "z": 1}))
		for _, part := range []string{raw, raw} {
			if err := c.write(part); err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
		}
		d.waitValue(t, "round", i)
		for j := range len(raw) {
			if err := c.write(strings.Replace(raw, `"z"`, `"y"`, 1)[j : j+1]); err != nil {
				t.Fatalf("frame %d in single bytes: %v", i, err)
			}
		}
		d.waitValue(t, "y", 1)
		if got := d.value(t, "text", ""); got != text {
			t.Errorf("frame %d: text = %q", i, got)
		}
	}
}

func testUnknownEvents(t *testing.T, s sdk) {
	_, d, c := connected(t, s, options{})
	other := c.data(t, map[string]any{"count": 9})
	raw := "event: other\ndata: " + other + "\n\ndata: " + other + "\n\nevent: other\ndata: not json\n\nevent: " + c.eventName() + "\n\n"
	if err := c.write(raw); err != nil {
		t.Fatal(err)
	}
	c.flags(t, map[string]any{"count": 1, "on": true, "last": true})
	d.waitValue(t, "last", true)
	keepsValues(t, d)
	select {
	case <-c.gone:
		t.Fatal("the client dropped the stream")
	default:
	}
}

func testLargeEvent(t *testing.T, s sdk) {
	_, d, c := connected(t, s, options{})
	c.flags(t, map[string]any{"text": strings.Repeat("ab", 4<<20), "count": 5})
	d.waitValue(t, "count", 5)
}

func pour(c *stream, prefix, part string) {
	if c.write(prefix) != nil {
		return
	}
	for sent := 0; sent < 17<<20; sent += len(part) {
		if c.write(part) != nil {
			return
		}
	}
}

func testEndlessLine(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{})
	pour(c, "event: "+c.eventName()+"\ndata: ", strings.Repeat("x", 64<<10))
	c.waitGone(t, soon)
	keepsValues(t, d)
	recovers(t, srv, d)
}

func testEndlessEvent(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{})
	pour(c, "event: "+c.eventName()+"\n", strings.Repeat("data: "+strings.Repeat("x", 1017)+"\n", 64))
	c.waitGone(t, soon)
	keepsValues(t, d)
	recovers(t, srv, d)
}

func testBrokenEvent(t *testing.T, s sdk) {
	for _, data := range []string{`null`, `[]`, `[1]`, `1`, `"text"`, `{"count":`, `{}}`} {
		t.Run(data, func(t *testing.T) {
			srv, d, c := connected(t, s, options{})
			if err := c.write("event: " + c.eventName() + "\ndata: " + data + "\n\n"); err != nil {
				t.Fatal(err)
			}
			c.waitGone(t, soon)
			keepsValues(t, d)
			recovers(t, srv, d)
		})
	}
}

func testOutage(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{})
	c.end()
	for range 3 {
		srv.next(t).refuse(http.StatusBadGateway)
		keepsValues(t, d)
	}
	recovers(t, srv, d)
}

func testRetriedStatuses(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	for _, status := range []int{400, 404, 408, 429, 500, 502, 503, 504} {
		srv.next(t).refuse(status)
	}
	srv.next(t).flags(t, map[string]any{"on": true})
	d.ready(t)
	if !d.enabled(t, "on") {
		t.Fatal("the flag is off after the server came back")
	}
}

func testBackoff(t *testing.T, s sdk) {
	for name, answer := range map[string]func(c *stream){
		"refused": func(c *stream) { c.refuse(http.StatusInternalServerError) },
		"empty stream": func(c *stream) {
			_ = c.write(": ping\n\n")
			c.end()
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t)
			d := s.start(t)
			d.connect(t, srv.URL, options{reconnectMs: 30_000})
			end := time.After(2 * time.Second)
			for count := 0; ; count++ {
				select {
				case c := <-srv.streams:
					answer(c)
				case <-end:
					if count == 0 || count > 8 {
						t.Fatalf("%d requests in 2 s", count)
					}
					return
				}
			}
		})
	}
}

func testRetryAfter(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{reconnectMs: 2000})
	first := srv.next(t)
	first.refuse(http.StatusServiceUnavailable, "Retry-After", "2")
	second := srv.next(t)
	if waited := second.at.Sub(first.at); waited < 1990*time.Millisecond {
		t.Fatalf("the client came back after %s", waited)
	}
	second.flags(t, map[string]any{"on": true})
	d.ready(t)
}

func testCappedRetryAfter(t *testing.T, s sdk) {
	srv := newServer(t)
	s.start(t).connect(t, srv.URL, options{reconnectMs: 100})
	srv.next(t).refuse(http.StatusServiceUnavailable, "Retry-After", "3600")
	srv.next(t)
}

func testInvalidRetryAfter(t *testing.T, s sdk) {
	srv := newServer(t)
	s.start(t).connect(t, srv.URL, options{reconnectMs: 100})
	for _, value := range []string{"soon", "-5", "99999999999999999999999", "Fri, 31 Dec 2100 23:59:59 GMT", ""} {
		srv.next(t).refuse(http.StatusServiceUnavailable, "Retry-After", value)
	}
	srv.next(t)
}

func testRedirect(t *testing.T, s sdk) {
	var reached atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer other.Close()
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	for _, status := range []int{301, 302, 303, 307, 308} {
		srv.next(t).refuse(status, "Location", other.URL+"/stream")
	}
	srv.next(t).flags(t, map[string]any{"on": true})
	d.ready(t)
	if n := reached.Load(); n > 0 {
		t.Fatalf("%d requests reached the other origin", n)
	}
}

func testReadyTimeout(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	c := srv.next(t)
	if d.ask(t, map[string]any{"op": "ready", "timeoutMs": 200}).Error == "" {
		t.Fatal("ready succeeded without a snapshot")
	}
	c.flags(t, map[string]any{"on": true})
	d.ready(t)
}

func testDenied(t *testing.T, s sdk) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := newServer(t)
		d := s.start(t)
		d.connect(t, srv.URL, options{})
		srv.next(t).refuse(status)
		start := time.Now()
		if d.ask(t, map[string]any{"op": "ready", "timeoutMs": 10_000}).Error == "" {
			t.Fatalf("ready succeeded after %d", status)
		}
		if waited := time.Since(start); waited > soon {
			t.Fatalf("ready failed only after %s", waited)
		}
		srv.quiet(t, 500*time.Millisecond)
		d.close(t)
	}
}

func testDeniedLater(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{})
	c.end()
	srv.next(t).refuse(http.StatusUnauthorized)
	srv.quiet(t, 500*time.Millisecond)
	keepsValues(t, d)
	d.close(t)
}

func testSilentStream(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{idleMs: 1000})
	for range 6 {
		time.Sleep(300 * time.Millisecond)
		if err := c.write(": ping\n\n"); err != nil {
			t.Fatalf("the client dropped an active stream: %v", err)
		}
	}
	c.waitGone(t, soon)
	keepsValues(t, d)
	recovers(t, srv, d)
}

func testSilentConnection(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{idleMs: 500})
	srv.next(t).waitGone(t, soon)
	srv.next(t).flags(t, map[string]any{"on": true})
	d.ready(t)
}

func closesQuickly(t *testing.T, srv *server, d *driver) {
	t.Helper()
	if took := d.close(t); took > 3*time.Second {
		t.Errorf("close took %s", took)
	}
	d.close(t)
	srv.quiet(t, 300*time.Millisecond)
	if err := d.in.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.exited:
	case <-time.After(soon):
		t.Error("the process did not end after close")
	}
}

func testClose(t *testing.T, s sdk) {
	srv, d, c := connected(t, s, options{})
	time.Sleep(100 * time.Millisecond)
	d.close(t)
	c.waitGone(t, 3*time.Second)
	if !s.closeEndsReads {
		keepsValues(t, d)
	}
	closesQuickly(t, srv, d)
}

func testCloseBeforeAnswer(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{})
	c := srv.next(t)
	closesQuickly(t, srv, d)
	c.waitGone(t, 3*time.Second)
}

func testCloseDuringWait(t *testing.T, s sdk) {
	srv := newServer(t)
	d := s.start(t)
	d.connect(t, srv.URL, options{reconnectMs: 30_000})
	srv.next(t).refuse(http.StatusServiceUnavailable, "Retry-After", "30")
	time.Sleep(200 * time.Millisecond)
	closesQuickly(t, srv, d)
}
