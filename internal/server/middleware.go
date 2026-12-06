package server

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/bullship-industries/bullship/internal/auth"
)

// require returns middleware that enforces key type and environment binding.
// Admin keys always pass. require() with no types requires admin.
func (a *App) require(types ...auth.KeyType) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := a.auth.Authenticate(r)
			if err != nil {
				reply(w, nil, err)
				return
			}
			if p.KeyType == auth.KeyAdmin {
				next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
				return
			}
			if len(types) == 0 {
				reply(w, nil, fmt.Errorf("%w: admin required", auth.ErrForbidden))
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
				reply(w, nil, fmt.Errorf("%w: key type %s not allowed", auth.ErrForbidden, p.KeyType))
				return
			}
			env := r.PathValue("env")
			if env != "" && env != p.Env {
				reply(w, nil, fmt.Errorf("%w: key bound to environment %s", auth.ErrForbidden, p.Env))
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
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
