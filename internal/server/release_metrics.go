package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/bullship-industries/bullship/eval"
	"github.com/bullship-industries/bullship/internal/audit"
	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

const (
	maxSafeguards      = 20
	maxQueryBytes      = 2000
	maxReasonQuery     = 200
	metricWorkers      = 8
	metricChecksKept   = 24 * time.Hour
	metricQueryTimeout = 5 * time.Second
	metricPassTimeout  = 20 * time.Second
)

var metricInterval = 30 * time.Second

type MetricCheck struct {
	Safeguard int        `json:"safeguard"`
	At        *time.Time `json:"at,omitempty"`
	Value     *float64   `json:"value,omitempty"`
	Error     string     `json:"error,omitempty"`
}

type queryResult struct {
	at    time.Time
	value float64
	err   error
}

type planTarget struct{ env, flag string }

type planChecks struct {
	plan    int64
	at      time.Time
	queries map[string]queryResult
}

type metricState struct {
	stop context.CancelFunc
	done chan struct{}

	mu     sync.Mutex
	checks map[planTarget]planChecks
	tried  map[string]time.Time
}

func (a *App) checkSafeguards(p auth.Principal, safeguards []Safeguard) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{store.ErrInvalid}, args...)...)
	}
	if len(safeguards) > maxSafeguards {
		return invalid("a release can have at most %d safeguards", maxSafeguards)
	}
	for i := range safeguards {
		s := &safeguards[i]
		if s.Filters == nil {
			s.Filters = []eval.Condition{}
		}
		if (s.Endpoint == "") == (s.Query == "") {
			return invalid("every safeguard needs either a signal endpoint or a query")
		}
		if s.Endpoint != "" {
			if s.Op != "" || s.Value != nil {
				return invalid("a signal safeguard has no op or value")
			}
			if err := validateFilters(s.Filters); err != nil {
				return err
			}
			continue
		}
		switch {
		case !isAdmin(p):
			return fmt.Errorf("%w: only an admin can add a Prometheus query safeguard", auth.ErrForbidden)
		case len(s.Filters) > 0:
			return invalid("a query safeguard has no filters")
		case len(s.Query) > maxQueryBytes:
			return invalid("a query can have at most %d bytes", maxQueryBytes)
		case s.Op != "<" && s.Op != ">":
			return invalid("a query safeguard needs op < or >")
		case s.Value == nil || math.IsNaN(*s.Value) || math.IsInf(*s.Value, 0):
			return invalid("a query safeguard needs a finite value")
		case a.prom == nil:
			return invalid("query safeguards need BULLSHIP_PROMETHEUS_URL, which is not set")
		}
	}
	return nil
}

func (a *App) startMetricChecks() {
	if a.prom == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.metrics.stop, a.metrics.done = cancel, done
	ticker := time.NewTicker(metricInterval)
	go func() {
		defer close(done)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.checkMetrics(ctx)
			}
		}
	}()
}

func (a *App) stopMetricChecks() {
	if a.metrics.stop == nil {
		return
	}
	a.metrics.stop()
	<-a.metrics.done
}

func watched(p ReleasePlan, s Safeguard) bool {
	return s.Query != "" && (p.State != planPaused || s.Rollback)
}

func (a *App) checkMetrics(ctx context.Context) {
	plans, err := a.unfinishedPlanList(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("load release plans for metric safeguards", "err", err)
		}
		return
	}
	var queries []string
	for _, p := range plans {
		for _, s := range p.Safeguards {
			if watched(p, s) {
				queries = append(queries, s.Query)
			}
		}
	}
	results := a.runQueries(ctx, queries)
	if ctx.Err() != nil {
		return
	}
	a.keepChecks(plans, results)
	actor := audit.WithActor(ctx, audit.Actor{Type: "safeguard", ID: "prometheus", Name: "prometheus"})
	for _, p := range plans {
		a.tripOnMetrics(actor, p, results)
	}
}

func (a *App) runQueries(ctx context.Context, queries []string) map[string]queryResult {
	slices.Sort(queries)
	queries = slices.Compact(queries)
	a.metrics.mu.Lock()
	tried := make(map[string]time.Time, len(queries))
	for _, q := range queries {
		tried[q] = a.metrics.tried[q]
	}
	a.metrics.tried = tried
	a.metrics.mu.Unlock()
	slices.SortStableFunc(queries, func(x, y string) int { return tried[x].Compare(tried[y]) })

	pass, cancel := context.WithTimeout(ctx, metricPassTimeout)
	defer cancel()
	results := make(map[string]queryResult, len(queries))
	slots := make(chan struct{}, metricWorkers)
	var wg sync.WaitGroup
	for _, q := range queries {
		select {
		case slots <- struct{}{}:
		case <-pass.Done():
		}
		if pass.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			one, stop := context.WithTimeout(pass, metricQueryTimeout)
			defer stop()
			value, err := a.prom.Single(one, q)
			at := a.now().UTC()
			a.metrics.mu.Lock()
			defer a.metrics.mu.Unlock()
			a.metrics.tried[q] = at
			results[q] = queryResult{at: at, value: value, err: err}
		})
	}
	wg.Wait()
	return results
}

func (a *App) keepChecks(plans []ReleasePlan, results map[string]queryResult) {
	now := a.now()
	a.metrics.mu.Lock()
	defer a.metrics.mu.Unlock()
	if a.metrics.checks == nil {
		a.metrics.checks = map[planTarget]planChecks{}
	}
	unfinished := map[int64]bool{}
	for _, p := range plans {
		unfinished[p.ID] = true
		target := planTarget{p.Env, p.Flag}
		kept := a.metrics.checks[target]
		if kept.plan != p.ID {
			kept = planChecks{plan: p.ID, queries: map[string]queryResult{}}
		}
		for _, s := range p.Safeguards {
			if r, ok := results[s.Query]; ok && watched(p, s) {
				kept.queries[s.Query], kept.at = r, now
			}
		}
		if len(kept.queries) > 0 {
			a.metrics.checks[target] = kept
		}
	}
	for target, kept := range a.metrics.checks {
		if !unfinished[kept.plan] && now.Sub(kept.at) > metricChecksKept {
			delete(a.metrics.checks, target)
		}
	}
}

func (a *App) metricChecks(p ReleasePlan) []MetricCheck {
	a.metrics.mu.Lock()
	defer a.metrics.mu.Unlock()
	kept := a.metrics.checks[planTarget{p.Env, p.Flag}]
	var out []MetricCheck
	for i, s := range p.Safeguards {
		if s.Query == "" {
			continue
		}
		if a.prom == nil {
			if releaseActionAllowed(p.State, "stop") || p.State == planAwaiting {
				out = append(out, MetricCheck{Safeguard: i, Error: "not checked: BULLSHIP_PROMETHEUS_URL is not set"})
			}
			continue
		}
		r, ok := kept.queries[s.Query]
		if !ok || kept.plan != p.ID {
			continue
		}
		check := MetricCheck{Safeguard: i, At: &r.at}
		if r.err != nil {
			check.Error = r.err.Error()
		} else {
			check.Value = &r.value
		}
		out = append(out, check)
	}
	return out
}

func shortQuery(q string) string {
	runes := []rune(q)
	if len(runes) <= maxReasonQuery {
		return q
	}
	return string(runes[:maxReasonQuery-3]) + "..."
}

func formatValue(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func (a *App) tripOnMetrics(ctx context.Context, seen ReleasePlan, results map[string]queryResult) {
	var source, reason string
	var rollback bool
	for _, s := range seen.Safeguards {
		r, ok := results[s.Query]
		if !ok || !watched(seen, s) || r.err != nil || s.Value == nil {
			continue
		}
		if !(s.Op == ">" && r.value > *s.Value || s.Op == "<" && r.value < *s.Value) {
			continue
		}
		if reason != "" && (rollback || !s.Rollback) {
			continue
		}
		source = "safeguard query " + shortQuery(s.Query) + " returned "
		reason = source + fmt.Sprintf("%s, which is %s %s", formatValue(r.value), s.Op, formatValue(*s.Value))
		rollback = s.Rollback
	}
	if reason == "" {
		return
	}
	err := a.tripPlan(ctx, seen.ID, source, reason, rollback, func(p ReleasePlan) bool {
		return p.State == seen.State && p.Current == seen.Current && p.MilestoneStartedAt.Equal(seen.MilestoneStartedAt)
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
		slog.Error("release safeguard", "plan", seen.ID, "err", err)
	}
}
