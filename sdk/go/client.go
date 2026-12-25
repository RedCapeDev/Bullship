// Package bullship is the Go SDK for a Bullship server.
package bullship

import (
	"bufio"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redcapedev/bullship/eval"
)

// Options configures a Client.
type Options struct {
	URL        string
	Key        string
	Env        string
	HTTPClient *http.Client
	// PollInterval is the longest wait between two attempts to reach the server,
	// default 30 s. The first wait is random between 0 and 1 s (or PollInterval, if
	// shorter), and the limit doubles after each failed attempt, so clients that
	// lost the same server come back at different times.
	PollInterval time.Duration
	OnError      func(error)

	App             string
	MetricsInterval time.Duration

	DisableExperiments bool

	CacheFile string
}

// staleAfter is two server heartbeats (streamHeartbeat in stream.go is 25 s). A
// stream that sends nothing for this long is dead, for example after a NAT or a
// proxy dropped it without a reset. A variable so that tests can shorten it.
var staleAfter = 50 * time.Second

// configTimeout limits one GET of the config, from the dial to the last byte.
const configTimeout = 10 * time.Second

// maxConfigBytes caps one config snapshot, as a stream line or as a response
// body, so that a server that never ends a line cannot fill the memory.
const maxConfigBytes = 16 << 20

var errNoConfig = errors.New("bullship: the config must be a JSON object")

// sameOriginOnly refuses every redirect to another origin, and so a Bearer key
// never goes to another host, port or scheme. Go's own rule keeps the
// Authorization header on a move from https to http on the same host.
func sameOriginOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("bullship: stopped after 10 redirects")
	}
	if first := via[0].URL; req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("bullship: refusing a redirect to %s://%s", req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// Client evaluates flags locally from a config snapshot.
type Client struct {
	opts   Options
	cfg    atomic.Pointer[eval.Config]
	ready  chan struct{}
	once   sync.Once
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	metrics     metrics
	metricsDone chan struct{}

	running         atomic.Pointer[[]*eval.Experiment]
	events          experimentEvents
	experimentsDone chan struct{}

	mu         sync.Mutex
	denied     bool
	live       atomic.Pointer[eval.Config]
	dirty      chan struct{}
	tried      chan struct{}
	loaderDone chan struct{}
	writerDone chan struct{}
}

// New validates opts and starts the background sync goroutine.
// Cancelling ctx stops the goroutine; Close does the same.
func New(ctx context.Context, o Options) (*Client, error) {
	if o.URL == "" {
		return nil, fmt.Errorf("bullship: URL is required")
	}
	if o.Key == "" {
		return nil, fmt.Errorf("bullship: key is required")
	}
	if o.Env == "" {
		return nil, fmt.Errorf("bullship: env is required")
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{CheckRedirect: sameOriginOnly}
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 30 * time.Second
	}
	if o.MetricsInterval == 0 {
		o.MetricsInterval = time.Minute
	}
	instance := make([]byte, 8)
	if _, err := crand.Read(instance); err != nil {
		return nil, fmt.Errorf("bullship: instance id: %w", err)
	}
	httpClient := *o.HTTPClient
	httpClient.Transport = &headerTransport{base: httpClient.Transport, app: o.App, instance: hex.EncodeToString(instance)}
	o.HTTPClient = &httpClient
	cctx, cancel := context.WithCancel(ctx)
	c := &Client{
		opts:   o,
		ready:  make(chan struct{}),
		ctx:    cctx,
		cancel: cancel,
		done:   make(chan struct{}),

		metricsDone: make(chan struct{}),

		events:          experimentEvents{full: make(chan struct{}, 1)},
		experimentsDone: make(chan struct{}),

		dirty:      make(chan struct{}, 1),
		tried:      make(chan struct{}),
		loaderDone: make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	go c.run()
	go c.loadCache()
	go c.writeCacheLoop()
	go c.reportMetrics()
	go c.reportExperiments()
	return c, nil
}

// Ready is closed after the first config is applied.
func (c *Client) Ready() <-chan struct{} {
	return c.ready
}

// Value evaluates key with ctx. Before the first config it returns
// (nil, "not_ready", false); an unknown flag returns (nil, "not_found", false).
func (c *Client) Value(key string, ctx map[string]any) (json.RawMessage, string, bool) {
	cfg := c.cfg.Load()
	if cfg == nil {
		return nil, "not_ready", false
	}
	normalized := normalizeContext(ctx)
	v, reason, assignment, ok := cfg.EvaluateAssigned(key, normalized)
	if !ok {
		return nil, "not_found", false
	}
	if c.opts.MetricsInterval > 0 {
		c.metrics.add(key, reason)
	}
	if assignment != nil && !c.opts.DisableExperiments {
		c.events.expose(assignment, time.Now())
	}
	return v, reason, true
}

// Bool returns the flag's value as a bool when it is a JSON boolean, else def.
func (c *Client) Bool(key string, ctx map[string]any, def bool) bool {
	v, _, ok := c.Value(key, ctx)
	if !ok {
		return def
	}
	var b bool
	if err := json.Unmarshal(v, &b); err != nil {
		return def
	}
	return b
}

// Close stops the background goroutines, reports the last metrics and experiment events
// and writes the last config to CacheFile. It is idempotent.
func (c *Client) Close() error {
	c.cancel()
	<-c.done
	<-c.metricsDone
	<-c.experimentsDone
	<-c.loaderDone
	<-c.writerDone
	return nil
}

// run keeps the stream open. When the stream gives no config, run polls the
// config instead: a proxy can block streams and still pass plain requests.
// The last config stays in use while the server cannot be reached.
func (c *Client) run() {
	defer close(c.done)
	first := true
	for attempt := 0; ; attempt++ {
		got, retryAfter, err := c.consumeStream()
		if c.ctx.Err() != nil {
			return
		}
		c.report(err)
		if got {
			attempt = 0
		} else if cfg, err := c.fetchConfig(); err == nil {
			c.apply(cfg)
		} else if c.ctx.Err() == nil {
			c.report(err)
		}
		if first {
			first = false
			close(c.tried)
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(retryAfter + backoff(attempt, c.opts.PollInterval)):
		}
	}
}

// backoff is "full jitter": a random wait between 0 and min(limit, 1 s × 2^attempt).
func backoff(attempt int, limit time.Duration) time.Duration {
	return rand.N(min(limit, min(time.Second, limit)<<min(attempt, 16)))
}

func (c *Client) retryAfter(h http.Header) time.Duration {
	seconds, err := strconv.ParseUint(strings.TrimSpace(h.Get("Retry-After")), 10, 32)
	if err != nil {
		return 0
	}
	return min(time.Duration(seconds)*time.Second, c.opts.PollInterval)
}

// consumeStream reads the config stream until it ends. got reports whether a
// config arrived on it.
func (c *Client) consumeStream() (got bool, retryAfter time.Duration, err error) {
	path := "/api/environments/" + url.PathEscape(c.opts.Env) + "/config/stream"
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	// The watchdog starts before the request, so it also ends a dial or a
	// response that never comes.
	idle := time.AfterFunc(staleAfter, cancel)
	defer idle.Stop()
	defer func() {
		if err != nil && ctx.Err() != nil && c.ctx.Err() == nil {
			err = fmt.Errorf("bullship: %s sent nothing for %s", path, staleAfter)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.opts.URL, "/")+path, nil)
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.Key)
	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return false, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		c.denyCacheOn(res.StatusCode)
		return false, c.retryAfter(res.Header), fmt.Errorf("bullship: %s returned %d", path, res.StatusCode)
	}
	r := bufio.NewReader(res.Body)
	event, size := "", 0
	var data []byte
	for {
		line, err := readLine(r, maxConfigBytes-size)
		if err != nil {
			return got, 0, err
		}
		idle.Reset(staleAfter) // a heartbeat comment counts
		size += len(line)
		line = strings.TrimRight(line, "\r\n")
		if part, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(part)
		} else if part, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(append(data, strings.TrimPrefix(part, " ")...), '\n')
		}
		if line != "" {
			continue
		}
		if event == "config" && len(data) > 0 {
			var cfg *eval.Config
			if err := json.Unmarshal(data, &cfg); err != nil {
				return got, 0, fmt.Errorf("bullship: config stream: %w", err)
			}
			if cfg == nil {
				return got, 0, errNoConfig
			}
			c.apply(cfg)
			got = true
		}
		event, data, size = "", nil, 0
	}
}

func (c *Client) fetchConfig() (*eval.Config, error) {
	path := "/api/environments/" + url.PathEscape(c.opts.Env) + "/config"
	ctx, cancel := context.WithTimeout(c.ctx, configTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.opts.URL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.Key)
	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		c.denyCacheOn(res.StatusCode)
		return nil, fmt.Errorf("bullship: %s returned %d", path, res.StatusCode)
	}
	var cfg *eval.Config
	if err := json.NewDecoder(io.LimitReader(res.Body, maxConfigBytes)).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("bullship: %s: %w", path, err)
	}
	if cfg == nil {
		return nil, errNoConfig
	}
	return cfg, nil
}

// readLine reads up to the next newline, and fails when the line is longer than limit.
func readLine(r *bufio.Reader, limit int) (string, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return "", fmt.Errorf("bullship: config stream: an event is longer than %d bytes", maxConfigBytes)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return string(line), err
	}
}

func (c *Client) apply(cfg *eval.Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.use(cfg)
	c.live.Store(cfg)
	select {
	case c.dirty <- struct{}{}:
	default:
	}
}

func (c *Client) use(cfg *eval.Config) {
	c.trackRunning(cfg)
	c.cfg.Store(cfg)
	c.once.Do(func() { close(c.ready) })
}

func (c *Client) report(err error) {
	if c.opts.OnError != nil && err != nil {
		c.opts.OnError(err)
	}
}

// normalizeContext makes numbers float64, exactly as the server sees JSON bodies.
func normalizeContext(ctx map[string]any) map[string]any {
	if ctx == nil {
		return nil
	}
	b, err := json.Marshal(ctx)
	if err != nil {
		return ctx
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return ctx
	}
	return out
}
