package server

import (
	"fmt"
	"net/http"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) segmentRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/segments", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		all := a.store.Segments()
		visible := make([]store.SegmentDef, 0, len(all))
		for _, segment := range all {
			if segment.Project == "" || a.authz.CanSeeProject(p, segment.Project) {
				visible = append(visible, segment)
			}
		}
		reply(w, visible, nil)
	})))
	mux.Handle("PUT /api/segments/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d store.SegmentDef
		if err := decode(w, r, &d); err != nil {
			reply(w, nil, err)
			return
		}
		d.Key = r.PathValue("key")
		exists := false
		for _, existing := range a.store.Segments() {
			if existing.Key == d.Key {
				exists = true
				if err := a.authorize(r, auth.PermSegmentManage, existing.Project, ""); err != nil {
					reply(w, nil, err)
					return
				}
				if existing.Project != d.Project {
					if err := a.authorize(r, auth.PermSegmentManage, d.Project, ""); err != nil {
						reply(w, nil, err)
						return
					}
				}
				break
			}
		}
		if !exists {
			if err := a.authorize(r, auth.PermSegmentManage, d.Project, ""); err != nil {
				reply(w, nil, err)
				return
			}
		}
		if err := a.store.PutSegment(r.Context(), d); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})))
	mux.Handle("DELETE /api/segments/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, segment := range a.store.Segments() {
			if segment.Key == r.PathValue("key") {
				if err := a.authorize(r, auth.PermSegmentManage, segment.Project, ""); err != nil {
					reply(w, nil, err)
					return
				}
				break
			}
		}
		reply(w, map[string]bool{"ok": true}, a.store.DeleteSegment(r.Context(), r.PathValue("key")))
	})))
	mux.Handle("GET /api/segments/{key}/usage", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		if !store.ValidKey(key) {
			reply(w, nil, fmt.Errorf("%w: segment key %q", store.ErrInvalid, key))
			return
		}
		for _, segment := range a.store.Segments() {
			if segment.Key == key {
				if segment.Project != "" {
					if err := a.requireVisible(r, segment.Project); err != nil {
						reply(w, nil, err)
						return
					}
				}
				break
			}
		}
		p, _ := auth.PrincipalFrom(r.Context())
		visible := []store.SegmentUse{}
		for _, use := range a.store.SegmentUsage(key) {
			if project, ok := a.store.FlagProject(use.Flag); ok && a.authz.CanSeeProject(p, project) {
				visible = append(visible, use)
			}
		}
		reply(w, visible, nil)
	})))
}
