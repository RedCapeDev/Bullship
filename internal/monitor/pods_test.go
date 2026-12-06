package monitor

import (
	"encoding/json"
	"testing"
)

func TestParseQuantity(t *testing.T) {
	for in, want := range map[string]float64{
		"250m":  0.25,
		"1":     1,
		"0.5":   0.5,
		"128Mi": 128 << 20,
		"1Gi":   1 << 30,
		"500M":  500e6,
		"1e9":   1e9,
		"2k":    2000,
		"1Ki":   1024,
		"3E":    3e18,
		"1.5Gi": 1.5 * (1 << 30),
		"500n":  500e-9,
		"250u":  250e-6,
		"1E3":   1000,
		"+.5":   0.5,
	} {
		got, err := ParseQuantity(in)
		if err != nil || got != want {
			t.Errorf("%s: got %v %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "Mi", "abc", "1Xi", "-", "1.2.3", "NaN", "Inf", "+Inf", "infm", "0x10", "0x1p4", "1_000", "1e", "1 Mi"} {
		if got, err := ParseQuantity(in); err == nil {
			t.Errorf("%q accepted as %v", in, got)
		}
	}
}

const podList = `{"items":[
 {"metadata":{"name":"api-1"},"spec":{"nodeName":"n1","containers":[
   {"name":"app","image":"api:1","resources":{"requests":{"cpu":"250m","memory":"128Mi"},"limits":{"memory":"1Gi"}}},
   {"name":"proxy","image":"envoy:1"}]},
  "status":{"phase":"Running","startTime":"2026-12-01T10:00:00Z","containerStatuses":[
   {"name":"app","ready":true,"restartCount":2},{"name":"proxy","ready":false,"restartCount":1}]}},
 {"metadata":{"name":"job-1"},"spec":{"containers":[{"name":"run","image":"x"}]},
  "status":{"phase":"Succeeded","containerStatuses":[{"name":"run","ready":false,"restartCount":0}]}},
 {"metadata":{"name":"web-1"},"spec":{"containers":[{"name":"web","image":"w","resources":{"requests":{"cpu":"1"}}}]},
  "status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}
]}`

func TestParsePods(t *testing.T) {
	pods, err := ParsePods([]byte(podList))
	if err != nil || len(pods) != 3 {
		t.Fatalf("%v %v", pods, err)
	}
	p := pods[0]
	if p.Name != "api-1" || p.Phase != "Running" || p.Ready != "1/2" || p.Restarts != 3 || p.Node != "n1" || p.StartedAt == nil {
		t.Fatalf("%+v", p)
	}
	c := p.Containers[0]
	if c.Name != "app" || c.Image != "api:1" || !c.Ready || c.Restarts != 2 || *c.CPURequest != 0.25 || c.CPULimit != nil || *c.MemoryRequest != 128<<20 || *c.MemoryLimit != 1<<30 {
		t.Fatalf("%+v", c)
	}
	if p.Containers[1].Ready || p.Containers[1].CPURequest != nil {
		t.Fatalf("%+v", p.Containers[1])
	}
	if pods[1].StartedAt != nil {
		t.Fatalf("%+v", pods[1])
	}
	b, _ := json.Marshal(p)
	var raw map[string]any
	json.Unmarshal(b, &raw)
	if raw["started_at"] == nil || raw["containers"].([]any)[0].(map[string]any)["cpu_limit"] != nil {
		t.Fatalf("%s", b)
	}
	if total, running, notReady := Count(pods); total != 3 || running != 2 || notReady != 1 {
		t.Fatalf("count %d %d %d", total, running, notReady)
	}
}
