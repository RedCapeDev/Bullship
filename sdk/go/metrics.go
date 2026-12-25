package bullship

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sdkVersion      = "0.3.0"
	metricsPath     = "/api/metrics"
	maxBuckets      = 1000
	maxBucketCount  = 1_000_000_000
	finalFlushLimit = 5 * time.Second
)

type headerTransport struct {
	base          http.RoundTripper
	app, instance string
}

func (t *headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", "bullship-go/"+sdkVersion)
	r.Header.Set("X-Bullship-Instance", t.instance)
	if t.app != "" {
		r.Header.Set("X-Bullship-App", t.app)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(r)
}

type metricKey struct{ flag, reason string }

type metrics struct {
	mu sync.Mutex
	m  map[metricKey]int64
}

func (m *metrics) add(flag, reason string) {
	m.restore(map[metricKey]int64{{flag, reason}: 1})
}

func (m *metrics) drain() map[metricKey]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.m
	m.m = nil
	return d
}

func (m *metrics) restore(d map[metricKey]int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = make(map[metricKey]int64, len(d))
	}
	for k, n := range d {
		m.m[k] += n
	}
}

type metricBucket struct {
	Flag   string `json:"flag"`
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

func (c *Client) flushMetrics(ctx context.Context) error {
	pending := c.metrics.drain()
	for len(pending) > 0 {
		buckets := make([]metricBucket, 0, min(len(pending), maxBuckets))
		for k, n := range pending {
			if len(buckets) == maxBuckets {
				break
			}
			buckets = append(buckets, metricBucket{k.flag, k.reason, min(n, maxBucketCount)})
		}
		if err := c.post(ctx, metricsPath, map[string]any{"buckets": buckets}); err != nil {
			c.metrics.restore(pending)
			return err
		}
		for _, b := range buckets {
			k := metricKey{b.Flag, b.Reason}
			if pending[k] -= b.Count; pending[k] == 0 {
				delete(pending, k)
			}
		}
	}
	return nil
}

type statusError struct {
	path string
	code int
}

func (e statusError) Error() string { return fmt.Sprintf("bullship: %s returned %d", e.path, e.code) }

func (c *Client) post(ctx context.Context, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, configTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.opts.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.Key)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return statusError{path, res.StatusCode}
	}
	return nil
}

func (c *Client) reportMetrics() {
	defer close(c.metricsDone)
	if c.opts.MetricsInterval < 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.ctx))
	defer cancel()
	stop := context.AfterFunc(c.ctx, func() { time.AfterFunc(finalFlushLimit, cancel) })
	defer stop()
	tick := time.NewTicker(c.opts.MetricsInterval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			c.report(c.flushMetrics(ctx))
		case <-c.ctx.Done():
			c.report(c.flushMetrics(ctx))
			return
		}
	}
}
