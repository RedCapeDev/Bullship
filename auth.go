package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Principal is the authenticated caller placed in the request context.
type Principal struct {
	Kind     string    `json:"-"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	KeyType  KeyType   `json:"type"`
	Env      string    `json:"env,omitempty"`
	Projects []string  `json:"projects"`
	At       time.Time `json:"at"`
}

var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
)

type principalKey struct{}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func principalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Authenticate extracts and validates a token from the request.
// Bearer header is tried first. ?key= is accepted only on routes ending in /stream
// and only for client keys: a URL lands in proxy and ingress logs, and a client key
// is the only kind that is public anyway.
func (a *Auth) Authenticate(r *http.Request) (Principal, error) {
	token, fromQuery := "", false
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token = strings.TrimPrefix(auth, "Bearer ")
	} else if strings.HasSuffix(r.URL.Path, "/stream") {
		token, fromQuery = r.URL.Query().Get("key"), true
	}
	if token == "" {
		return Principal{}, fmt.Errorf("%w: missing token", ErrUnauthorized)
	}
	errQuery := fmt.Errorf("%w: ?key= takes client keys only; send other keys in the Authorization header", ErrUnauthorized)

	sum := sha256.Sum256([]byte(token))
	if a.adminToken != "" && subtle.ConstantTimeCompare(sum[:], a.adminHash[:]) == 1 {
		if fromQuery {
			return Principal{}, errQuery
		}
		return Principal{
			Kind:     "apikey",
			ID:       "env-token",
			Name:     "BULLSHIP_ADMIN_TOKEN",
			KeyType:  KeyAdmin,
			Projects: []string{"*"},
			At:       time.Now(),
		}, nil
	}

	hash := hex.EncodeToString(sum[:])
	a.mu.RLock()
	e, ok := a.byHash[hash]
	a.mu.RUnlock()
	if !ok {
		return Principal{}, fmt.Errorf("%w: unknown token", ErrUnauthorized)
	}
	if fromQuery && e.Type != KeyClient {
		return Principal{}, errQuery
	}

	now := time.Now().Unix()
	e.lastUsed.Store(now)
	e.dirty.Store(true)
	return Principal{
		Kind:     "apikey",
		ID:       e.ID,
		Name:     e.Name,
		KeyType:  e.Type,
		Env:      e.Env,
		Projects: e.Projects,
		At:       time.Now(),
	}, nil
}

// Require returns middleware that enforces key type and environment binding.
// Admin keys always pass. Require() with no types requires admin.
func (a *Auth) Require(types ...KeyType) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := a.Authenticate(r)
			if err != nil {
				reply(w, nil, err)
				return
			}
			if p.KeyType == KeyAdmin {
				next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
				return
			}
			if len(types) == 0 {
				reply(w, nil, fmt.Errorf("%w: admin required", ErrForbidden))
				return
			}
			allowed := false
			for _, t := range types {
				if t == p.KeyType {
					allowed = true
					break
				}
			}
			if !allowed {
				reply(w, nil, fmt.Errorf("%w: key type %s not allowed", ErrForbidden, p.KeyType))
				return
			}
			env := r.PathValue("env")
			if env != "" && env != p.Env {
				reply(w, nil, fmt.Errorf("%w: key bound to environment %s", ErrForbidden, p.Env))
				return
			}
			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
		})
	}
}

// corsMiddleware adds CORS headers only to SDK routes: evaluate and stream.
func corsMiddleware(origins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		sdk := false
		if strings.HasPrefix(path, "/api/environments/") {
			rest := strings.TrimPrefix(path, "/api/environments/")
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) == 2 {
				suffix := parts[1]
				if suffix == "stream" || strings.HasPrefix(suffix, "evaluate") {
					sdk = true
				}
			}
		}
		origin := r.Header.Get("Origin")
		match := false
		if origin != "" {
			for _, o := range origins {
				if o == origin {
					match = true
					break
				}
			}
		}
		if !sdk || !match {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Expose-Headers", "Retry-After") // a full server tells the SDK when to come back
		if r.Method == "OPTIONS" {
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Bullship-Context")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// projectListKey builds a stable cache key from a project slice.
func projectListKey(projects []string) string {
	sorted := append([]string{}, projects...)
	sort.Strings(sorted)
	return strings.Join(sorted, ",")
}
