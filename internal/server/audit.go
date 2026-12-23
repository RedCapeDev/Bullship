package server

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) auditRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/events", a.require()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermAuditRead, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		query := r.URL.Query()
		limit, err := parseAuditInt(query.Get("limit"), "limit")
		if err != nil {
			reply(w, nil, err)
			return
		}
		before, err := parseAuditInt64(query.Get("before"), "before")
		if err != nil {
			reply(w, nil, err)
			return
		}
		events, err := a.store.EventsContext(r.Context(), store.EventQuery{
			Limit: limit, Before: before, Type: query.Get("type"), Target: query.Get("target"),
		})
		reply(w, events, err)
	})))
}

func parseAuditInt(value, name string) (int, error) {
	if value == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s %q is invalid", store.ErrInvalid, name, value)
	}
	return n, nil
}

func parseAuditInt64(value, name string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s %q is invalid", store.ErrInvalid, name, value)
	}
	return n, nil
}
