// Package auth authenticates a request: the admin token, the API keys in the
// database and the static keys of BULLSHIP_KEYS.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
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

// WithPrincipal returns ctx with the authenticated caller in it.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the caller that WithPrincipal put in ctx.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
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
