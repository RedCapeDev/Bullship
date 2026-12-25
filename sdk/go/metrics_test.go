package bullship

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type metricsServer struct {
	*httptest.Server
	mu       sync.Mutex
	failures int
	headers  []http.Header
	largest  int
	totals   map[metricKey]int64
}

func newMetricsServer(t *testing.T, failures int) *metricsServer {
	t.Helper()
	s := &metricsServer{failures: failures, totals: map[metricKey]int64{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/environments/production/config", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"version":1,"flags":{"f":{"key":"f","enabled":true,"default":true,"rules":[]}}}`)
	})
	mux.HandleFunc("POST /api/metrics", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Buckets []metricBucket }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.headers = append(s.headers, r.Header.Clone())
		if s.failures > 0 {
			s.failures--
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		s.largest = max(s.largest, len(body.Buckets))
		for _, b := range body.Buckets {
			s.totals[metricKey{b.Flag, b.Reason}] += b.Count
		}
		w.WriteHeader(http.StatusNoContent)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *metricsServer) posts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.headers)
}

func (s *metricsServer) total(flag, reason string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totals[metricKey{flag, reason}]
}

func metricsClient(t *testing.T, s *metricsServer, interval time.Duration) *Client {
	t.Helper()
	c, err := New(context.Background(), Options{URL: s.URL, Key: "bs_server_x", Env: "production", App: "shop", MetricsInterval: interval})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	select {
	case <-c.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("client not ready")
	}
	return c
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
	}
}

func evaluate(c *Client, n int) {
	for range n {
		c.Bool("f", nil, false)
	}
}

func TestMetricsFlushedWithHeaders(t *testing.T) {
	s := newMetricsServer(t, 0)
	c := metricsClient(t, s, 20*time.Millisecond)
	evaluate(c, 5)
	c.Bool("unknown", nil, false)
	eventually(t, func() bool { return s.total("f", "default") == 5 })
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.headers[0]
	if h.Get("X-Bullship-App") != "shop" || !strings.HasPrefix(h.Get("User-Agent"), "bullship-go/") ||
		len(h.Get("X-Bullship-Instance")) != 16 || h.Get("Authorization") != "Bearer bs_server_x" {
		t.Fatalf("headers %v", h)
	}
	if len(s.totals) != 1 {
		t.Fatalf("totals %v", s.totals)
	}
}

func TestMetricsRetryKeepsCountsExactlyOnce(t *testing.T) {
	s := newMetricsServer(t, 1)
	c := metricsClient(t, s, 20*time.Millisecond)
	evaluate(c, 3)
	eventually(t, func() bool { return s.total("f", "default") > 0 })
	c.Close()
	if got := s.total("f", "default"); got != 3 {
		t.Fatalf("total = %d, want 3", got)
	}
}

func TestMetricsCloseDuringReportCountsOnce(t *testing.T) {
	s := newMetricsServer(t, 0)
	counted := make(chan struct{}, 2)
	forward := s.Config.Handler
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forward.ServeHTTP(w, r)
		if r.URL.Path == metricsPath {
			counted <- struct{}{}
			time.Sleep(100 * time.Millisecond)
		}
	})
	c := metricsClient(t, s, 20*time.Millisecond)
	evaluate(c, 3)
	<-counted
	c.Close()
	if got := s.total("f", "default"); got != 3 {
		t.Fatalf("total = %d, want 3", got)
	}
}

func TestMetricsNoRequestWhenIdle(t *testing.T) {
	s := newMetricsServer(t, 0)
	metricsClient(t, s, 10*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	if n := s.posts(); n != 0 {
		t.Fatalf("%d requests while idle", n)
	}
}

func TestMetricsDisabled(t *testing.T) {
	s := newMetricsServer(t, 0)
	c := metricsClient(t, s, -1)
	evaluate(c, 3)
	c.Close()
	if n := s.posts(); n != 0 {
		t.Fatalf("%d requests while disabled", n)
	}
}

func TestMetricsFinalFlushOnClose(t *testing.T) {
	s := newMetricsServer(t, 0)
	c := metricsClient(t, s, time.Hour)
	evaluate(c, 4)
	c.Close()
	c.Close()
	if got := s.total("f", "default"); got != 4 {
		t.Fatalf("total = %d, want 4", got)
	}
}

func TestMetricsSplitsLargeFlushes(t *testing.T) {
	s := newMetricsServer(t, 0)
	c := metricsClient(t, s, time.Hour)
	pending := map[metricKey]int64{{"big", "default"}: maxBucketCount + 5}
	for i := range 1500 {
		pending[metricKey{fmt.Sprintf("f%d", i), "default"}] = 1
	}
	c.metrics.restore(pending)
	if err := c.flushMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.total("big", "default") != maxBucketCount+5 || s.total("f1499", "default") != 1 || s.largest > maxBuckets {
		t.Fatalf("big=%d f1499=%d largest=%d", s.total("big", "default"), s.total("f1499", "default"), s.largest)
	}
}
