package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

var exportBatch = 500

func (a *App) auditRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/events", a.require()(http.HandlerFunc(a.listAuditEvents)))
	mux.Handle("GET /api/events/export", a.require()(http.HandlerFunc(a.exportAuditEvents)))
}

func (a *App) listAuditEvents(w http.ResponseWriter, r *http.Request) {
	if err := a.authorize(r, auth.PermAuditRead, "", ""); err != nil {
		reply(w, nil, err)
		return
	}
	query, err := parseAuditQuery(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	events, err := a.store.EventsContext(r.Context(), query)
	reply(w, events, err)
}

func (a *App) exportAuditEvents(w http.ResponseWriter, r *http.Request) {
	if err := a.authorize(r, auth.PermAuditRead, "", ""); err != nil {
		reply(w, nil, err)
		return
	}
	query, err := parseAuditQuery(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	query.Limit = 500
	after := int64(0)
	page, err := a.store.EventsAfter(r.Context(), query, after, exportBatch)
	if err != nil {
		reply(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="bullship-audit.ndjson"`)
	encoder := json.NewEncoder(w)
	for {
		for _, event := range page {
			if err := encoder.Encode(event); err != nil {
				slog.Warn("audit export stopped while writing", "err", err)
				return
			}
		}
		if len(page) < exportBatch {
			return
		}
		after = page[len(page)-1].ID
		if err := http.NewResponseController(w).Flush(); err != nil {
			slog.Warn("audit export flush failed", "err", err)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		page, err = a.store.EventsAfter(r.Context(), query, after, exportBatch)
		if err != nil {
			slog.Error("audit export query failed", "err", err)
			return
		}
	}
}

func parseAuditQuery(r *http.Request) (store.EventQuery, error) {
	values := r.URL.Query()
	limit, err := parseAuditInt(values.Get("limit"), "limit")
	if err != nil {
		return store.EventQuery{}, err
	}
	if values.Has("limit") && limit == 0 {
		return store.EventQuery{}, fmt.Errorf("%w: limit must be greater than zero", store.ErrInvalid)
	}
	cursorValue := values.Get("cursor")
	if cursorValue == "" {
		cursorValue = values.Get("before")
	}
	cursor, err := parseAuditInt64(cursorValue, "cursor")
	if err != nil {
		return store.EventQuery{}, err
	}
	from, err := parseAuditTime(values.Get("from"), "from")
	if err != nil {
		return store.EventQuery{}, err
	}
	to, err := parseAuditTime(values.Get("to"), "to")
	if err != nil {
		return store.EventQuery{}, err
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return store.EventQuery{}, fmt.Errorf("%w: from must not be after to", store.ErrInvalid)
	}
	return store.EventQuery{
		Limit: limit, Before: cursor, Cursor: cursor, Type: values.Get("type"), Target: values.Get("target"),
		Project: values.Get("project"), Env: values.Get("env"), Flag: values.Get("flag"),
		Actor: values.Get("actor"), From: from, To: to,
	}, nil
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

func parseAuditTime(value, name string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s %q must be RFC3339", store.ErrInvalid, name, value)
	}
	return at.UTC(), nil
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	remote := r.RemoteAddr
	peer := netip.Addr{}
	if addrPort, err := netip.ParseAddrPort(remote); err == nil {
		peer = addrPort.Addr().Unmap()
	} else if addr, err := netip.ParseAddr(remote); err == nil {
		peer = addr.Unmap()
	}
	if !peer.IsValid() {
		return remote
	}
	if !ipInPrefixes(peer, trusted) {
		return peer.String()
	}
	values := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	var leftmost netip.Addr
	found := false
	for i := len(values) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(strings.TrimSpace(values[i]))
		if err != nil {
			return peer.String()
		}
		addr = addr.Unmap()
		leftmost, found = addr, true
		if !ipInPrefixes(addr, trusted) {
			return addr.String()
		}
	}
	if found {
		return leftmost.String()
	}
	return peer.String()
}

func ipInPrefixes(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
