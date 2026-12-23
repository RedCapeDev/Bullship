package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/monitor"
	"github.com/bullship-industries/bullship/internal/store"
)

func upstream(w http.ResponseWriter, name string, err error) {
	if errors.Is(err, store.ErrInvalid) {
		reply(w, nil, err)
		return
	}
	slog.Warn("monitor backend failed", "backend", name, "err", err)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, name+" unavailable", http.StatusBadGateway)
}

func (a *App) monitorNamespace(r *http.Request) (string, error) {
	ns := r.URL.Query().Get("namespace")
	if !slices.Contains(a.cfg.MonitorNamespaces, ns) {
		return "", fmt.Errorf("%w: namespace %q is not monitored", auth.ErrForbidden, ns)
	}
	return ns, nil
}

func (a *App) monitorPods(r *http.Request, ns string) ([]monitor.Pod, error) {
	raw, err := a.kube.Pods(r.Context(), ns)
	if err != nil {
		return nil, err
	}
	return monitor.ParsePods(raw)
}

func (a *App) monitorRoutes(mux *http.ServeMux) {
	admin := a.requireRootAdmin()
	handle := func(pattern string, h func(w http.ResponseWriter, r *http.Request, ns string)) {
		mux.Handle(pattern, admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ns, err := a.monitorNamespace(r)
			if err != nil {
				reply(w, nil, err)
				return
			}
			h(w, r, ns)
		})))
	}

	mux.Handle("GET /api/monitor/status", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, struct {
			Prometheus bool     `json:"prometheus"`
			Kube       bool     `json:"kube"`
			Namespaces []string `json:"namespaces"`
		}{a.prom != nil, a.kube != nil, a.cfg.MonitorNamespaces}, nil)
	})))
	handle("GET /api/monitor/pods", func(w http.ResponseWriter, r *http.Request, ns string) {
		if a.kube == nil {
			reply(w, []monitor.Pod{}, nil)
			return
		}
		pods, err := a.monitorPods(r, ns)
		if err != nil {
			upstream(w, "kubernetes", err)
			return
		}
		reply(w, pods, nil)
	})
	handle("GET /api/monitor/series", func(w http.ResponseWriter, r *http.Request, ns string) {
		q := r.URL.Query()
		res, err := monitor.MetricSeries(r.Context(), a.prom, ns, q.Get("metric"), q.Get("range"), q.Get("pod"), time.Now())
		if err != nil {
			upstream(w, "prometheus", err)
			return
		}
		reply(w, res, nil)
	})
	handle("GET /api/monitor/summary", func(w http.ResponseWriter, r *http.Request, ns string) {
		var s struct {
			Pods        *int     `json:"pods"`
			Running     *int     `json:"running"`
			NotReady    *int     `json:"not_ready"`
			Restarts24h *float64 `json:"restarts_24h"`
			CPUCores    *float64 `json:"cpu_cores"`
			MemoryBytes *float64 `json:"memory_bytes"`
		}
		var failed []error
		backends := 0
		if a.kube != nil {
			backends++
			if pods, err := a.monitorPods(r, ns); err != nil {
				slog.Warn("monitor backend failed", "backend", "kubernetes", "err", err)
				failed = append(failed, err)
			} else {
				total, running, notReady := monitor.Count(pods)
				s.Pods, s.Running, s.NotReady = &total, &running, &notReady
			}
		}
		if a.prom != nil {
			backends++
			if cpu, mem, restarts, err := monitor.Totals(r.Context(), a.prom, ns, time.Now()); err != nil {
				slog.Warn("monitor backend failed", "backend", "prometheus", "err", err)
				failed = append(failed, err)
			} else {
				s.CPUCores, s.MemoryBytes, s.Restarts24h = &cpu, &mem, &restarts
			}
		}
		if len(failed) > 0 && len(failed) == backends {
			upstream(w, "monitoring backends", errors.Join(failed...))
			return
		}
		reply(w, s, nil)
	})
}
