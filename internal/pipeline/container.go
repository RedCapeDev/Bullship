package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/bullship-industries/bullship/internal/kube"
	"github.com/bullship-industries/bullship/internal/store"
)

const maxAPIErrors = 5

var nonEnv = regexp.MustCompile(`[^A-Z0-9_]`)

func (e *Engine) SetJobDefaults(d kube.JobDefaults) { e.jobDefaults = d }

func (e *Engine) JobDefaults() kube.JobDefaults { return e.jobDefaults }

func expandNode(nd Node, v Vars) (map[string]any, error) {
	if nd.Type != "script" {
		return ExpandParams(nd.Params, v)
	}
	raw := maps.Clone(nd.Params)
	delete(raw, "script")
	p, err := ExpandParams(raw, v)
	if err != nil {
		return nil, err
	}
	if script, ok := nd.Params["script"]; ok {
		p["script"] = script
	}
	return p, nil
}

func paramEnv(env map[string]string, params map[string]string) error {
	from := map[string]string{}
	for _, k := range slices.Sorted(maps.Keys(params)) {
		name := "BS_PARAM_" + nonEnv.ReplaceAllString(strings.ToUpper(k), "_")
		if prev, dup := from[name]; dup {
			return invalid("parameters %q and %q both map to env %s", prev, k, name)
		}
		if _, taken := env[name]; taken {
			return invalid("parameter %q maps to env %s, which is already set", k, name)
		}
		from[name] = k
	}
	for name, k := range from {
		env[name] = params[k]
	}
	return nil
}

func (e *Engine) container(ctx context.Context, s *stepRun, outputs map[string]map[string]string) (map[string]string, error) {
	if e.jobs == nil {
		return nil, errors.New("kubernetes not configured")
	}
	p, err := expandNode(s.node, Vars{Params: s.run.Params, RunID: s.run.ID, Outputs: outputs})
	if err != nil {
		return nil, err
	}
	j, err := kube.Spec(s.node.Type, p, s.run.ID, s.node.ID, e.jobDefaults)
	if err != nil {
		return nil, err
	}
	if s.node.Type == "script" {
		if err := paramEnv(j.Env, s.run.Params); err != nil {
			return nil, err
		}
	}
	resume := s.st.JobName != ""
	if !resume {
		s.st.JobName = j.Name
		e.put(s.st)
		if err := e.jobs.Create(context.WithoutCancel(ctx), j); err != nil {
			e.deleteJob(j)
			return nil, err
		}
	}
	j.Name = s.st.JobName
	fails := 0
	for {
		st, err := e.jobs.Status(ctx, j.Namespace, j.Name)
		var log string
		if err == nil && st.Done {
			log, err = e.jobs.Logs(ctx, j.Namespace, j.Name)
		}
		switch {
		case ctx.Err() != nil:
			if errors.Is(context.Cause(ctx), errCancelled) {
				e.deleteJob(j)
			}
			return nil, ctx.Err()
		case errors.Is(err, store.ErrNotFound) && resume:
			return nil, errors.New("job gone while engine was down")
		case errors.Is(err, store.ErrNotFound):
			return nil, err
		case err != nil:
			if fails++; fails > maxAPIErrors {
				e.deleteJob(j)
				return nil, err
			}
		case st.Done:
			s.log(log)
			out := kube.ParseOutputs(log)
			if st.Failed {
				return out, fmt.Errorf("job %s failed: %s", j.Name, st.Message)
			}
			return out, nil
		default:
			fails = 0
		}
		sleep(ctx, e.Tick)
	}
}

func (e *Engine) deleteJob(j kube.JobSpec) {
	if err := e.jobs.Delete(context.Background(), j.Namespace, j.Name); err != nil {
		slog.Error("pipeline: delete job", "job", j.Name, "err", err)
	}
}
