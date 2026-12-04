package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

func (a *App) envRoutes(mux *http.ServeMux) {
	admin := a.auth.Require()
	sdk := a.auth.Require(KeyServer, KeyClient)
	mux.Handle("GET /api/environments", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.store.Envs(), nil)
	})))
	mux.Handle("PUT /api/environments/{env}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		e := Env{Key: r.PathValue("env"), Name: body.Name}
		if e.Name == "" {
			e.Name = e.Key
		}
		if err := a.store.PutEnv(r.Context(), e); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, e, nil)
	})))
	mux.Handle("DELETE /api/environments/{env}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.store.DeleteEnv(r.Context(), r.PathValue("env")))
	})))
	mux.Handle("PUT /api/environments/{env}/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, key := r.PathValue("env"), r.PathValue("key")
		var st *State
		if err := decode(w, r, &st); err != nil {
			reply(w, nil, err)
			return
		}
		if st == nil {
			reply(w, nil, fmt.Errorf("%w: a JSON body is required; an empty PUT would reset the flag", ErrInvalid))
			return
		}
		if err := a.store.PutState(r.Context(), env, key, *st); err != nil {
			reply(w, nil, err)
			return
		}
		stored, ok := a.store.stateOf(env, key)
		if !ok {
			reply(w, nil, fmt.Errorf("%w: flag %s in environment %s", ErrNotFound, key, env))
			return
		}
		reply(w, stored, nil)
	})))
	mux.Handle("POST /api/environments/{env}/evaluate/{key}", sdk(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		cfg, ok := a.store.Config(env, projectsFrom(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", ErrNotFound, env))
			return
		}
		if _, ok := cfg.Flags[key]; !ok {
			reply(w, nil, fmt.Errorf("%w: flag %s in environment %s", ErrNotFound, key, env))
			return
		}
		v, why, _ := cfg.Evaluate(key, ctx)
		reply(w, struct {
			Key    string          `json:"key"`
			Value  json.RawMessage `json:"value"`
			Reason string          `json:"reason"`
		}{key, v, why}, nil)
	})))
	mux.Handle("POST /api/environments/{env}/evaluate", sdk(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		cfg, ok := a.store.Config(env, projectsFrom(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", ErrNotFound, env))
			return
		}
		reply(w, cfg.EvaluateAll(ctx), nil)
	})))
	server := a.auth.Require(KeyServer)
	mux.Handle("GET /api/environments/{env}/config", server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		cfg, ok := a.store.Config(env, projectsFrom(r))
		if !ok {
			reply(w, nil, fmt.Errorf("%w: environment %s", ErrNotFound, env))
			return
		}
		reply(w, cfg, nil)
	})))
}

func projectsFrom(r *http.Request) []string {
	p, ok := principalFrom(r.Context())
	if !ok {
		return nil
	}
	return p.Projects
}

func checkKeys(keys ...string) error {
	for _, k := range keys {
		if !validKey(k) {
			return fmt.Errorf("%w: key %q", ErrInvalid, k)
		}
	}
	return nil
}
