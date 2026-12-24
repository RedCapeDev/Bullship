package bullship

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

type eventServer struct {
	*httptest.Server
	mu      sync.Mutex
	answer  int
	hang    chan struct{}
	posts   int
	ids     map[string]int
	batches []eventBatch
}

func abConfig(running bool) *eval.Config {
	f := eval.Flag{Key: "ab", Enabled: true, Default: json.RawMessage(`"off"`), Rules: []eval.Rule{{
		Variants: []eval.Variant{{Value: json.RawMessage(`"a"`), Weight: 500}, {Value: json.RawMessage(`"b"`), Weight: 500}}}}}
	if running {
		f.Experiment = &eval.Experiment{Key: "exp", UnitAttr: "userId", Metrics: []string{"buy"}}
	}
	return &eval.Config{Version: 1, Flags: map[string]eval.Flag{"ab": f}}
}

func newEventServer(t *testing.T, running bool) *eventServer {
	t.Helper()
	s := &eventServer{answer: http.StatusNoContent, ids: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/environments/production/config", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(abConfig(running))
	})
	mux.HandleFunc("POST /api/experiment-events", func(w http.ResponseWriter, r *http.Request) {
		var b eventBatch
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
		}
		s.mu.Lock()
		s.posts++
		s.ids[b.ID]++
		answer, hang := s.answer, s.hang
		if answer == http.StatusNoContent {
			s.batches = append(s.batches, b)
		}
		s.mu.Unlock()
		if hang != nil {
			select {
			case <-hang:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(answer)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *eventServer) respond(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = code
}

func (s *eventServer) postCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts
}

func (s *eventServer) received() (exposures, values int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.batches {
		exposures += len(b.Exposures)
		values += len(b.Values)
	}
	return exposures, values
}

func every(t *testing.T, d time.Duration) {
	t.Helper()
	old := experimentInterval
	experimentInterval = d
	t.Cleanup(func() { experimentInterval = old })
}

func eventClient(t *testing.T, s *eventServer, change func(*Options)) *Client {
	t.Helper()
	o := Options{URL: s.URL, Key: "k", Env: "production", MetricsInterval: -1}
	if change != nil {
		change(&o)
	}
	c, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	waitReady(t, c)
	return c
}

func user(id any) map[string]any { return map[string]any{"userId": id} }

func TestExperimentEventsAreSentOnce(t *testing.T) {
	every(t, time.Hour)
	s := newEventServer(t, true)
	c := eventClient(t, s, nil)
	for range 5 {
		c.Value("ab", user(42))
	}
	c.Value("ab", nil)
	c.Value("ab", user(strings.Repeat("x", 129)))
	c.Track("buy", user(42), 12.5)
	c.Track("other", user(42), 1)
	c.Track("buy", nil, 1)
	c.Track("buy", user(42), math.NaN())
	c.Track("buy", user(42), math.Inf(1))
	c.Close()
	c.Close()
	if len(s.batches) != 1 || len(s.batches[0].Exposures) != 1 || len(s.batches[0].Values) != 1 {
		t.Fatalf("batches: %+v", s.batches)
	}
	b := s.batches[0]
	want, _ := abConfig(true).Flags["ab"].VariantFor(0, "42")
	if x := b.Exposures[0]; len(b.ID) != 32 || x.Experiment != "exp" || x.Unit != "42" || x.Variant != want || b.Values[0].Value != 12.5 || b.Values[0].At < x.At {
		t.Fatalf("batch: %+v", b)
	}
}

func TestExperimentNothingIsSentWithoutOne(t *testing.T) {
	every(t, 5*time.Millisecond)
	for name, c := range map[string]struct {
		running bool
		change  func(*Options)
	}{
		"none running": {false, nil},
		"disabled":     {true, func(o *Options) { o.DisableExperiments = true }},
	} {
		s := newEventServer(t, c.running)
		client := eventClient(t, s, c.change)
		client.Value("ab", user("u"))
		client.Track("buy", user("u"), 1)
		time.Sleep(30 * time.Millisecond)
		client.Close()
		if n := s.postCount(); n != 0 {
			t.Errorf("%s: %d requests", name, n)
		}
	}
}

func TestExperimentRetryKeepsTheBatchID(t *testing.T) {
	every(t, 5*time.Millisecond)
	s := newEventServer(t, true)
	s.respond(500)
	c := eventClient(t, s, nil)
	c.Value("ab", user("u1"))
	eventually(t, func() bool { return s.postCount() >= 3 })
	c.Value("ab", user("u2"))
	s.respond(http.StatusNoContent)
	eventually(t, func() bool { n, _ := s.received(); return n == 2 })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ids) != 2 {
		t.Fatalf("batch ids: %v", s.ids)
	}
}

func TestExperimentRefusedBatchIsDropped(t *testing.T) {
	every(t, 5*time.Millisecond)
	s := newEventServer(t, true)
	s.respond(400)
	c := eventClient(t, s, nil)
	c.Value("ab", user("u1"))
	eventually(t, func() bool { return s.postCount() == 1 })
	time.Sleep(40 * time.Millisecond)
	if n := s.postCount(); n != 1 {
		t.Fatalf("a refused batch was sent %d times", n)
	}
}

func TestExperimentHangingServerDoesNotBlock(t *testing.T) {
	every(t, 5*time.Millisecond)
	s := newEventServer(t, true)
	hang := make(chan struct{})
	s.hang = hang
	var mu sync.Mutex
	var reported []string
	c := eventClient(t, s, func(o *Options) {
		o.OnError = func(err error) {
			mu.Lock()
			defer mu.Unlock()
			reported = append(reported, err.Error())
		}
	})
	c.Value("ab", user("first"))
	eventually(t, func() bool { return s.postCount() == 1 })
	start := time.Now()
	for i := range maxQueuedEvents + 500 {
		if v, _, ok := c.Value("ab", user(fmt.Sprint("u", i))); !ok || string(v) == `"off"` {
			t.Fatalf("value %s %v", v, ok)
		}
		c.Track("buy", user(fmt.Sprint("u", i)), 1)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("evaluation took %s", took)
	}
	q := &c.events
	q.mu.Lock()
	queued, seen, dropped := len(q.exposures)+len(q.values), len(q.seen), q.dropped
	q.mu.Unlock()
	if queued != maxQueuedEvents || seen > maxSeenExposures || dropped == 0 {
		t.Fatalf("queued %d, seen %d, dropped %d", queued, seen, dropped)
	}
	close(hang)
	eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(reported, "\n"), "experiment events, because the queue is full")
	})
}

func TestExperimentSeenIsBoundedAndReset(t *testing.T) {
	var q experimentEvents
	for i := range maxSeenExposures + 10 {
		q.expose(&eval.Assignment{Experiment: "exp", Unit: fmt.Sprint(i)}, time.Now())
		q.exposures = q.exposures[:0]
	}
	if len(q.seen) != maxSeenExposures || len(q.order) != maxSeenExposures {
		t.Fatalf("seen %d, order %d", len(q.seen), len(q.order))
	}
	q.expose(&eval.Assignment{Experiment: "exp", Unit: "0"}, time.Now())
	q.expose(&eval.Assignment{Experiment: "exp", Unit: fmt.Sprint(maxSeenExposures)}, time.Now())
	if len(q.exposures) != 1 {
		t.Fatalf("%d exposures, want only the forgotten unit", len(q.exposures))
	}
	c := &Client{}
	c.trackRunning(abConfig(true))
	c.events.expose(&eval.Assignment{Experiment: "exp", Unit: "u"}, time.Now())
	c.trackRunning(abConfig(true))
	if len(c.events.seen) != 1 {
		t.Fatal("an unrelated config change reset the seen units")
	}
	c.trackRunning(abConfig(false))
	if len(c.events.seen) != 0 {
		t.Fatal("a stopped experiment is still remembered")
	}
}
