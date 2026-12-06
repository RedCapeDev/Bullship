package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

func TestQuery(t *testing.T) {
	q, err := Query("cpu", `a"b\c`, "")
	want := `sum by (pod) (rate(container_cpu_usage_seconds_total{namespace="a\"b\\c",container!="",pod=~".+"}[5m]))`
	if err != nil || q != want {
		t.Fatalf("got  %s\nwant %s", q, want)
	}
	q, _ = Query("restarts", "ns", "api-1.x")
	if q != `sum by (pod) (kube_pod_container_status_restarts_total{namespace="ns",pod=~"api-1\\.x"})` {
		t.Fatal(q)
	}
	for _, m := range []string{"memory", "network_rx", "network_tx"} {
		if q, err := Query(m, "ns", ""); err != nil || !strings.Contains(q, `namespace="ns"`) {
			t.Fatalf("%s: %s %v", m, q, err)
		}
	}
	for _, bad := range [][2]string{{"disk", ""}, {"cpu", "Api"}, {"cpu", "a|b"}, {"cpu", "-a"}, {"cpu", `a"`}, {"cpu", strings.Repeat("a", 254)}} {
		if _, err := Query(bad[0], "ns", bad[1]); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

type fakeProm struct {
	srv     *httptest.Server
	queries []string
}

func newFakeProm(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *fakeProm {
	f := &fakeProm{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.queries = append(f.queries, r.URL.Path+" "+r.FormValue("query"))
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

var now = time.Unix(1_800_000_000, 0)

func TestPromRangeAndInstant(t *testing.T) {
	f := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query_range":
			if r.FormValue("start") != "1799996400" || r.FormValue("end") != "1800000000" || r.FormValue("step") != "30" {
				t.Errorf("range params %v", r.Form)
			}
			io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[
				{"metric":{"pod":"b"},"values":[[1799999970,"2"],[1800000000,"NaN"]]},
				{"metric":{"pod":"a"},"values":[[1799999970.5,"1.5"]]}]}}`)
		case "/api/v1/query":
			if r.FormValue("time") != "1800000000" {
				t.Errorf("time %q", r.FormValue("time"))
			}
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"a"},"value":[1800000000,"3"]}]}}`)
		}
	})
	p := NewProm(f.srv.URL + "/")
	series, err := p.Range(context.Background(), "up", now.Add(-time.Hour), now, 30*time.Second)
	if err != nil || len(series) != 2 {
		t.Fatalf("%v %v", series, err)
	}
	if series[0].Pod != "a" || series[0].Points[0] != [2]float64{1799999970500, 1.5} || len(series[1].Points) != 1 {
		t.Fatalf("%+v", series)
	}
	samples, err := p.Instant(context.Background(), "up", now)
	if err != nil || len(samples) != 1 || samples[0] != (Sample{Pod: "a", Value: 3}) {
		t.Fatalf("%v %v", samples, err)
	}
}

func TestPromErrorsHideBody(t *testing.T) {
	f := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"status":"error","error":"secret detail"}`)
	})
	_, err := NewProm(f.srv.URL).Instant(context.Background(), "up", now)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("%v", err)
	}
	redirect := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	if _, err := NewProm(redirect.srv.URL).Instant(context.Background(), "up", now); err == nil || len(redirect.queries) != 1 {
		t.Fatalf("followed a redirect: %v %q", err, redirect.queries)
	}
	big := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[`+strings.Repeat(" ", 9<<20)+`]}}`)
	})
	if _, err := NewProm(big.srv.URL).Instant(context.Background(), "up", now); err == nil {
		t.Fatal("accepted a body over 8 MiB")
	}
}

func TestSeriesTop10(t *testing.T) {
	f := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/query" {
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"a.b"},"value":[1,"3"]},{"metric":{"pod":"c"},"value":[1,"1"]}]}}`)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"a.b"},"values":[[1,"3"]]}]}}`)
	})
	res, err := MetricSeries(context.Background(), NewProm(f.srv.URL), "ns", "memory", "6h", "", now)
	if err != nil || res.Unit != "bytes" || len(res.Series) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.queries) != 2 || !strings.HasPrefix(f.queries[0], "/api/v1/query topk(10, sum by (pod)") ||
		!strings.Contains(f.queries[1], `pod=~"a\\.b|c"`) {
		t.Fatalf("%q", f.queries)
	}
}

func TestSeriesOnePodAndEmpty(t *testing.T) {
	f := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	})
	res, err := MetricSeries(context.Background(), NewProm(f.srv.URL), "ns", "cpu", "1h", "", now)
	if err != nil || res.Unit != "cores" || res.Series == nil || len(res.Series) != 0 || len(f.queries) != 1 {
		t.Fatalf("%+v %v %q", res, err, f.queries)
	}
	f.queries = nil
	MetricSeries(context.Background(), NewProm(f.srv.URL), "ns", "network_tx", "7d", "api-1", now)
	if len(f.queries) != 1 || !strings.HasPrefix(f.queries[0], "/api/v1/query_range ") || !strings.Contains(f.queries[0], `pod=~"api-1"`) {
		t.Fatalf("%q", f.queries)
	}
	res, err = MetricSeries(context.Background(), nil, "ns", "restarts", "24h", "", now)
	if err != nil || res.Unit != "count" || res.Series == nil {
		t.Fatalf("%+v %v", res, err)
	}
	for _, bad := range [][3]string{{"cpu", "2h", ""}, {"disk", "1h", ""}, {"cpu", "1h", "A"}} {
		if _, err := MetricSeries(context.Background(), nil, "ns", bad[0], bad[1], bad[2], now); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

func TestTotals(t *testing.T) {
	f := newFakeProm(t, func(w http.ResponseWriter, r *http.Request) {
		v := map[bool]string{true: "0.5", false: "100"}[strings.Contains(r.FormValue("query"), "cpu")]
		if strings.Contains(r.FormValue("query"), "restarts") {
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"`+v+`"]}]}}`)
	})
	cpu, mem, restarts, err := Totals(context.Background(), NewProm(f.srv.URL), "ns", now)
	if err != nil || cpu != 0.5 || mem != 100 || restarts != 0 {
		t.Fatalf("%v %v %v %v", cpu, mem, restarts, err)
	}
	for _, q := range f.queries {
		if !strings.Contains(q, `namespace="ns"`) {
			t.Fatalf("%q", f.queries)
		}
	}
}
