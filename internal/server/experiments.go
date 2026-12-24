package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/experiment"
	"github.com/bullship-industries/bullship/internal/store"
)

const (
	experimentPurgeEvery = 10 * time.Minute

	resultBadRatio     = "bad_sample_ratio"
	resultCollecting   = "collecting"
	resultNoDifference = "no_difference_yet"
	resultBetter       = "better"
	resultWorse        = "worse"
)

type ExperimentArm struct {
	Variant int             `json:"variant"`
	Value   json.RawMessage `json:"value"`
	Control bool            `json:"control"`
	experiment.Arm
	Mean       float64                `json:"mean"`
	Comparison *experiment.Comparison `json:"comparison,omitempty"`
	Status     string                 `json:"status,omitempty"`
}

type ExperimentMetricResult struct {
	store.ExperimentMetric
	Arms []ExperimentArm `json:"arms"`
}

type ExperimentResults struct {
	Experiment  store.Experiment         `json:"experiment"`
	Status      string                   `json:"status"`
	SampleRatio float64                  `json:"sample_ratio"`
	Mismatched  int64                    `json:"mismatched"`
	Metrics     []ExperimentMetricResult `json:"metrics"`
}

func comparisonStatus(c experiment.Comparison, direction string) string {
	switch {
	case !c.Significant:
		return resultNoDifference
	case (c.Diff > 0) == (direction == "increase"):
		return resultBetter
	}
	return resultWorse
}

func overallStatus(arms []ExperimentArm) string {
	seen := map[string]int{}
	compared := 0
	for _, arm := range arms {
		if arm.Status != "" {
			seen[arm.Status]++
			compared++
		}
	}
	switch {
	case seen[resultBetter] > 0:
		return resultBetter
	case compared == 0 || seen[resultCollecting] == compared:
		return resultCollecting
	case seen[resultWorse] == compared:
		return resultWorse
	}
	return resultNoDifference
}

func experimentResults(e store.Experiment, totals []store.ExperimentTotal, mismatched int64) ExperimentResults {
	out := ExperimentResults{Experiment: e, Status: resultCollecting, SampleRatio: 1, Mismatched: mismatched, Metrics: []ExperimentMetricResult{}}
	type cell struct{ metric, variant int }
	byCell := map[cell]store.ExperimentTotal{}
	for _, t := range totals {
		byCell[cell{t.Metric, t.Variant}] = t
	}
	units, weights := make([]int64, len(e.Variants)), make([]int, len(e.Variants))
	served := 0
	for i, v := range e.Variants {
		units[i], weights[i] = byCell[cell{store.ExposureMetric, i}].Units, v.Weight
		if v.Weight > 0 {
			served++
		}
	}
	if e.State != store.ExperimentDraft {
		out.SampleRatio = experiment.SampleRatio(units, weights)
	}
	alpha := experiment.DefaultAlpha / float64(max(served-1, 1))
	for m, metric := range e.Metrics {
		result := ExperimentMetricResult{ExperimentMetric: metric, Arms: []ExperimentArm{}}
		arm := func(variant int) experiment.Arm {
			t := byCell[cell{m, variant}]
			return experiment.Arm{Units: units[variant], Converted: t.Converted, Sum: t.Sum, SumSq: t.SumSq}
		}
		for i, v := range e.Variants {
			if v.Weight == 0 {
				continue
			}
			row := ExperimentArm{Variant: i, Value: v.Value, Control: i == e.Control, Arm: arm(i)}
			row.Mean = row.Arm.Mean()
			if !row.Control {
				row.Status = resultCollecting
				if c, ok := experiment.Compare(arm(e.Control), row.Arm, alpha); ok {
					row.Comparison, row.Status = &c, comparisonStatus(c, metric.Direction)
				}
			}
			result.Arms = append(result.Arms, row)
		}
		if metric.Primary {
			out.Status = overallStatus(result.Arms)
		}
		out.Metrics = append(out.Metrics, result)
	}
	if out.SampleRatio < experiment.MinSampleRatio {
		out.Status = resultBadRatio
	}
	return out
}

func (a *App) visibleExperiment(r *http.Request, write bool) (store.Experiment, error) {
	key := r.PathValue("key")
	e, ok := a.store.Experiment(key)
	if !ok || a.requireVisible(r, e.Project) != nil {
		return store.Experiment{}, fmt.Errorf("%w: experiment %s", store.ErrNotFound, key)
	}
	if write {
		return e, a.authorize(r, auth.PermStateWrite, e.Project, e.Env)
	}
	return e, nil
}

func (a *App) putExperiment(w http.ResponseWriter, r *http.Request) (store.Experiment, error) {
	var body store.Experiment
	if err := decode(w, r, &body); err != nil {
		return store.Experiment{}, err
	}
	body.Key = r.PathValue("key")
	old, exists := a.store.Experiment(body.Key)
	if exists {
		if a.requireVisible(r, old.Project) != nil {
			return store.Experiment{}, fmt.Errorf("%w: experiment key %s is not available", store.ErrConflict, body.Key)
		}
		if err := a.authorize(r, auth.PermStateWrite, old.Project, old.Env); err != nil {
			return store.Experiment{}, err
		}
	}
	project, ok := a.store.FlagProject(body.Flag)
	if !ok || a.requireVisible(r, project) != nil || !a.store.HasEnv(body.Env) {
		return store.Experiment{}, fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, body.Flag, body.Env)
	}
	if err := a.authorize(r, auth.PermStateWrite, project, body.Env); err != nil {
		return store.Experiment{}, err
	}
	return a.store.PutExperiment(r.Context(), body, project, old.Project)
}

func (a *App) shipExperiment(ctx context.Context, key, project string, variant int) (store.Experiment, error) {
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		st, e, err := a.store.ShippedState(key, project, variant)
		if err != nil {
			return err
		}
		if !a.store.CRRequired(project, e.Env) {
			if err := a.store.PutStateTx(ctx, tx, e.Env, e.Flag, st); err != nil {
				return err
			}
			return a.store.MarkShippedTx(ctx, tx, key, project, variant, nil)
		}
		cr, err := a.CreateChangeRequest(ctx, tx, ChangeRequest{
			Project: project, Env: e.Env, State: "in_review",
			Title:   fmt.Sprintf("Experiment %s: ship variant %d", e.Key, variant+1),
			Changes: []Change{{Op: "set_state", Flag: e.Flag, Payload: &st}},
		})
		if err != nil {
			return err
		}
		return a.store.MarkShippedTx(ctx, tx, key, project, variant, &cr.ID)
	})
	e, _ := a.store.Experiment(key)
	return e, err
}

func (a *App) shipRequestDone(ctx context.Context, tx *sql.Tx, cr ChangeRequest) {
	if err := a.store.FinishShipRequest(ctx, tx, cr); err != nil {
		slog.Error("experiment change request outcome", "change_request", cr.ID, "err", err)
	}
}

func (a *App) ingestExperimentEvents(w http.ResponseWriter, r *http.Request) {
	var batch store.ExperimentBatch
	if err := decode(w, r, &batch); err != nil {
		reply(w, nil, err)
		return
	}
	p, _ := auth.PrincipalFrom(r.Context())
	if err := a.store.IngestExperimentEvents(r.Context(), p.Env, p.Projects, batch); err != nil {
		reply(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) experimentRoutes(mux *http.ServeMux) {
	authenticated := a.require()
	handle := func(pattern string, write bool, fn func(http.ResponseWriter, *http.Request, store.Experiment) (any, error)) {
		mux.Handle(pattern, authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e, err := a.visibleExperiment(r, write)
			if err != nil {
				reply(w, nil, err)
				return
			}
			out, err := fn(w, r, e)
			reply(w, out, err)
		})))
	}
	mux.Handle("GET /api/experiments", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := []store.Experiment{}
		for _, e := range a.store.Experiments() {
			if a.requireVisible(r, e.Project) == nil {
				out = append(out, e)
			}
		}
		reply(w, out, nil)
	})))
	mux.Handle("PUT /api/experiments/{key}", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.putExperiment(w, r)
		reply(w, out, err)
	})))
	handle("GET /api/experiments/{key}", false, func(_ http.ResponseWriter, _ *http.Request, e store.Experiment) (any, error) {
		return e, nil
	})
	handle("GET /api/experiments/{key}/results", false, func(_ http.ResponseWriter, r *http.Request, e store.Experiment) (any, error) {
		totals, mismatched, err := a.store.ExperimentTotals(r.Context(), e.Key)
		if err != nil {
			return nil, err
		}
		return experimentResults(e, totals, mismatched), nil
	})
	handle("DELETE /api/experiments/{key}", true, func(_ http.ResponseWriter, r *http.Request, e store.Experiment) (any, error) {
		return map[string]bool{"ok": true}, a.store.DeleteExperiment(r.Context(), e.Key, e.Project)
	})
	handle("POST /api/experiments/{key}/start", true, func(_ http.ResponseWriter, r *http.Request, e store.Experiment) (any, error) {
		return a.store.StartExperiment(r.Context(), e.Key, e.Project)
	})
	handle("POST /api/experiments/{key}/stop", true, func(_ http.ResponseWriter, r *http.Request, e store.Experiment) (any, error) {
		return a.store.StopExperiment(r.Context(), e.Key, e.Project)
	})
	handle("POST /api/experiments/{key}/ship", true, func(w http.ResponseWriter, r *http.Request, e store.Experiment) (any, error) {
		var body struct {
			Variant *int `json:"variant"`
		}
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		if body.Variant == nil {
			return nil, fmt.Errorf("%w: the variant to ship is required", store.ErrInvalid)
		}
		return a.shipExperiment(r.Context(), e.Key, e.Project, *body.Variant)
	})
	mux.Handle("POST /api/experiment-events", a.requireServerKey(a.trackClient(http.HandlerFunc(a.ingestExperimentEvents))))
}
