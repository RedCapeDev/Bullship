package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/store"
)

const maxBody = 8 << 20

type Series struct {
	Pod    string       `json:"pod"`
	Points [][2]float64 `json:"points"`
}

type Sample struct {
	Pod   string
	Value float64
}

type Result struct {
	Unit   string   `json:"unit"`
	Series []Series `json:"series"`
}

type Prom struct {
	base   string
	client *http.Client
}

func NewProm(base string) *Prom {
	return &Prom{base: strings.TrimRight(base, "/"), client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var metrics = map[string]struct{ unit, format string }{
	"cpu":        {"cores", `sum by (pod) (rate(container_cpu_usage_seconds_total{namespace=%s,container!="",pod=~%s}[5m]))`},
	"memory":     {"bytes", `sum by (pod) (container_memory_working_set_bytes{namespace=%s,container!="",pod=~%s})`},
	"restarts":   {"count", `sum by (pod) (kube_pod_container_status_restarts_total{namespace=%s,pod=~%s})`},
	"network_rx": {"bytes/s", `sum by (pod) (rate(container_network_receive_bytes_total{namespace=%s,pod=~%s}[5m]))`},
	"network_tx": {"bytes/s", `sum by (pod) (rate(container_network_transmit_bytes_total{namespace=%s,pod=~%s}[5m]))`},
}

var ranges = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, 30 * time.Second},
	"6h":  {6 * time.Hour, 2 * time.Minute},
	"24h": {24 * time.Hour, 5 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 30 * time.Minute},
}

var podName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

func ValidPod(pod string) bool {
	return len(pod) <= 253 && podName.MatchString(pod)
}

// PromQL string literals use Go escaping, so strconv.Quote is exact.
func Query(metric, ns, pod string) (string, error) {
	m, ok := metrics[metric]
	if !ok {
		return "", fmt.Errorf("%w: metric %q", store.ErrInvalid, metric)
	}
	re := ".+"
	if pod != "" {
		if !ValidPod(pod) {
			return "", fmt.Errorf("%w: pod %q", store.ErrInvalid, pod)
		}
		re = regexp.QuoteMeta(pod)
	}
	return build(m.format, ns, re), nil
}

func build(format, ns, podRe string) string {
	return fmt.Sprintf(format, strconv.Quote(ns), strconv.Quote(podRe))
}

func MetricSeries(ctx context.Context, p *Prom, ns, metric, rng, pod string, now time.Time) (Result, error) {
	r, ok := ranges[rng]
	if !ok {
		return Result{}, fmt.Errorf("%w: range %q", store.ErrInvalid, rng)
	}
	q, err := Query(metric, ns, pod)
	if err != nil {
		return Result{}, err
	}
	res := Result{Unit: metrics[metric].unit, Series: []Series{}}
	if p == nil {
		return res, nil
	}
	if pod == "" {
		top, err := p.Instant(ctx, "topk(10, "+q+")", now)
		if err != nil || len(top) == 0 {
			return res, err
		}
		names := make([]string, len(top))
		for i, s := range top {
			names[i] = regexp.QuoteMeta(s.Pod)
		}
		q = build(metrics[metric].format, ns, strings.Join(names, "|"))
	}
	series, err := p.Range(ctx, q, now.Add(-r.span), now, r.step)
	if err != nil {
		return res, err
	}
	res.Series = append(res.Series, series...)
	return res, nil
}

func Totals(ctx context.Context, p *Prom, ns string, now time.Time) (cpu, memory, restarts float64, err error) {
	n := strconv.Quote(ns)
	for _, x := range []struct {
		dst *float64
		q   string
	}{
		{&cpu, `sum(rate(container_cpu_usage_seconds_total{namespace=` + n + `,container!=""}[5m]))`},
		{&memory, `sum(container_memory_working_set_bytes{namespace=` + n + `,container!=""})`},
		{&restarts, `sum(increase(kube_pod_container_status_restarts_total{namespace=` + n + `}[24h]))`},
	} {
		s, err := p.Instant(ctx, x.q, now)
		if err != nil {
			return 0, 0, 0, err
		}
		if len(s) > 0 {
			*x.dst = s[0].Value
		}
	}
	return cpu, memory, restarts, nil
}

type promPoint [2]any

func (pt promPoint) parse() (ms, v float64, ok bool) {
	ts, _ := pt[0].(float64)
	s, _ := pt[1].(string)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, 0, false
	}
	return math.Round(ts * 1000), v, true
}

type QueryError string

func (e QueryError) Error() string { return string(e) }

const (
	errUnreachable = QueryError("Prometheus could not be reached")
	errTimeout     = QueryError("Prometheus did not answer in time")
	errAnswer      = QueryError("Prometheus sent an invalid answer")
	errNoData      = QueryError("the query returned no data")
	errNotFinite   = QueryError("the value is not a finite number")
	errType        = QueryError("the query must return a number or one series")
)

func (p *Prom) Single(ctx context.Context, query string) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+"/api/v1/query?"+url.Values{"query": {query}}.Encode(), nil)
	if err != nil {
		return 0, errUnreachable
	}
	failed := func(fallback QueryError) error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errTimeout
		}
		return fallback
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, failed(errUnreachable)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, QueryError(fmt.Sprintf("Prometheus answered with status %d", resp.StatusCode))
	}
	var body struct {
		Status string
		Data   struct {
			ResultType string
			Result     json.RawMessage
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return 0, failed(errAnswer)
	}
	if body.Status != "success" {
		return 0, errAnswer
	}
	var sample promPoint
	switch body.Data.ResultType {
	case "scalar":
		if err := json.Unmarshal(body.Data.Result, &sample); err != nil {
			return 0, errAnswer
		}
	case "vector":
		var series []promResult
		if err := json.Unmarshal(body.Data.Result, &series); err != nil {
			return 0, errAnswer
		}
		if len(series) == 0 {
			return 0, errNoData
		}
		if len(series) > 1 {
			return 0, QueryError(fmt.Sprintf("the query returned %d series, it must return one", len(series)))
		}
		sample = series[0].Value
	default:
		return 0, errType
	}
	_, value, ok := sample.parse()
	if !ok {
		return 0, errNotFinite
	}
	return value, nil
}

type promResult struct {
	Metric map[string]string `json:"metric"`
	Value  promPoint         `json:"value"`
	Values []promPoint       `json:"values"`
}

var errProm = errors.New("prometheus")

func (p *Prom) get(ctx context.Context, path string, params url.Values) ([]promResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errProm, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errProm, resp.StatusCode)
	}
	var body struct {
		Status string
		Data   struct{ Result []promResult }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", errProm, err)
	}
	if body.Status != "success" {
		return nil, fmt.Errorf("%w: status %q", errProm, body.Status)
	}
	return body.Data.Result, nil
}

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

func (p *Prom) Range(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error) {
	rs, err := p.get(ctx, "/api/v1/query_range", url.Values{
		"query": {query}, "start": {unix(start)}, "end": {unix(end)}, "step": {strconv.Itoa(int(step / time.Second))},
	})
	if err != nil {
		return nil, err
	}
	out := make([]Series, 0, len(rs))
	for _, r := range rs {
		s := Series{Pod: r.Metric["pod"], Points: [][2]float64{}}
		for _, pt := range r.Values {
			if ms, v, ok := pt.parse(); ok {
				s.Points = append(s.Points, [2]float64{ms, v})
			}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Series) int { return strings.Compare(a.Pod, b.Pod) })
	return out, nil
}

func (p *Prom) Instant(ctx context.Context, query string, at time.Time) ([]Sample, error) {
	rs, err := p.get(ctx, "/api/v1/query", url.Values{"query": {query}, "time": {unix(at)}})
	if err != nil {
		return nil, err
	}
	out := make([]Sample, 0, len(rs))
	for _, r := range rs {
		if _, v, ok := r.Value.parse(); ok {
			out = append(out, Sample{Pod: r.Metric["pod"], Value: v})
		}
	}
	return out, nil
}
