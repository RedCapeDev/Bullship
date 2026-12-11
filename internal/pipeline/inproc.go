package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

// maxGateSeconds bounds a metric gate's hold time and poll interval (one day); larger values overflow time.Duration or never poll sensibly.
const maxGateSeconds = 24 * 60 * 60

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	return fmt.Sprint(v)
}

func num(name string, v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case int:
		return float64(x), nil
	case json.Number:
		return x.Float64()
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f, nil
		}
	}
	return 0, fmt.Errorf("%s: not a number: %v", name, v)
}

func flagBool(v any) (bool, error) {
	switch v {
	case true, "true":
		return true, nil
	case false, "false":
		return false, nil
	}
	return false, fmt.Errorf("enabled: not a boolean: %v", v)
}

func seconds(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) exec(ctx context.Context, s *stepRun, outputs map[string]map[string]string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if Blocks[s.node.Type].Kind == Container {
		return e.container(ctx, s, outputs)
	}
	p, err := ExpandParams(s.node.Params, Vars{Params: s.run.Params, RunID: s.run.ID, Outputs: outputs})
	if err != nil {
		return nil, err
	}
	switch s.node.Type {
	case "start":
		return nil, nil
	case "wait":
		return nil, e.waitBlock(ctx, s, p)
	case "approval":
		return nil, e.approval(ctx, s)
	case "window":
		return nil, e.window(ctx, s, p)
	case "flag":
		return nil, e.setFlag(ctx, s, p)
	case "flag_gate":
		return nil, e.flagGate(ctx, s, p)
	case "http":
		return e.httpBlock(ctx, s, p)
	case "metric_gate":
		return nil, e.metricGate(ctx, s, p)
	case "subflow":
		return e.subflow(ctx, s, p)
	case "promote":
		return nil, e.promote(s, p)
	case "rollback":
		return e.rollback(ctx, s, p)
	}
	return nil, fmt.Errorf("unknown block type %q", s.node.Type)
}

func (e *Engine) waitBlock(ctx context.Context, s *stepRun, p map[string]any) error {
	secs, err := num("seconds", p["seconds"])
	if err != nil {
		return err
	}
	s.wait()
	return sleep(ctx, s.st.StartedAt.Add(seconds(secs)).Sub(e.now()))
}

func (e *Engine) approval(ctx context.Context, s *stepRun) error {
	d, err := e.awaitDecision(ctx, s.run.ID, s.node.ID, s.wait)
	if err != nil {
		return err
	}
	if !d.approve {
		return fmt.Errorf("rejected: %s", d.comment)
	}
	return nil
}

func (e *Engine) window(ctx context.Context, s *stepRun, p map[string]any) error {
	mode := str(p["mode"])
	if mode != "" && mode != "wait" && mode != "fail" {
		return fmt.Errorf("invalid mode %q", mode)
	}
	for {
		open, at, err := NextOpen(e.now(), str(p["days"]), str(p["from"]), str(p["to"]))
		if err != nil || open {
			return err
		}
		if mode == "fail" {
			return fmt.Errorf("outside window, next opening %s", at.Format(time.RFC3339))
		}
		s.wait()
		if err := sleep(ctx, at.Sub(e.now())); err != nil {
			return err
		}
	}
}

func (e *Engine) setFlag(ctx context.Context, s *stepRun, p map[string]any) error {
	env, key := str(p["env"]), str(p["flag"])
	enabled, err := flagBool(p["enabled"])
	if err != nil {
		return err
	}
	st, _ := e.flags.StateOf(env, key)
	st.Enabled = enabled
	if v, ok := p["default"]; ok {
		if st.Default, err = json.Marshal(v); err != nil {
			return err
		}
	}
	if err := e.flags.PutState(ctx, env, key, st); err != nil {
		return err
	}
	return e.repo.Record(context.Background(), Actor{Name: s.run.Actor}, "flag.set_by_pipeline", key,
		map[string]any{"env": env, "enabled": enabled, "default": json.RawMessage(st.Default), "run": s.run.ID, "node": s.node.ID})
}

func (e *Engine) flagGate(ctx context.Context, s *stepRun, p map[string]any) error {
	env, key := str(p["env"]), str(p["flag"])
	want, err := flagBool(p["enabled"])
	if err != nil {
		return err
	}
	var deadline time.Time
	if v := p["timeout"]; v != nil && v != "" {
		secs, err := num("timeout", v)
		if err != nil {
			return err
		}
		deadline = s.st.StartedAt.Add(seconds(secs))
	}
	for {
		if st, ok := e.flags.StateOf(env, key); ok && st.Enabled == want {
			return nil
		}
		if !deadline.IsZero() && !e.now().Before(deadline) {
			return errors.New("timeout")
		}
		if err := sleep(ctx, e.Tick); err != nil {
			return err
		}
	}
}

func (e *Engine) httpBlock(ctx context.Context, s *stepRun, p map[string]any) (map[string]string, error) {
	method := strings.ToUpper(str(p["method"]))
	if method == "" {
		method = http.MethodGet
	}
	body := str(p["body"])
	req, err := http.NewRequestWithContext(ctx, method, str(p["url"]), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	s.log(fmt.Sprintf("%s %d\n%s\n", method, resp.StatusCode, head))
	out := map[string]string{"status": strconv.Itoa(resp.StatusCode)}
	if want := str(p["expect"]); want != "" {
		if out["status"] != want {
			return out, fmt.Errorf("status %d, want %s", resp.StatusCode, want)
		}
	} else if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return out, fmt.Errorf("status %d", resp.StatusCode)
	}
	return out, nil
}

func (e *Engine) metricGate(ctx context.Context, s *stepRun, p map[string]any) error {
	query, op := str(p["query"]), str(p["op"])
	if op != "<" && op != ">" {
		return fmt.Errorf("op %q", op)
	}
	want, err := num("value", p["value"])
	if err != nil {
		return err
	}
	hold, interval := 0.0, e.Tick
	if v := p["for"]; v != nil && v != "" {
		if hold, err = num("for", v); err != nil {
			return err
		}
		if !(hold >= 0 && hold <= maxGateSeconds) {
			return fmt.Errorf("for: must be between 0 and %d seconds", maxGateSeconds)
		}
	}
	if v := p["interval"]; v != nil && v != "" {
		secs, err := num("interval", v)
		if err != nil {
			return err
		}
		// A zero, negative or NaN interval would poll Prometheus in a tight loop; the engine tick is the floor.
		if !(secs > 0 && secs <= maxGateSeconds) {
			return fmt.Errorf("interval: must be between 0 and %d seconds", maxGateSeconds)
		}
		interval = max(seconds(secs), e.Tick)
	}
	var deadline time.Time
	for {
		got, err := e.promQuery(ctx, str(p["url"]), query)
		if err != nil {
			return err
		}
		if deadline.IsZero() {
			deadline = e.now().Add(seconds(hold))
		}
		s.log(fmt.Sprintf("%s = %g\n", query, got))
		if !(op == "<" && got < want || op == ">" && got > want) {
			return fmt.Errorf("%s = %g, want %s %g", query, got, op, want)
		}
		if !e.now().Before(deadline) {
			return nil
		}
		if err := sleep(ctx, interval); err != nil {
			return err
		}
	}
}

func (e *Engine) promQuery(ctx context.Context, base, query string) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/api/v1/query?query="+url.QueryEscape(query), nil)
	if err != nil {
		return 0, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("prometheus: status %d", resp.StatusCode)
	}
	var r struct {
		Data struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return 0, fmt.Errorf("prometheus: %w", err)
	}
	var sample [2]any
	switch r.Data.ResultType {
	case "scalar":
		if err := json.Unmarshal(r.Data.Result, &sample); err != nil {
			return 0, fmt.Errorf("prometheus: %w", err)
		}
	case "vector":
		var vec []struct {
			Value [2]any `json:"value"`
		}
		if err := json.Unmarshal(r.Data.Result, &vec); err != nil {
			return 0, fmt.Errorf("prometheus: %w", err)
		}
		if len(vec) == 0 {
			return 0, errors.New("prometheus: no data")
		}
		sample = vec[0].Value
	default:
		return 0, fmt.Errorf("prometheus: result type %q", r.Data.ResultType)
	}
	return num("sample", sample[1])
}

func (e *Engine) subflow(ctx context.Context, s *stepRun, p map[string]any) (map[string]string, error) {
	ver, err := num("version", p["version"])
	if err != nil {
		return nil, err
	}
	given := map[string]string{}
	raw, _ := p["params"].(map[string]any)
	for k, v := range raw {
		given[k] = str(v)
	}
	return e.child(ctx, s, str(p["pipeline"]), int(ver), given)
}

func (e *Engine) promote(s *stepRun, p map[string]any) error {
	env, ver := str(p["env"]), str(p["version"])
	if !slices.ContainsFunc(e.flags.Envs(), func(x store.Env) bool { return x.Key == env }) {
		return fmt.Errorf("unknown environment %q", env)
	}
	bg := context.Background()
	if err := e.repo.AddRelease(bg, Release{PipelineID: s.run.PipelineID, Env: env, Version: ver, RunID: s.run.ID}); err != nil {
		return err
	}
	return e.repo.Record(bg, Actor{Name: s.run.Actor}, "release.promoted", s.run.PipelineID, map[string]any{"env": env, "version": ver, "run": s.run.ID})
}

func (e *Engine) rollback(ctx context.Context, s *stepRun, p map[string]any) (map[string]string, error) {
	bg := context.Background()
	if _, found, err := e.repo.ChildRun(bg, s.run.ID, s.node.ID); err != nil || found {
		if err != nil {
			return nil, err
		}
		return e.child(ctx, s, "", 0, nil)
	}
	hist, err := e.repo.ReleaseHistory(bg, s.run.PipelineID, str(p["env"]), 1000)
	if err != nil {
		return nil, err
	}
	for _, rel := range hist {
		if rel.Version == hist[0].Version {
			continue
		}
		old, err := e.repo.GetRun(bg, rel.RunID)
		if err != nil {
			return nil, err
		}
		if old.Status == "succeeded" {
			return e.child(ctx, s, old.PipelineID, old.Version, old.Params)
		}
	}
	return nil, errors.New("nothing to roll back to")
}

func (e *Engine) child(ctx context.Context, s *stepRun, pipelineID string, version int, params map[string]string) (map[string]string, error) {
	bg := context.Background()
	c, found, err := e.repo.ChildRun(bg, s.run.ID, s.node.ID)
	if err != nil {
		return nil, err
	}
	if !found {
		if c, err = e.startRun(bg, pipelineID, version, params, Actor{Name: s.run.Actor}, s.run.ID, s.node.ID); err != nil {
			return nil, err
		}
	}
	sig, unsub := e.Subscribe(c.ID)
	defer unsub()
	out := map[string]string{"run": c.ID}
	for {
		cur, err := e.repo.GetRun(bg, c.ID)
		if err != nil {
			return out, err
		}
		switch cur.Status {
		case "succeeded":
			return out, nil
		case "failed":
			return out, fmt.Errorf("child run %s failed: %s", c.ID, cur.Error)
		case "cancelled":
			return out, fmt.Errorf("child run %s cancelled", c.ID)
		}
		select {
		case <-sig:
		case <-time.After(e.Tick):
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errCancelled) {
				if err := e.Cancel(bg, c.ID, Actor{Name: "cascade:" + s.run.ID}); err != nil {
					slog.Error("pipeline: cancel child run", "run", c.ID, "err", err)
				}
			}
			return out, ctx.Err()
		}
	}
}
