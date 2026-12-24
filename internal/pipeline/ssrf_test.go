package pipeline

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The metadata service is refused for both outbound blocks, directly and through a redirect.
func TestOutboundBlocksRefuseMetadata(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirect.Close()
	e, r, _ := setup(t)
	for name, node := range map[string]Node{
		"direct":   {ID: "hook", Type: "http", Params: map[string]any{"url": "http://169.254.169.254/latest/meta-data/"}},
		"redirect": {ID: "hook", Type: "http", Params: map[string]any{"url": redirect.URL}},
		"gate":     {ID: "hook", Type: "metric_gate", Params: map[string]any{"url": "http://169.254.169.254", "query": "q", "op": "<", "value": 1}},
	} {
		p := create(t, r, chain(node))
		done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
		if s := stepOf(done, "hook"); !strings.Contains(s.Error, "not allowed") {
			t.Errorf("%s: step %+v", name, s)
		}
	}
}

// A zero interval would poll Prometheus in a tight loop.
func TestMetricGateRejectsBadInterval(t *testing.T) {
	e, r, _ := setup(t)
	for _, iv := range []any{0, -1, "NaN", "Inf"} {
		p := create(t, r, chain(Node{ID: "gate", Type: "metric_gate", Params: map[string]any{"url": "http://127.0.0.1:1", "query": "q", "op": "<", "value": 1, "interval": iv}}))
		done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
		if s := stepOf(done, "gate"); !strings.Contains(s.Error, "interval") {
			t.Errorf("interval %v: step %+v", iv, s)
		}
	}
}
