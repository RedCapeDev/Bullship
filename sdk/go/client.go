// Package bullship is the Go SDK for a Bullship server.
//
package bullship

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bullship/bullship/eval"
)

// Options configures a Client.
type Options struct {
	URL          string
	Key          string
	Env          string
	HTTPClient   *http.Client
	PollInterval time.Duration
	OnError      func(error)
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
		o.HTTPClient = &http.Client{}
	}
	if o.PollInterval == 0 {
		o.PollInterval = 30 * time.Second
	}
	cctx, cancel := context.WithCancel(ctx)
	c := &Client{
		opts:   o,
		ready:  make(chan struct{}),
		ctx:    cctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go c.run()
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
	v, reason, ok := cfg.Evaluate(key, normalized)
	if !ok {
		return nil, "not_found", false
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

// Close stops the background goroutine. It is idempotent.
func (c *Client) Close() error {
	c.cancel()
	<-c.done
	return nil
}

func (c *Client) run() {
	defer close(c.done)
	for {
		if c.ctx.Err() != nil {
			return
		}
		err := c.consumeStream()
		if c.ctx.Err() != nil {
			return
		}
		if err != nil {
			c.report(err)
		}
		if cfg, err := c.fetchConfig(); err == nil {
			c.apply(cfg)
		} else if c.ctx.Err() == nil {
			c.report(err)
		}
		if c.ctx.Err() != nil {
			return
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(c.opts.PollInterval):
		}
	}
}

func (c *Client) consumeStream() error {
	url := strings.TrimRight(c.opts.URL, "/") + "/api/environments/" + c.opts.Env + "/config/stream"
	req, err := http.NewRequestWithContext(c.ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.Key)
	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("bullship: %s returned %d", "/api/environments/"+c.opts.Env+"/config/stream", res.StatusCode)
	}
	r := bufio.NewReader(res.Body)
	event := ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if event == "config" {
				// handled below
			}
			event = ""
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data := strings.TrimPrefix(line, "data: ")
			if event == "config" {
				var cfg eval.Config
				if err := json.Unmarshal([]byte(data), &cfg); err != nil {
					return fmt.Errorf("bullship: config stream: %w", err)
				}
				c.apply(&cfg)
			}
		default:
		}
		if c.ctx.Err() != nil {
			return c.ctx.Err()
		}
	}
}

func (c *Client) fetchConfig() (*eval.Config, error) {
	path := "/api/environments/" + c.opts.Env + "/config"
	url := strings.TrimRight(c.opts.URL, "/") + path
	req, err := http.NewRequestWithContext(c.ctx, "GET", url, nil)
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
		return nil, fmt.Errorf("bullship: %s returned %d", path, res.StatusCode)
	}
	var cfg eval.Config
	if err := json.NewDecoder(res.Body).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("bullship: %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *Client) apply(cfg *eval.Config) {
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
