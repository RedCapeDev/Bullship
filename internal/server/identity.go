package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
	"golang.org/x/oauth2"
)

const sessionCookie = "bullship_session"

func (a *App) identityRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/auth/setup", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Bullship-Setup-Token")
		var body struct{ Email, Name, Password string }
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		u, err := a.authz.SetupAdmin(r.Context(), token, body.Email, body.Name, body.Password)
		reply(w, u, err)
	}))
	mux.Handle("POST /api/auth/login", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		token, user, err := a.authz.Login(r.Context(), body.Email, body.Password, clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
		if err != nil {
			setRetryAfter(w, err)
			reply(w, nil, err)
			return
		}
		setSessionCookie(w, r, token)
		reply(w, user, nil)
	}))
	mux.Handle("POST /api/auth/logout", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			a.authz.Logout(r.Context(), cookie.Value)
		}
		clearSessionCookie(w, r)
		reply(w, map[string]bool{"ok": true}, nil)
	}))
	mux.Handle("GET /api/auth/me", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := a.auth.Authenticate(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, p, nil)
	}))

	admin := a.require()
	mux.Handle("POST /api/auth/password", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		if p.Kind != "user" {
			reply(w, nil, fmt.Errorf("%w: sign in as a user to change your password", auth.ErrForbidden))
			return
		}
		var body struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		token, err := a.authz.ChangePassword(r.Context(), p.UserID, body.CurrentPassword, body.NewPassword, clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
		if err != nil {
			setRetryAfter(w, err)
			reply(w, nil, err)
			return
		}
		if isAdmin(p) {
			a.store.Broker.Kick()
		}
		setSessionCookie(w, r, token)
		reply(w, map[string]bool{"ok": true}, nil)
	})))
	mux.Handle("GET /api/settings", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.authz.Settings(), nil)
	})))
	mux.Handle("PUT /api/settings/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var value json.RawMessage
		if err := decode(w, r, &value); err != nil {
			reply(w, nil, err)
			return
		}
		if err := a.authz.SetSetting(r.Context(), r.PathValue("key"), value); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, value, nil)
	})))

	mux.Handle("GET /api/users", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.authz.Users(), nil)
	})))
	mux.Handle("POST /api/users", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var body struct {
			Email    string `json:"email"`
			Name     string `json:"name"`
			Password string `json:"password"`
			RootRole string `json:"root_role"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		u, err := a.authz.CreateUser(r.Context(), body.Email, body.Name, body.Password, body.RootRole)
		reply(w, u, err)
	})))
	mux.Handle("PUT /api/users/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: user id", store.ErrInvalid))
			return
		}
		var body auth.UserUpdate
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		u, err := a.authz.UpdateUser(r.Context(), id, body)
		if err == nil && (body.Disabled != nil || body.RootRole != nil || body.Password != nil) {
			a.store.Broker.Kick()
		}
		reply(w, u, err)
	})))
	mux.Handle("DELETE /api/users/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: user id", store.ErrInvalid))
			return
		}
		err = a.authz.DeleteUser(r.Context(), id)
		if err == nil {
			a.store.Broker.Kick()
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))

	mux.Handle("GET /api/service-accounts", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.authz.ServiceAccounts(), nil)
	})))
	mux.Handle("POST /api/service-accounts", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var body struct {
			Name     string `json:"name"`
			RootRole string `json:"root_role"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		s, err := a.authz.CreateServiceAccount(r.Context(), body.Name, body.RootRole)
		reply(w, s, err)
	})))
	mux.Handle("PUT /api/service-accounts/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: service account id", store.ErrInvalid))
			return
		}
		var body auth.ServiceAccountUpdate
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		s, err := a.authz.UpdateServiceAccount(r.Context(), id, body)
		if err == nil && body.RootRole != nil {
			a.store.Broker.Kick()
		}
		reply(w, s, err)
	})))
	mux.Handle("DELETE /api/service-accounts/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: service account id", store.ErrInvalid))
			return
		}
		var revoked auth.RevokedKeys
		err = a.authz.DeleteServiceAccount(r.Context(), id, func(tx *sql.Tx) (err error) {
			revoked, err = a.auth.RevokeServiceAccountKeysTx(r.Context(), tx, id)
			return err
		})
		if err == nil {
			a.auth.Forget(revoked)
			a.store.Broker.Kick()
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))
	mux.Handle("POST /api/service-accounts/{id}/keys", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("%w: service account id", store.ErrInvalid))
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		k, token, err := a.auth.CreateKey(r.Context(), body.Name, auth.KeyAdmin, "", nil, id)
		reply(w, struct {
			Key   auth.APIKey `json:"key"`
			Token string      `json:"token"`
		}{k, token}, err)
	})))
	mux.Handle("GET /api/admin/login-history", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		reply(w, a.authz.LoginEvents(limit), nil)
	})))

	mux.Handle("GET /api/auth/methods", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"oidc": a.cfg.OIDIssuer != ""}, nil)
	}))
	mux.Handle("GET /api/auth/oidc/start", http.HandlerFunc(a.oidcStart))
	mux.Handle("GET /api/auth/oidc/callback", http.HandlerFunc(a.oidcCallback))
}

func setRetryAfter(w http.ResponseWriter, err error) {
	if throttled := new(auth.ThrottledError); errors.As(err, &throttled) {
		w.Header().Set("Retry-After", strconv.Itoa(int(throttled.RetryAfter/time.Second)+1))
	}
}

func overHTTPS(r *http.Request) bool {
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(proto), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode,
		MaxAge:  int((12 * time.Hour) / time.Second),
		Expires: time.Now().Add(12 * time.Hour),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0)})
}

func randomCookieValue() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (a *App) oidcProvider(ctx context.Context) (*oidc.Provider, error) {
	if a.cfg.OIDIssuer == "" {
		return nil, fmt.Errorf("%w: OIDC is not configured", store.ErrInvalid)
	}
	return oidc.NewProvider(ctx, a.cfg.OIDIssuer)
}

func (a *App) oidcConfig(provider *oidc.Provider) oauth2.Config {
	return oauth2.Config{
		ClientID:     a.cfg.OIDCClientID,
		ClientSecret: a.cfg.OIDCClientSecret,
		RedirectURL:  a.cfg.OIDCRedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
}

func (a *App) oidcStart(w http.ResponseWriter, r *http.Request) {
	provider, err := a.oidcProvider(r.Context())
	if err != nil {
		reply(w, nil, err)
		return
	}
	state, err := randomCookieValue()
	if err != nil {
		reply(w, nil, err)
		return
	}
	nonce, err := randomCookieValue()
	if err != nil {
		reply(w, nil, err)
		return
	}
	verifier, err := randomCookieValue()
	if err != nil {
		reply(w, nil, err)
		return
	}
	cfg := a.oidcConfig(provider)
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_state", Value: state, Path: "/", HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_nonce", Value: nonce, Path: "/", HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_pkce", Value: verifier, Path: "/", HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	url := cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("nonce", nonce))
	http.Redirect(w, r, url, http.StatusFound)
}

func (a *App) oidcCallback(w http.ResponseWriter, r *http.Request) {
	stateCookie, err := r.Cookie("bullship_oidc_state")
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: missing OIDC state", store.ErrInvalid))
		return
	}
	nonceCookie, err := r.Cookie("bullship_oidc_nonce")
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: missing OIDC nonce", store.ErrInvalid))
		return
	}
	pkceCookie, err := r.Cookie("bullship_oidc_pkce")
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: missing OIDC PKCE verifier", store.ErrInvalid))
		return
	}
	if r.URL.Query().Get("state") == "" || r.URL.Query().Get("state") != stateCookie.Value {
		a.authz.RecordOIDCLogin(r.Context(), "", nil, false, "state mismatch", clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
		reply(w, nil, fmt.Errorf("%w: OIDC state mismatch", store.ErrInvalid))
		return
	}
	if r.URL.Query().Get("error") != "" {
		a.authz.RecordOIDCLogin(r.Context(), "", nil, false, r.URL.Query().Get("error"), clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
		reply(w, nil, fmt.Errorf("%w: OIDC provider error", store.ErrInvalid))
		return
	}
	provider, err := a.oidcProvider(r.Context())
	if err != nil {
		reply(w, nil, err)
		return
	}
	cfg := a.oidcConfig(provider)
	token, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(pkceCookie.Value))
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: OIDC code exchange failed", auth.ErrUnauthorized))
		return
	}
	rawID, ok := token.Extra("id_token").(string)
	if !ok {
		reply(w, nil, fmt.Errorf("%w: missing OIDC ID token", store.ErrInvalid))
		return
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: a.cfg.OIDCClientID}).Verify(r.Context(), rawID)
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: invalid OIDC ID token", auth.ErrUnauthorized))
		return
	}
	if idToken.Nonce != nonceCookie.Value {
		reply(w, nil, fmt.Errorf("%w: OIDC nonce mismatch", store.ErrInvalid))
		return
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		reply(w, nil, fmt.Errorf("%w: invalid OIDC claims", store.ErrInvalid))
		return
	}
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)
	emailVerified, _ := claims["email_verified"].(bool)
	if email == "" || !emailVerified {
		a.authz.RecordOIDCLogin(r.Context(), email, nil, false, "email not verified", clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
		reply(w, nil, fmt.Errorf("%w: OIDC email not verified", store.ErrInvalid))
		return
	}
	user, err := a.authz.UpsertOIDCUser(r.Context(), email, name)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if err := a.authz.SyncOIDCGroups(r.Context(), user.ID, auth.GroupsFromClaims(claims, a.cfg.OIDCGroupsClaim)); err != nil {
		reply(w, nil, err)
		return
	}
	session, err := a.authz.CreateSession(r.Context(), user.ID, clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
	if err != nil {
		reply(w, nil, err)
		return
	}
	a.authz.RecordOIDCLogin(r.Context(), user.Email, &user.ID, true, "", clientIP(r, a.cfg.TrustedProxies), r.UserAgent())
	setSessionCookie(w, r, session)
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_state", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_nonce", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "bullship_oidc_pkce", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: overHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusFound)
}
