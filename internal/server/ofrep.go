package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/bullship-industries/bullship/eval"
	"github.com/bullship-industries/bullship/internal/auth"
)

const ofrepFlagsPath = "/ofrep/v1/evaluate/flags"

type ofrepSuccess struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value,omitempty"`
	Reason  string          `json:"reason"`
	Variant string          `json:"variant"`
}

type ofrepFailure struct {
	Key          string `json:"key,omitempty"`
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorDetails string `json:"errorDetails"`
}

func (a *App) ofrepRoutes(mux *http.ServeMux) {
	mux.Handle("POST "+ofrepFlagsPath+"/{key}", a.requireOFREP(a.trackClient(http.HandlerFunc(a.ofrepFlag))))
	mux.Handle("POST "+ofrepFlagsPath, a.requireOFREP(a.trackClient(http.HandlerFunc(a.ofrepBulk))))
}

func (a *App) requireOFREP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe := r.Clone(r.Context())
		probe.URL.RawQuery = ""
		if key := r.Header.Get("X-API-Key"); key != "" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			probe.Header.Set("Authorization", "Bearer "+key)
		}
		p, err := a.auth.Authenticate(probe)
		if err != nil {
			ofrepError(w, http.StatusUnauthorized, ofrepFailure{ErrorDetails: err.Error()})
			return
		}
		if c, ok := r.Context().Value(callerKey{}).(*caller); ok {
			c.Principal = p
		}
		if p.Kind != "apikey" || p.KeyType != auth.KeyServer && p.KeyType != auth.KeyClient {
			ofrepError(w, http.StatusForbidden, ofrepFailure{ErrorDetails: "forbidden: server or client key required"})
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	})
}

func ofrepError(w http.ResponseWriter, status int, body ofrepFailure) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func ofrepContext(w http.ResponseWriter, r *http.Request) (map[string]any, *ofrepFailure) {
	var raw json.RawMessage
	if err := decode(w, r, &raw); err != nil {
		return nil, &ofrepFailure{ErrorCode: "PARSE_ERROR", ErrorDetails: err.Error()}
	}
	var body map[string]json.RawMessage
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, &ofrepFailure{ErrorCode: "PARSE_ERROR", ErrorDetails: "the request body must be a JSON object"}
		}
	}
	var ctx map[string]any
	if err := json.Unmarshal(body["context"], &ctx); err != nil || ctx == nil {
		return nil, &ofrepFailure{ErrorCode: "INVALID_CONTEXT", ErrorDetails: "context is required and must be an object"}
	}
	if key, ok := ctx["targetingKey"].(string); ok && key != "" {
		if _, has := ctx["userId"]; !has {
			ctx["userId"] = key
		}
	}
	return ctx, nil
}

func (a *App) ofrepConfig(w http.ResponseWriter, r *http.Request) (string, *eval.Config, bool) {
	p, _ := auth.PrincipalFrom(r.Context())
	cfg, ok := a.store.Config(p.Env, p.Projects)
	if !ok {
		ofrepError(w, http.StatusForbidden, ofrepFailure{ErrorDetails: fmt.Sprintf("forbidden: environment %s of this key does not exist", p.Env)})
	}
	return p.Env, cfg, ok
}

func ofrepEvaluate(cfg *eval.Config, key string, ctx map[string]any) (ofrepSuccess, string) {
	value, why, _ := cfg.Evaluate(key, ctx)
	out := ofrepSuccess{Key: key, Value: value, Reason: "STATIC", Variant: "default"}
	if string(value) == "null" {
		out.Value = nil
	}
	if why == "disabled" {
		out.Reason = "DISABLED"
	}
	if rest, ok := strings.CutPrefix(why, "rule:"); ok {
		index, _, _ := strings.Cut(rest, ":")
		n, _ := strconv.Atoi(index)
		rule := cfg.Flags[key].Rules[n]
		out.Reason, out.Variant = "TARGETING_MATCH", strings.ReplaceAll(why, ":", "-")
		if rule.Rollout != nil || len(rule.Variants) != 0 {
			out.Reason = "SPLIT"
		}
	}
	return out, why
}

func (a *App) ofrepFlag(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	ctx, failure := ofrepContext(w, r)
	if failure != nil {
		failure.Key = key
		ofrepError(w, http.StatusBadRequest, *failure)
		return
	}
	env, cfg, ok := a.ofrepConfig(w, r)
	if !ok {
		return
	}
	if _, ok := cfg.Flags[key]; !ok {
		ofrepError(w, http.StatusNotFound, ofrepFailure{Key: key, ErrorCode: "FLAG_NOT_FOUND", ErrorDetails: fmt.Sprintf("Flag '%s' was not found", key)})
		return
	}
	out, why := ofrepEvaluate(cfg, key, ctx)
	sdkCallFrom(r.Context()).count(env, key, why)
	reply(w, out, nil)
}

func (a *App) ofrepBulk(w http.ResponseWriter, r *http.Request) {
	ctx, failure := ofrepContext(w, r)
	if failure != nil {
		ofrepError(w, http.StatusBadRequest, *failure)
		return
	}
	env, cfg, ok := a.ofrepConfig(w, r)
	if !ok {
		return
	}
	keys := make([]string, 0, len(cfg.Flags))
	for key := range cfg.Flags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	flags := make([]ofrepSuccess, 0, len(keys))
	for _, key := range keys {
		out, why := ofrepEvaluate(cfg, key, ctx)
		sdkCallFrom(r.Context()).count(env, key, why)
		flags = append(flags, out)
	}
	body, err := json.Marshal(struct {
		Flags []ofrepSuccess `json:"flags"`
	}{flags})
	if err != nil {
		slog.Error("internal error", "err", err)
		ofrepError(w, http.StatusInternalServerError, ofrepFailure{ErrorDetails: "internal error"})
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Values("If-None-Match"), etag) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	reply(w, json.RawMessage(body), nil)
}

func etagMatches(headers []string, etag string) bool {
	for _, header := range headers {
		for _, candidate := range strings.Split(header, ",") {
			if strings.TrimPrefix(strings.TrimSpace(candidate), "W/") == etag {
				return true
			}
		}
	}
	return false
}
