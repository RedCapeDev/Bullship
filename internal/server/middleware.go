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
			if p.Kind == "user" && r.Header.Get("Origin") != "" {
				origin := r.Header.Get("Origin")
				if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
					if !sameOrigin(r, origin) {
						reply(w, nil, fmt.Errorf("%w: cross-origin cookie request", auth.ErrForbidden))
						return
					}
				}
			}
			if c, ok := r.Context().Value(callerKey{}).(*caller); ok {
				c.Principal, c.adminRoute = p, len(types) == 0
			}
			if p.Kind == "user" {
				if len(types) != 0 {
					reply(w, nil, fmt.Errorf("%w: API key required", auth.ErrForbidden))
					return
				}
				next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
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
			// A server or client key is good for one environment only. A route
			// without {env} has nothing to check the key against, so it is refused.
			env := r.PathValue("env")
			if env == "" || env != p.Env {
				reply(w, nil, fmt.Errorf("%w: key bound to environment %s", auth.ErrForbidden, p.Env))
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
		})
	}
}

// A same-origin browser request has Origin == scheme://host.
func sameOrigin(r *http.Request, origin string) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return strings.TrimSuffix(origin, "/") == scheme+"://"+r.Host
}

func (a *App) requireRootAdmin() func(http.Handler) http.Handler {
	requireAuthenticated := a.require()
	return func(next http.Handler) http.Handler {
		return requireAuthenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := auth.PrincipalFrom(r.Context())
			if !isAdmin(p) {
				reply(w, nil, fmt.Errorf("%w: admin required", auth.ErrForbidden))
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

// contentSecurityPolicy lets the UI load only what the binary serves. The UI sets
// style attributes, so styles need 'unsafe-inline'; scripts do not get it.
const contentSecurityPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders sets the browser protections on every response. The admin token
// is in the browser's storage, so a script from another origin must never run in
// the UI, and no other site may put the UI in a frame.
// No Strict-Transport-Security: the server speaks plain HTTP, and the proxy that
// ends TLS is the one that knows the host is HTTPS-only.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// corsMiddleware adds CORS headers only to SDK routes: evaluate, stream and OFREP.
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
		ofrep := path == ofrepFlagsPath || strings.HasPrefix(path, ofrepFlagsPath+"/")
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
		if !sdk && !ofrep || !match {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		expose, allow := "Retry-After", "Authorization, Content-Type, Bullship-Context, X-Bullship-App, X-Bullship-Instance"
		if ofrep {
			expose, allow = expose+", ETag", allow+", If-None-Match, X-API-Key"
		}
		w.Header().Set("Access-Control-Expose-Headers", expose) // a full server tells the SDK when to come back
		if r.Method == "OPTIONS" {
			w.Header().Set("Access-Control-Allow-Headers", allow)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
