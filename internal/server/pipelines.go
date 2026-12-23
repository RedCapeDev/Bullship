package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/pipeline"
	"github.com/bullship-industries/bullship/internal/store"
)

type runRequest struct {
	Version int               `json:"version"`
	Params  map[string]string `json:"params"`
}

func actor(r *http.Request) pipeline.Actor {
	p, _ := auth.PrincipalFrom(r.Context())
	return pipeline.Actor{ID: p.ID, Name: p.Name}
}

func queryInt(r *http.Request, name string) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%w: %s %q is not a number", store.ErrInvalid, name, v)
	}
	return n, nil
}

func (a *App) pipelineRoutes(mux *http.ServeMux) {
	admin := a.requireRootAdmin()
	handle := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, admin(h)) }
	empty := struct{}{}

	handle("GET /api/pipelines", func(w http.ResponseWriter, r *http.Request) {
		ps, err := a.pipes.List(r.Context())
		reply(w, ps, err)
	})
	handle("POST /api/pipelines", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Project string         `json:"project"`
			Name    string         `json:"name"`
			Graph   pipeline.Graph `json:"graph"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		p, err := a.pipes.Create(r.Context(), body.Project, body.Name, body.Graph, actor(r))
		reply(w, p, err)
	})
	handle("GET /api/pipelines/export", a.exportPipelines)
	handle("GET /api/pipelines/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := a.pipes.Get(r.Context(), r.PathValue("id"))
		reply(w, p, err)
	})
	handle("GET /api/pipelines/{id}/versions/{v}", func(w http.ResponseWriter, r *http.Request) {
		v, err := strconv.Atoi(r.PathValue("v"))
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: version %q", store.ErrInvalid, r.PathValue("v")))
			return
		}
		g, err := a.pipes.GetVersion(r.Context(), r.PathValue("id"), v)
		reply(w, g, err)
	})
	handle("PUT /api/pipelines/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Graph pipeline.Graph `json:"graph"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		p, err := a.pipes.Save(r.Context(), r.PathValue("id"), body.Graph, actor(r))
		reply(w, p, err)
	})
	handle("DELETE /api/pipelines/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, empty, a.pipes.Delete(r.Context(), r.PathValue("id"), actor(r)))
	})
	handle("POST /api/pipelines/{id}/plan", func(w http.ResponseWriter, r *http.Request) {
		var body runRequest
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		nodes, err := a.plan(r, r.PathValue("id"), body)
		reply(w, map[string]any{"nodes": nodes}, err)
	})
	handle("POST /api/pipelines/{id}/runs", func(w http.ResponseWriter, r *http.Request) {
		var body runRequest
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		run, err := a.engine.StartRun(r.Context(), r.PathValue("id"), body.Version, body.Params, actor(r))
		reply(w, run, err)
	})
	handle("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		limit, err := queryInt(r, "limit")
		if err != nil {
			reply(w, nil, err)
			return
		}
		runs, err := a.pipes.ListRuns(r.Context(), r.URL.Query().Get("pipeline"), limit)
		reply(w, runs, err)
	})
	handle("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := a.pipes.GetRun(r.Context(), r.PathValue("id"))
		reply(w, run, err)
	})
	handle("GET /api/runs/{id}/stream", a.runStream)
	handle("POST /api/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		reply(w, empty, a.engine.Cancel(r.Context(), r.PathValue("id"), actor(r)))
	})
	handle("POST /api/runs/{id}/steps/{node}/approve", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Approve bool   `json:"approve"`
			Comment string `json:"comment"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, empty, a.engine.Decide(r.Context(), r.PathValue("id"), r.PathValue("node"), body.Approve, body.Comment, actor(r)))
	})
	handle("GET /api/runs/{id}/steps/{node}/log", func(w http.ResponseWriter, r *http.Request) {
		log, err := a.pipes.StepLog(r.Context(), r.PathValue("id"), r.PathValue("node"))
		reply(w, map[string]string{"log": log}, err)
	})
	handle("GET /api/releases", func(w http.ResponseWriter, r *http.Request) {
		rels, err := a.pipes.Releases(r.Context())
		reply(w, map[string]any{"envs": a.store.Envs(), "releases": rels}, err)
	})
	handle("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		limit, err := queryInt(r, "limit")
		if err != nil {
			reply(w, nil, err)
			return
		}
		q := r.URL.Query()
		evs, err := a.pipes.Events(r.Context(), q.Get("type"), q.Get("target"), limit)
		reply(w, evs, err)
	})
}

func (a *App) plan(r *http.Request, id string, body runRequest) ([]pipeline.PlanNode, error) {
	ctx := r.Context()
	if body.Version == 0 {
		p, err := a.pipes.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		body.Version = p.Version
	}
	g, err := a.pipes.GetVersion(ctx, id, body.Version)
	if err != nil {
		return nil, err
	}
	params, err := pipeline.Params(g, body.Params)
	if err != nil {
		return nil, err
	}
	return pipeline.Plan(g, params, a.pipes.Lookup(ctx), a.engine.JobDefaults())
}

func runFinished(status string) bool {
	return status == "succeeded" || status == "failed" || status == "cancelled"
}

func (a *App) runStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := a.pipes.GetRun(r.Context(), id); err != nil {
		reply(w, nil, err)
		return
	}
	// A run id is not an environment key: the broker slot only counts the stream
	// against the cap and ends it on shutdown or a key revocation.
	closed, release, ok := a.store.Broker.Subscribe("run/" + id)
	if !ok {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many open streams", http.StatusServiceUnavailable)
		return
	}
	defer release()
	changed, unsubscribe := a.engine.Subscribe(id)
	defer unsubscribe()

	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	send := func(format string, args ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		_, err := fmt.Fprintf(w, format, args...)
		return err == nil && rc.Flush() == nil
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	tick := time.NewTicker(streamHeartbeat)
	defer tick.Stop()
	var lastSent []byte
	for {
		run, err := a.pipes.GetRun(r.Context(), id)
		if err != nil {
			return
		}
		data, err := json.Marshal(run)
		if err != nil {
			return
		}
		if !bytes.Equal(data, lastSent) {
			if !send("event: run\ndata: %s\n\n", data) {
				return
			}
			lastSent = data
		}
		if runFinished(run.Status) {
			return
		}
	wait:
		for {
			select {
			case <-r.Context().Done():
				return
			case _, ok := <-closed:
				if !ok {
					return
				}
				break wait
			case <-changed:
				break wait
			case <-tick.C:
				if !send(": ping\n\n") {
					return
				}
			}
		}
	}
}

var plainYAML = regexp.MustCompile(`^[A-Za-z_/][A-Za-z0-9_./-]*$`)

func yamlScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		n := x.String()
		if i := strings.IndexAny(n, "eE"); i >= 0 && !strings.Contains(n[:i], ".") {
			n = n[:i] + ".0" + n[i:]
		}
		return n
	case string:
		switch strings.ToLower(x) {
		case "y", "n", "yes", "no", "on", "off", "true", "false", "null":
		default:
			if plainYAML.MatchString(x) {
				return x
			}
		}
		return strconv.Quote(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func writeYAML(b *strings.Builder, v any, indent string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			b.WriteString(" {}\n")
			return
		}
		b.WriteString("\n")
		for _, k := range slices.Sorted(maps.Keys(x)) {
			b.WriteString(indent + yamlScalar(k) + ":")
			writeYAML(b, x[k], indent+"  ")
		}
	case []any:
		if len(x) == 0 {
			b.WriteString(" []\n")
			return
		}
		b.WriteString("\n")
		for _, e := range x {
			b.WriteString(indent + "-")
			writeYAML(b, e, indent+"  ")
		}
	default:
		b.WriteString(" " + yamlScalar(x) + "\n")
	}
}

func (a *App) exportPipelines(w http.ResponseWriter, r *http.Request) {
	ps, err := a.pipes.List(r.Context())
	if err != nil {
		reply(w, nil, err)
		return
	}
	var b strings.Builder
	for _, p := range ps {
		g, err := a.pipes.GetVersion(r.Context(), p.ID, p.Version)
		if err != nil {
			reply(w, nil, err)
			return
		}
		raw, err := json.Marshal(g)
		if err != nil {
			reply(w, nil, err)
			return
		}
		var graph any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&graph); err != nil {
			reply(w, nil, err)
			return
		}
		fmt.Fprintf(&b, "---\nid: %s\nproject: %s\nname: %s\nversion: %d\ngraph:", yamlScalar(p.ID), yamlScalar(p.Project), yamlScalar(p.Name), p.Version)
		writeYAML(&b, graph, "  ")
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(b.String()))
}
