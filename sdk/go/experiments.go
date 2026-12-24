package bullship

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

const (
	experimentsPath    = "/api/experiment-events"
	maxQueuedEvents    = 10_000
	maxSeenExposures   = 10_000
	maxUnitBytes       = 128
	maxTrackedValue    = 1e12
	experimentBatch    = 500
	maxBatchAge        = 30 * time.Minute
	dropReportInterval = time.Minute
)

var experimentInterval = 10 * time.Second

type exposureEvent struct {
	Experiment string `json:"experiment"`
	Unit       string `json:"unit"`
	Variant    int    `json:"variant"`
	At         int64  `json:"at"`
}

type valueEvent struct {
	Experiment string  `json:"experiment"`
	Metric     string  `json:"metric"`
	Unit       string  `json:"unit"`
	Value      float64 `json:"value"`
	At         int64   `json:"at"`
}

type eventBatch struct {
	ID        string          `json:"id"`
	Exposures []exposureEvent `json:"exposures"`
	Values    []valueEvent    `json:"values"`
	created   time.Time
}

type exposedUnit struct{ experiment, unit string }

type experimentEvents struct {
	mu        sync.Mutex
	exposures []exposureEvent
	values    []valueEvent
	seen      map[exposedUnit]struct{}
	order     []exposedUnit
	oldest    int
	dropped   int
	full      chan struct{}

	unsent       *eventBatch
	lastDropNote time.Time
}

func (q *experimentEvents) room() bool {
	if len(q.exposures)+len(q.values) >= maxQueuedEvents {
		q.dropped++
		return false
	}
	return true
}

func (q *experimentEvents) signal() {
	if len(q.exposures)+len(q.values) >= experimentBatch {
		select {
		case q.full <- struct{}{}:
		default:
		}
	}
}

func (q *experimentEvents) expose(a *eval.Assignment, now time.Time) {
	if len(a.Unit) > maxUnitBytes {
		return
	}
	key := exposedUnit{a.Experiment, a.Unit}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.seen[key]; ok || !q.room() {
		return
	}
	if q.seen == nil {
		q.seen = map[exposedUnit]struct{}{}
	}
	key = exposedUnit{strings.Clone(a.Experiment), strings.Clone(a.Unit)}
	q.seen[key] = struct{}{}
	if len(q.order) < maxSeenExposures {
		q.order = append(q.order, key)
	} else {
		delete(q.seen, q.order[q.oldest])
		q.order[q.oldest] = key
		q.oldest = (q.oldest + 1) % maxSeenExposures
	}
	q.exposures = append(q.exposures, exposureEvent{key.experiment, key.unit, a.Variant, now.UnixMilli()})
	q.signal()
}

func (q *experimentEvents) value(e valueEvent) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.room() {
		q.values = append(q.values, e)
		q.signal()
	}
}

func (q *experimentEvents) forgetSeen() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seen, q.order, q.oldest = nil, nil, 0
}

func (q *experimentEvents) next(now time.Time) (*eventBatch, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	exposures := min(len(q.exposures), experimentBatch)
	values := min(len(q.values), experimentBatch-exposures)
	if exposures+values == 0 {
		return nil, nil
	}
	id := make([]byte, 16)
	if _, err := crand.Read(id); err != nil {
		return nil, fmt.Errorf("bullship: batch id: %w", err)
	}
	b := &eventBatch{ID: hex.EncodeToString(id), Exposures: slices.Clone(q.exposures[:exposures]), Values: slices.Clone(q.values[:values]), created: now}
	q.exposures = slices.Delete(q.exposures, 0, exposures)
	q.values = slices.Delete(q.values, 0, values)
	return b, nil
}

func (q *experimentEvents) takeDropped(now time.Time) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.dropped == 0 || now.Sub(q.lastDropNote) < dropReportInterval {
		return 0
	}
	n := q.dropped
	q.dropped, q.lastDropNote = 0, now
	return n
}

func (c *Client) trackRunning(cfg *eval.Config) {
	var running []*eval.Experiment
	for _, f := range cfg.Flags {
		if f.Experiment != nil {
			running = append(running, f.Experiment)
		}
	}
	slices.SortFunc(running, func(a, b *eval.Experiment) int { return strings.Compare(a.Key, b.Key) })
	old := c.running.Swap(&running)
	if old != nil && !slices.EqualFunc(*old, running, func(a, b *eval.Experiment) bool { return a.Key == b.Key }) {
		c.events.forgetSeen()
	}
}

func (c *Client) Track(metric string, ctx map[string]any, value float64) {
	running := c.running.Load()
	if c.opts.DisableExperiments || running == nil || math.IsNaN(value) || math.Abs(value) > maxTrackedValue {
		return
	}
	var normalized map[string]any
	at := time.Now().UnixMilli()
	for _, e := range *running {
		if !slices.Contains(e.Metrics, metric) {
			continue
		}
		if normalized == nil {
			normalized = normalizeContext(ctx)
		}
		if unit, ok := e.Unit(normalized); ok && len(unit) <= maxUnitBytes {
			c.events.value(valueEvent{e.Key, metric, unit, value, at})
		}
	}
}

func permanent(err error) bool {
	var status statusError
	return errors.As(err, &status) && status.code >= 400 && status.code < 500 &&
		status.code != http.StatusRequestTimeout && status.code != http.StatusTooManyRequests
}

func (c *Client) flushExperiments(ctx context.Context) error {
	for {
		if c.events.unsent == nil {
			b, err := c.events.next(time.Now())
			if b == nil {
				return err
			}
			c.events.unsent = b
		}
		err := c.post(ctx, experimentsPath, c.events.unsent)
		if err == nil || permanent(err) || time.Since(c.events.unsent.created) > maxBatchAge {
			c.events.unsent = nil
		}
		if err != nil {
			return err
		}
	}
}

func (c *Client) reportExperiments() {
	defer close(c.experimentsDone)
	if c.opts.DisableExperiments {
		return
	}
	tick := time.NewTicker(experimentInterval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-c.events.full:
			if c.events.unsent != nil {
				continue
			}
		case <-c.ctx.Done():
			ctx, cancel := context.WithTimeout(context.Background(), finalFlushLimit)
			defer cancel()
			c.report(c.flushExperiments(ctx))
			return
		}
		if n := c.events.takeDropped(time.Now()); n > 0 {
			c.report(fmt.Errorf("bullship: dropped %d experiment events, because the queue is full", n))
		}
		if err := c.flushExperiments(c.ctx); c.ctx.Err() == nil {
			c.report(err)
		}
	}
}
