package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	apiTimeout   = 30 * time.Second
	apiMaxAnswer = 64 << 20
)

type apiClient struct {
	base *url.URL
	key  string
	http *http.Client
}

type apiRequest struct {
	method  string
	path    []string
	query   url.Values
	ifMatch string
	body    []byte
}

type apiError struct {
	status int
	text   string
}

func (e *apiError) Error() string { return e.text }

func newAPIClient(raw, key string) (*apiClient, error) {
	base, err := url.Parse(raw)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("--url must be an http or https URL without user, query or fragment")
	}
	return &apiClient{base: base, key: key, http: &http.Client{
		Timeout: apiTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			switch {
			case req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host:
				return errors.New("redirect to another origin refused")
			case req.Method != via[0].Method:
				return errors.New("redirect that changes the method refused")
			case len(via) >= 5:
				return errors.New("too many redirects")
			}
			return nil
		},
	}}, nil
}

func (c *apiClient) call(ctx context.Context, r apiRequest, limit int64, out any) error {
	target := c.base.JoinPath(r.path...)
	target.RawQuery = r.query.Encode()
	req, err := http.NewRequestWithContext(ctx, r.method, target.String(), bytes.NewReader(r.body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.ifMatch != "" {
		req.Header.Set("If-Match", r.ifMatch)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return &apiError{res.StatusCode, fmt.Sprintf("%s %s: %s: %s", r.method, req.URL.Path, res.Status, strings.TrimSpace(string(text)))}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: read the answer: %w", r.method, req.URL.Path, err)
	}
	return nil
}

func printer(key string) func(w io.Writer, format string, a ...any) {
	return func(w io.Writer, format string, a ...any) {
		text := fmt.Sprintf(format, a...)
		if key != "" {
			text = strings.ReplaceAll(text, key, "[key]")
		}
		fmt.Fprintln(w, text)
	}
}
