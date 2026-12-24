package bullship

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

var (
	cacheWait          = 3 * time.Second
	cacheWriteInterval = time.Second
)

type cacheRecord struct {
	URL    string       `json:"url"`
	Env    string       `json:"env"`
	Config *eval.Config `json:"config"`
}

func cacheURL(raw string) string {
	raw = strings.TrimRight(raw, "/")
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

func (c *Client) denyCacheOn(status int) {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.denied = true
}

func (c *Client) cacheAllowed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.denied && c.cfg.Load() == nil
}

func (c *Client) applyCached(cfg *eval.Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.denied || c.cfg.Load() != nil {
		return
	}
	c.use(cfg)
}

func (c *Client) loadCache() {
	defer close(c.loaderDone)
	if c.opts.CacheFile == "" {
		return
	}
	wait := time.NewTimer(cacheWait)
	defer wait.Stop()
	select {
	case <-wait.C:
	case <-c.tried:
	case <-c.ready:
		return
	case <-c.ctx.Done():
		return
	}
	if !c.cacheAllowed() {
		return
	}
	cfg, err := c.readCache()
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.report(fmt.Errorf("bullship: cache file: %w", err))
		}
		return
	}
	c.applyCached(cfg)
}

func (c *Client) readCache() (*eval.Config, error) {
	info, err := os.Stat(c.opts.CacheFile)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", c.opts.CacheFile)
	}
	f, err := os.Open(c.opts.CacheFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxConfigBytes)
	}
	var record cacheRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if record.URL != cacheURL(c.opts.URL) || record.Env != c.opts.Env {
		return nil, errors.New("written for another URL or environment")
	}
	if record.Config == nil {
		return nil, errors.New("no config in the file")
	}
	return record.Config, nil
}

func (c *Client) writeCache(cfg *eval.Config) (err error) {
	data, err := json.Marshal(cacheRecord{URL: cacheURL(c.opts.URL), Env: c.opts.Env, Config: cfg})
	if err != nil {
		return err
	}
	if len(data) > maxConfigBytes {
		return fmt.Errorf("config is larger than %d bytes", maxConfigBytes)
	}
	f, err := os.CreateTemp(filepath.Dir(c.opts.CacheFile), filepath.Base(c.opts.CacheFile)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.opts.CacheFile)
}

func (c *Client) writeCacheLoop() {
	defer close(c.writerDone)
	if c.opts.CacheFile == "" {
		return
	}
	var written *eval.Config
	save := func() {
		cfg := c.live.Load()
		if cfg == written {
			return
		}
		if err := c.writeCache(cfg); err != nil {
			c.report(fmt.Errorf("bullship: cache file: %w", err))
			return
		}
		written = cfg
	}
	for {
		select {
		case <-c.ctx.Done():
			<-c.done
			save()
			return
		case <-c.dirty:
		}
		save()
		select {
		case <-c.ctx.Done():
		case <-time.After(cacheWriteInterval):
		}
	}
}
