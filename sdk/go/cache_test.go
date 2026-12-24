package bullship

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

func cacheTiming(t *testing.T, wait, interval time.Duration) {
	t.Helper()
	oldWait, oldInterval := cacheWait, cacheWriteInterval
	cacheWait, cacheWriteInterval = wait, interval
	t.Cleanup(func() { cacheWait, cacheWriteInterval = oldWait, oldInterval })
}

type errorLog struct {
	mu   sync.Mutex
	list []string
}

func (l *errorLog) add(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, err.Error())
}

func (l *errorLog) has(part string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.list {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

func startCached(t *testing.T, url, file string) (*Client, *errorLog) {
	t.Helper()
	log := &errorLog{}
	c, err := New(context.Background(), Options{URL: url, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond, CacheFile: file, OnError: log.add})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, log
}

func writeRecord(t *testing.T, url, env string, cfg *eval.Config) string {
	t.Helper()
	data, err := json.Marshal(cacheRecord{URL: url, Env: env, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, data)
}

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "flags.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func downURL() string {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

func slowServer(t *testing.T) (*httptest.Server, func()) {
	t.Helper()
	f := newFakeServer(t, cfgWith(2, false))
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			f.handle(w, r)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	return srv, sync.OnceFunc(func() { close(release) })
}

func pl(c *Client, def bool) bool {
	return c.Bool("f", map[string]any{"country": "PL"}, def)
}

func fileVersion(file string) int64 {
	data, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	var record cacheRecord
	if json.Unmarshal(data, &record) != nil || record.Config == nil {
		return 0
	}
	return record.Config.Version
}

func TestCacheUsedWhenServerIsDown(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	url := downURL()
	c, _ := startCached(t, url+"/", writeRecord(t, url, "production", cfgWith(1, true)))
	waitReady(t, c)
	if !pl(c, false) {
		t.Fatal("cached value not used")
	}
}

func TestCacheUsedWhenServerIsSlowAndLiveReplacesIt(t *testing.T) {
	cacheTiming(t, 10*time.Millisecond, time.Millisecond)
	srv, release := slowServer(t)
	defer release()
	file := writeRecord(t, srv.URL, "production", cfgWith(1, true))
	c, _ := startCached(t, srv.URL, file)
	waitReady(t, c)
	if !pl(c, false) {
		t.Fatal("cached value not used")
	}
	release()
	eventually(t, func() bool { return !pl(c, true) })
	eventually(t, func() bool { return fileVersion(file) == 2 })
}

func TestCacheIgnored(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	url := downURL()
	big := append([]byte(`{"url":"`+url+`"`), make([]byte, maxConfigBytes)...)
	cases := []struct{ name, file, want string }{
		{"environment", writeRecord(t, url, "staging", cfgWith(1, true)), "another URL or environment"},
		{"url", writeRecord(t, "http://elsewhere", "production", cfgWith(1, true)), "another URL or environment"},
		{"broken", writeFile(t, []byte(`{"url":`)), "decode"},
		{"no config", writeFile(t, []byte(`{"url":"`+url+`","env":"production"}`)), "no config"},
		{"too big", writeFile(t, big), "larger than"},
		{"directory", t.TempDir(), "not a regular file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, log := startCached(t, url, tc.file)
			<-c.loaderDone
			if !log.has(tc.want) {
				t.Fatalf("errors = %v", log.list)
			}
			if _, reason, _ := c.Value("f", nil); reason != "not_ready" {
				t.Fatalf("reason = %q", reason)
			}
		})
	}
}

func TestMissingCacheFileIsNotAnError(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	c, log := startCached(t, downURL(), filepath.Join(t.TempDir(), "none.json"))
	<-c.loaderDone
	if log.has("cache file") {
		t.Fatalf("errors = %v", log.list)
	}
}

func TestCacheNeverUsedAfterRefusal(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		for _, path := range []string{"both", "stream", "poll"} {
			t.Run(http.StatusText(status)+" "+path, func(t *testing.T) {
				cacheTiming(t, time.Hour, time.Millisecond)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					stream := strings.HasSuffix(r.URL.Path, "/stream")
					if path == "both" || (path == "stream") == stream {
						w.WriteHeader(status)
						return
					}
					w.WriteHeader(http.StatusBadGateway)
				}))
				defer srv.Close()
				c, log := startCached(t, srv.URL, writeRecord(t, srv.URL, "production", cfgWith(1, true)))
				<-c.loaderDone
				if _, reason, _ := c.Value("f", nil); reason != "not_ready" {
					t.Fatalf("reason = %q, errors = %v", reason, log.list)
				}
			})
		}
	}
}

func TestRefusalBeforeTheLoadedCacheIsApplied(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	srv, release := slowServer(t)
	defer release()
	c, _ := startCached(t, srv.URL, writeRecord(t, srv.URL, "production", cfgWith(1, true)))
	if !c.cacheAllowed() {
		t.Fatal("cache not allowed before an answer")
	}
	c.denyCacheOn(http.StatusUnauthorized)
	c.applyCached(cfgWith(1, true))
	if c.cfg.Load() != nil {
		t.Fatal("cache applied after a 401")
	}
}

func TestCacheNeverReplacesLiveConfig(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	f := newFakeServer(t, cfgWith(2, false))
	c, _ := startCached(t, f.srv.URL, writeRecord(t, f.srv.URL, "production", cfgWith(1, true)))
	waitReady(t, c)
	c.applyCached(cfgWith(1, true))
	if pl(c, true) {
		t.Fatal("the cache replaced a live config")
	}
}

func TestCacheFileContentsAndLastWriteOnClose(t *testing.T) {
	cacheTiming(t, time.Hour, time.Hour)
	f := newFakeServer(t, cfgWith(1, true))
	dir := t.TempDir()
	file := filepath.Join(dir, "flags.json")
	address := strings.Replace(f.srv.URL, "http://", "http://user:secretpass@", 1)
	log := &errorLog{}
	c, err := New(context.Background(), Options{URL: address, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond, CacheFile: file, OnError: log.add, HTTPClient: &http.Client{Transport: bearerOnly{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	eventually(t, func() bool { return fileVersion(file) == 1 })
	f.set(cfgWith(2, false))
	f.notify()
	eventually(t, func() bool { return !pl(c, true) })
	f.set(cfgWith(3, false))
	f.notify()
	eventually(t, func() bool { return c.cfg.Load().Version == 3 })
	if v := fileVersion(file); v != 1 {
		t.Fatalf("written again within the interval, version %d", v)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if v := fileVersion(file); v != 3 {
		t.Fatalf("version after Close = %d", v)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secretpass", `"k"`, "Bearer"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("file holds %q: %s", secret, data)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
}

type bearerOnly struct{}

func (bearerOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.User = nil
	return http.DefaultTransport.RoundTrip(r)
}

func TestCacheWriteFailureIsReported(t *testing.T) {
	cacheTiming(t, time.Hour, time.Millisecond)
	f := newFakeServer(t, cfgWith(1, true))
	c, log := startCached(t, f.srv.URL, filepath.Join(t.TempDir(), "missing", "flags.json"))
	waitReady(t, c)
	eventually(t, func() bool { return log.has("cache file") })
	if !pl(c, false) {
		t.Fatal("evaluation broken")
	}
}
