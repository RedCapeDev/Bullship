package server

import (
	"fmt"
	"net/http"

	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) segmentRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/segments", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.store.Segments(), nil)
	})))
	mux.Handle("PUT /api/segments/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d store.SegmentDef
		if err := decode(w, r, &d); err != nil {
			reply(w, nil, err)
			return
		}
		d.Key = r.PathValue("key")
		if err := a.store.PutSegment(r.Context(), d); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})))
	mux.Handle("DELETE /api/segments/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.store.DeleteSegment(r.Context(), r.PathValue("key")))
	})))
	mux.Handle("GET /api/segments/{key}/usage", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		if !store.ValidKey(key) {
			reply(w, nil, fmt.Errorf("%w: segment key %q", store.ErrInvalid, key))
			return
		}
		reply(w, a.store.SegmentUsage(key), nil)
	})))
}
