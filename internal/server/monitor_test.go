package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
)

const monitorPods = `{"items":[
 {"metadata":{"name":"api-1"},"spec":{"containers":[{"name":"app","image":"api:1","resources":{"requests":{"cpu":"250m"}}}]},
  "status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"restartCount":4}]}},
 {"metadata":{"name":"api-2"},"spec":{"containers":[{"name":"app","image":"api:1"}]},
  "status":{"phase":"Pending","containerStatuses":[{"name":"app","ready":false}]}}]}`

func fakeKube(t *testing.T) func(*config.Config) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/shop/pods" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		io.WriteString(w, monitorPods)
	}))
	t.Cleanup(srv.Close)
	tok := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tok, []byte("t"), 0o600)
	return func(c *config.Config) { c.KubeAPI, c.KubeTokenFile = srv.URL, tok }
}

func fakePrometheus(t *testing.T, status int) func(*config.Config) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if r.URL.Path == "/api/v1/query" {
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"api-1"},"value":[1,"2"]}]}}`)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"api-1"},"values":[[1,"2"]]}]}}`)
	}))
	t.Cleanup(srv.Close)
	return func(c *config.Config) { c.PrometheusURL = srv.URL }
}

func namespaces(c *config.Config) { c.MonitorNamespaces = []string{"shop", "ci"} }

func TestMonitorWithoutBackends(t *testing.T) {
	_, srv := newTestApp(t, namespaces)
	code, body := do(t, srv, "GET", "/api/monitor/status", "")
	if code != 200 || body != `{"prometheus":false,"kube":false,"namespaces":["shop","ci"]}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/series?namespace=shop&metric=cpu&range=1h", "")
	if code != 200 || body != `{"unit":"cores","series":[]}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/summary?namespace=shop", "")
	if code != 200 || body != `{"pods":null,"running":null,"not_ready":null,"restarts_24h":null,"cpu_cores":null,"memory_bytes":null}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/pods?namespace=shop", "")
	if code != 200 || body != "[]\n" {
		t.Fatalf("%d %s", code, body)
	}
}

func TestMonitorRejects(t *testing.T) {
	_, srv := newTestApp(t, namespaces)
	for path, want := range map[string]int{
		"/api/monitor/pods?namespace=kube-system":                            403,
		"/api/monitor/pods":                                                  403,
		"/api/monitor/summary?namespace=prod":                                403,
		"/api/monitor/series?namespace=prod&metric=cpu&range=1h":             403,
		"/api/monitor/series?namespace=shop&metric=disk&range=1h":            400,
		"/api/monitor/series?namespace=shop&metric=cpu&range=2h":             400,
		"/api/monitor/series?namespace=shop&metric=cpu&range=1h&pod=A":       400,
		"/api/monitor/series?namespace=shop&metric=cpu&range=1h&pod=a%22%7D": 400,
	} {
		if code, body := do(t, srv, "GET", path, ""); code != want {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, _ := doAs(t, srv, "", "GET", "/api/monitor/status", ""); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
}

func TestMonitorWithBackends(t *testing.T) {
	_, srv := newTestApp(t, namespaces, fakeKube(t), fakePrometheus(t, 200))
	code, body := do(t, srv, "GET", "/api/monitor/status", "")
	if code != 200 || !strings.Contains(body, `"prometheus":true,"kube":true`) {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/pods?namespace=shop", "")
	var pods []map[string]any
	json.Unmarshal([]byte(body), &pods)
	if code != 200 || len(pods) != 2 || pods[0]["ready"] != "1/1" || pods[0]["containers"].([]any)[0].(map[string]any)["cpu_request"] != 0.25 {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/summary?namespace=shop", "")
	if code != 200 || body != `{"pods":2,"running":1,"not_ready":1,"restarts_24h":2,"cpu_cores":2,"memory_bytes":2}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, srv, "GET", "/api/monitor/series?namespace=shop&metric=memory&range=24h", "")
	if code != 200 || body != `{"unit":"bytes","series":[{"pod":"api-1","points":[[1000,2]]}]}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := do(t, srv, "GET", "/api/monitor/pods?namespace=ci", ""); code != 502 || strings.Contains(body, "forbidden") {
		t.Fatalf("kube error: %d %s", code, body)
	}
}

func TestMonitorPrometheusError(t *testing.T) {
	_, srv := newTestApp(t, namespaces, fakePrometheus(t, 500))
	for _, path := range []string{"/api/monitor/series?namespace=shop&metric=cpu&range=1h", "/api/monitor/summary?namespace=shop"} {
		if code, body := do(t, srv, "GET", path, ""); code != 502 || strings.Contains(body, "status") {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
}

func TestMonitorSummaryPartial(t *testing.T) {
	_, srv := newTestApp(t, namespaces, fakeKube(t), fakePrometheus(t, 500))
	code, body := do(t, srv, "GET", "/api/monitor/summary?namespace=shop", "")
	if code != 200 || body != `{"pods":2,"running":1,"not_ready":1,"restarts_24h":null,"cpu_cores":null,"memory_bytes":null}`+"\n" {
		t.Fatalf("prometheus down: %d %s", code, body)
	}
	_, srv = newTestApp(t, namespaces, fakeKube(t), fakePrometheus(t, 200))
	code, body = do(t, srv, "GET", "/api/monitor/summary?namespace=ci", "")
	if code != 200 || body != `{"pods":null,"running":null,"not_ready":null,"restarts_24h":2,"cpu_cores":2,"memory_bytes":2}`+"\n" {
		t.Fatalf("kube down: %d %s", code, body)
	}
	_, srv = newTestApp(t, namespaces, fakeKube(t), fakePrometheus(t, 500))
	if code, body := do(t, srv, "GET", "/api/monitor/summary?namespace=ci", ""); code != 502 {
		t.Fatalf("both down: %d %s", code, body)
	}
}
