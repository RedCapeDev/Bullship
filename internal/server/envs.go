package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

func (a *App) envRoutes(mux *http.ServeMux) {
	admin := a.require()
	sdk := a.require(auth.KeyServer, auth.KeyClient)
	mux.Handle("GET /api/environments", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.store.Envs(), nil)
	})))
	mux.Handle("PUT /api/environments/{env}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermEnvManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var body struct {
			Name       string `json:"name"`
			Production *bool  `json:"production"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		e, err := a.store.PutEnv(r.Context(), r.PathValue("env"), body.Name, body.Production)
		reply(w, e, err)
	})))
	mux.Handle("DELETE /api/environments/{env}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermEnvManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		env := r.PathValue("env")
		err := a.store.DeleteEnv(r.Context(), env)
		if err == nil {
			// Else a new environment with the same key would bring the old keys back
			// to life, client keys included. DeleteEnv ended the streams already.
			err = a.auth.RevokeEnv(r.Context(), env)
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))
	mux.Handle("PUT /api/environments/{env}/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, key := r.PathValue("env"), r.PathValue("key")
		var st *store.State
		if err := decode(w, r, &st); err != nil {
			reply(w, nil, err)
			return
		}
		if st == nil {
			reply(w, nil, fmt.Errorf("%w: a JSON body is required; an empty PUT would reset the flag", store.ErrInvalid))
			return
		}
		project, exists := a.store.FlagProject(key)
		if exists {
			if err := a.authorizeFlag(r, auth.PermStateWrite, project, env, key); err != nil {
				reply(w, nil, err)
				return
			}
		}
		version, check, err := ifMatchVersion(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		err = a.withTx(r.Context(), func(tx *sql.Tx) error {
			if current, ok := a.store.FlagProject(key); ok != exists || current != project {
				return errFlagChanged(key)
			}
			if check {
				if err := a.store.CheckStateVersion(env, key, version); err != nil {
					return err
				}
			}
			if err := a.store.PutStateTx(r.Context(), tx, env, key, *st); err != nil {
				return err
			}
			return a.checkNewState(env, key, *st)
		})
		if err != nil {
			reply(w, nil, err)
			return
		}
		stored, ok := a.store.StateOf(env, key)
		if !ok {
			reply(w, nil, fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, key, env))
			return
		}
		reply(w, stored, nil)
	})))
	mux.Handle("GET /api/environments/{env}/flags/{key}/history", admin(http.HandlerFunc(a.stateHistory)))
	mux.Handle("POST /api/environments/{env}/evaluate/{key}", sdk(a.trackClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, key := r.PathValue("env"), r.PathValue("key")
		if err := checkKeys(env, key); err != nil {
			reply(w, nil, err)
			return
		}
		var ctx map[string]any
		if err := decode(w, r, &ctx); err != nil {
			reply(w, nil, err)
			return
		}
		cfg, ok := a.store.Config(env, a.sdkProjects(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", store.ErrNotFound, env))
			return
		}
		if _, ok := cfg.Flags[key]; !ok {
			reply(w, nil, fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, key, env))
			return
		}
		v, why, _ := cfg.Evaluate(key, ctx)
		sdkCallFrom(r.Context()).count(env, key, why)
		reply(w, struct {
			Key    string          `json:"key"`
			Value  json.RawMessage `json:"value"`
			Reason string          `json:"reason"`
		}{key, v, why}, nil)
	}))))
	mux.Handle("POST /api/environments/{env}/evaluate", sdk(a.trackClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		if err := checkKeys(env); err != nil {
			reply(w, nil, err)
			return
		}
		var ctx map[string]any
		if err := decode(w, r, &ctx); err != nil {
			reply(w, nil, err)
			return
		}
		cfg, ok := a.store.Config(env, a.sdkProjects(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", store.ErrNotFound, env))
			return
		}
		reply(w, sdkCallFrom(r.Context()).evaluateAll(env, cfg, ctx), nil)
	}))))
	mux.Handle("POST /api/environments/{env}/explain/{key}", admin(http.HandlerFunc(a.explain)))
	server := a.require(auth.KeyServer)
	mux.Handle("GET /api/environments/{env}/config", server(a.trackClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		cfg, ok := a.store.Config(env, a.sdkProjects(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", store.ErrNotFound, env))
			return
		}
		reply(w, cfg, nil)
	}))))
}

var stateTagRE = regexp.MustCompile(`^"([0-9]{1,18})"$`)

func ifMatchVersion(r *http.Request) (version int64, set bool, err error) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		return 0, false, nil
	}
	tag := stateTagRE.FindStringSubmatch(values[0])
	if len(values) > 1 || tag == nil {
		return 0, false, fmt.Errorf("%w: If-Match must be one flag state version in double quotes", store.ErrInvalid)
	}
	version, err = strconv.ParseInt(tag[1], 10, 64)
	return version, true, err
}

const stateHistoryPage = 20

type stateRecord struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	ActorName string          `json:"actor_name"`
	State     json.RawMessage `json:"state"`
}

func (a *App) stateHistory(w http.ResponseWriter, r *http.Request) {
	env, key := r.PathValue("env"), r.PathValue("key")
	if err := checkKeys(env, key); err != nil {
		reply(w, nil, err)
		return
	}
	project, ok := a.store.FlagProject(key)
	if !ok || !a.store.HasEnv(env) || a.requireVisible(r, project) != nil {
		reply(w, nil, fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, key, env))
		return
	}
	cursor, err := parseAuditInt64(r.URL.Query().Get("cursor"), "cursor")
	if err != nil {
		reply(w, nil, err)
		return
	}
	events, err := a.store.EventsContext(r.Context(), store.EventQuery{
		Type: "state.updated", Project: project, Env: env, Flag: key, Cursor: cursor, Limit: stateHistoryPage,
	})
	if err != nil {
		reply(w, nil, err)
		return
	}
	out := make([]stateRecord, len(events))
	for i, e := range events {
		out[i] = stateRecord{ID: e.ID, At: e.At, ActorName: e.ActorName, State: e.Data}
	}
	reply(w, out, nil)
}

const maxExplainedActual = 1024

func (a *App) explain(w http.ResponseWriter, r *http.Request) {
	env, key := r.PathValue("env"), r.PathValue("key")
	if err := checkKeys(env, key); err != nil {
		reply(w, nil, err)
		return
	}
	notFound := fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, key, env)
	project, ok := a.store.FlagProject(key)
	if !ok || a.requireVisible(r, project) != nil {
		reply(w, nil, notFound)
		return
	}
	var ctx map[string]any
	if err := decode(w, r, &ctx); err != nil {
		reply(w, nil, err)
		return
	}
	cfg, ok := a.store.Config(env, a.sdkProjects(r))
	if !ok {
		reply(w, nil, notFound)
		return
	}
	out, ok := cfg.Explain(key, ctx)
	if !ok {
		reply(w, nil, notFound)
		return
	}
	shortenActuals(out)
	reply(w, out, nil)
}

func shortenActuals(e eval.Explanation) {
	short := map[string]string{}
	for _, rule := range e.Rules {
		for i := range rule.Conditions {
			c := &rule.Conditions[i]
			if c.Missing {
				continue
			}
			text, seen := short[c.Attr]
			if !seen {
				if b, err := json.Marshal(c.Actual); err == nil && len(b) > maxExplainedActual {
					text = strings.ToValidUTF8(string(b[:maxExplainedActual]), "")
				}
				short[c.Attr] = text
			}
			if text != "" {
				c.Actual, c.Truncated = text, true
			}
		}
	}
}

func (a *App) sdkProjects(r *http.Request) []string {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return nil
	}
	return a.authz.SDKProjects(p)
}

func checkKeys(keys ...string) error {
	for _, k := range keys {
		if !store.ValidKey(k) {
			return fmt.Errorf("%w: key %q", store.ErrInvalid, k)
		}
	}
	return nil
}

func (a *App) checkNewState(env, key string, st store.State, alsoStored ...eval.Rule) error {
	current, _ := a.store.StateOf(env, key)
	if err := eval.CheckNewRules(st.Rules, append(alsoStored, current.Rules...)); err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	return nil
}
