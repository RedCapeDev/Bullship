package contract

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
)

const (
	answerLimit = 15 * time.Second
	soon        = 5 * time.Second
)

type sdk struct {
	name            string
	build           [][]string
	run             []string
	env             []string
	manifest        string
	evaluatesConfig bool
	hidesIdentity   bool
	closeEndsReads  bool
}

var sdks = []sdk{
	{
		name:            "go",
		build:           [][]string{{"go", "build", "-o", "$TMP/driver", "./sdk/contract/drivers/go"}},
		run:             []string{"$TMP/driver"},
		manifest:        "sdk/go/metrics.go",
		evaluatesConfig: true,
	},
	{
		name:          "js",
		build:         [][]string{{"npm", "--prefix", "sdk/js", "run", "build"}},
		run:           []string{"node", "sdk/contract/drivers/driver.mjs"},
		hidesIdentity: true,
	},
	{
		name:     "python",
		run:      []string{"python3", "sdk/contract/drivers/driver.py"},
		env:      []string{"PYTHONPATH=sdk/python/src"},
		manifest: "sdk/python/pyproject.toml",
	},
	{
		name:     "ruby",
		run:      []string{"ruby", "-Isdk/ruby/lib", "sdk/contract/drivers/driver.rb"},
		manifest: "sdk/ruby/bullship-sdk.gemspec",
	},
	{
		name:     "php",
		run:      []string{"php", "sdk/contract/drivers/driver.php"},
		manifest: "sdk/go/metrics.go",
	},
	{
		name: "java",
		build: [][]string{{"mvn", "--batch-mode", "-q", "--file", "sdk/java/pom.xml", "test-compile",
			"org.apache.maven.plugins:maven-dependency-plugin:3.8.1:build-classpath", "-Dmdep.outputFile=target/classpath"}},
		run:      []string{"sh", "-c", `exec java -Dfile.encoding=UTF-8 -Dstdout.encoding=UTF-8 -cp "sdk/java/target/classes:sdk/java/target/test-classes:$(cat sdk/java/target/classpath)" io.bullship.sdk.ContractDriver`},
		manifest: "sdk/java/pom.xml",
	},
	{
		name:     "dotnet",
		build:    [][]string{{"dotnet", "build", "sdk/dotnet/Bullship.Sdk.Contract", "--configuration", "Release", "--output", "$TMP/driver"}},
		run:      []string{"dotnet", "$TMP/driver/Bullship.Sdk.Contract.dll"},
		manifest: "sdk/dotnet/Bullship.Sdk/Bullship.Sdk.csproj",
	},
	{
		name:           "rust",
		closeEndsReads: true,
		build:          [][]string{{"cargo", "build", "--quiet", "--manifest-path", "sdk/rust/Cargo.toml", "--example", "contract"}},
		run:            []string{"sdk/rust/target/debug/examples/contract"},
		manifest:       "sdk/rust/Cargo.toml",
	},
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func (s sdk) prepare(t *testing.T) sdk {
	t.Helper()
	root, tmp := repositoryRoot(t), t.TempDir()
	expand := func(args []string) []string {
		out := make([]string, len(args))
		for i, a := range args {
			out[i] = strings.Replace(a, "$TMP", tmp, 1)
		}
		return out
	}
	for _, args := range s.build {
		args = expand(args)
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build the %s driver: %v\n%s", s.name, err, out)
		}
	}
	s.run = expand(s.run)
	return s
}

type stream struct {
	header    http.Header
	uri       string
	at        time.Time
	local     bool
	w         http.ResponseWriter
	gone      <-chan struct{}
	finished  chan struct{}
	finish    sync.Once
	connected bool
}

func (c *stream) end() { c.finish.Do(func() { close(c.finished) }) }

func (c *stream) refuse(status int, header ...string) {
	for i := 0; i < len(header); i += 2 {
		c.w.Header().Set(header[i], header[i+1])
	}
	c.w.WriteHeader(status)
	c.end()
}

func (c *stream) write(raw string) error {
	if !c.connected {
		c.connected = true
		c.w.Header().Set("Content-Type", "text/event-stream")
	}
	if _, err := io.WriteString(c.w, raw); err != nil {
		return err
	}
	return http.NewResponseController(c.w).Flush()
}

func (c *stream) eventName() string {
	if c.local {
		return "config"
	}
	return "flags"
}

func (c *stream) data(t *testing.T, values map[string]any) string {
	t.Helper()
	var payload any = values
	if c.local {
		cfg := eval.Config{Version: 1, Flags: map[string]eval.Flag{}}
		for key, value := range values {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Flags[key] = eval.Flag{Key: key, Enabled: true, Default: raw}
		}
		payload = cfg
	}
	out, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (c *stream) flags(t *testing.T, values map[string]any) {
	t.Helper()
	if err := c.write("event: " + c.eventName() + "\ndata: " + c.data(t, values) + "\n\n"); err != nil {
		t.Fatalf("send flags: %v", err)
	}
}

func (c *stream) waitGone(t *testing.T, limit time.Duration) {
	t.Helper()
	select {
	case <-c.gone:
	case <-time.After(limit):
		t.Fatalf("the client kept the connection for %s", limit)
	}
}

type server struct {
	*httptest.Server
	streams chan *stream
	posts   chan post
	answer  atomic.Pointer[func(w http.ResponseWriter, r *http.Request)]
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{streams: make(chan *stream, 1000), posts: make(chan post, 1000)}
	stop := make(chan struct{})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			s.receive(w, r)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/stream") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		c := &stream{
			header: r.Header.Clone(), uri: r.RequestURI, at: time.Now(),
			local: strings.HasSuffix(r.URL.Path, "/config/stream"),
			w:     w, gone: r.Context().Done(), finished: make(chan struct{}),
		}
		s.streams <- c
		select {
		case <-c.finished:
		case <-stop:
		}
	}))
	t.Cleanup(func() {
		close(stop)
		s.CloseClientConnections()
		s.Close()
	})
	return s
}

func (s *server) next(t *testing.T) *stream {
	t.Helper()
	select {
	case c := <-s.streams:
		return c
	case <-time.After(soon):
		t.Fatalf("no stream request within %s", soon)
		return nil
	}
}

func (s *server) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case <-s.streams:
		t.Fatal("the client connected again")
	case <-time.After(d):
	}
}

type options struct {
	env         string
	context     map[string]any
	reconnectMs int
	idleMs      int
	experiments bool
	key         string
}

type answer struct {
	Error string `json:"error"`
	Value any    `json:"value"`
}

type driver struct {
	sdk     sdk
	in      io.WriteCloser
	answers chan answer
	exited  chan struct{}
	stderr  *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s sdk) start(t *testing.T) *driver {
	t.Helper()
	cmd := exec.Command(s.run[0], s.run[1:]...)
	cmd.Dir = repositoryRoot(t)
	cmd.Env = append(os.Environ(), s.env...)
	cmd.WaitDelay = time.Second
	d := &driver{sdk: s, answers: make(chan answer), exited: make(chan struct{}), stderr: &syncBuffer{}}
	cmd.Stderr = d.stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	d.in = in
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the %s driver: %v", s.name, err)
	}
	go func() {
		defer close(d.exited)
		defer close(d.answers)
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 64<<20)
		for lines.Scan() {
			var a answer
			if err := json.Unmarshal(lines.Bytes(), &a); err != nil {
				a.Error = fmt.Sprintf("driver printed %q", lines.Text())
			}
			d.answers <- a
		}
		_ = cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		for range d.answers {
		}
		<-d.exited
		if t.Failed() {
			t.Logf("stderr of the %s driver:\n%.4000s", s.name, d.stderr)
		}
	})
	return d
}

func (d *driver) ask(t *testing.T, command map[string]any) answer {
	t.Helper()
	line, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.in.Write(append(line, '\n')); err != nil {
		t.Fatalf("%v: %v", command["op"], err)
	}
	select {
	case a, ok := <-d.answers:
		if !ok {
			t.Fatalf("the driver ended during %v", command["op"])
		}
		return a
	case <-time.After(answerLimit):
		t.Fatalf("no answer to %v within %s", command["op"], answerLimit)
		return answer{}
	}
}

func (d *driver) must(t *testing.T, command map[string]any) any {
	t.Helper()
	a := d.ask(t, command)
	if a.Error != "" {
		t.Fatalf("%v: %s", command["op"], a.Error)
	}
	return a.Value
}

func (d *driver) connect(t *testing.T, url string, o options) {
	t.Helper()
	if o.env == "" {
		o.env = "production"
	}
	if o.context == nil {
		o.context = map[string]any{"userId": "42"}
	}
	if o.reconnectMs == 0 {
		o.reconnectMs = 50
	}
	if o.idleMs == 0 {
		o.idleMs = 50_000
	}
	if o.key == "" {
		o.key = "bs_test_key"
	}
	d.must(t, map[string]any{
		"op": "new", "url": url, "key": o.key, "env": o.env, "context": o.context,
		"reconnectMs": o.reconnectMs, "idleMs": o.idleMs, "experiments": o.experiments,
	})
}

func (d *driver) ready(t *testing.T) {
	t.Helper()
	d.must(t, map[string]any{"op": "ready", "timeoutMs": soon.Milliseconds()})
}

func (d *driver) enabled(t *testing.T, flag string) bool {
	t.Helper()
	v, ok := d.must(t, map[string]any{"op": "enabled", "flag": flag}).(bool)
	if !ok {
		t.Fatalf("enabled %s is not a boolean", flag)
	}
	return v
}

func (d *driver) value(t *testing.T, flag string, fallback any) any {
	t.Helper()
	return d.must(t, map[string]any{"op": "value", "flag": flag, "fallback": fallback})
}

func (d *driver) waitValue(t *testing.T, flag string, want any) {
	t.Helper()
	expected := normalized(t, want)
	end := time.Now().Add(soon)
	for {
		got := d.value(t, flag, "no value")
		if same(got, expected) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s = %.200s, want %.200s", flag, printed(got), printed(expected))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (d *driver) close(t *testing.T) time.Duration {
	t.Helper()
	start := time.Now()
	d.must(t, map[string]any{"op": "close"})
	return time.Since(start)
}

func normalized(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func printed(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return strconv.Quote(err.Error())
	}
	return string(raw)
}

func same(a, b any) bool { return printed(a) == printed(b) }
