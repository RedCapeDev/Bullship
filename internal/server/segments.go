package server

import (
	"database/sql"
	"fmt"
	"net/http"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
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
		var body struct {
			store.SegmentDef
			Move *bool `json:"move"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		d := body.SegmentDef
		d.Key = r.PathValue("key")
		project, exists := a.store.SegmentProject(d.Key)
		if exists {
			if err := a.authorize(r, auth.PermSegmentManage, project, ""); err != nil {
				reply(w, nil, err)
				return
			}
		}
		if !exists || project != d.Project {
			if err := a.authorize(r, auth.PermSegmentManage, d.Project, ""); err != nil {
				reply(w, nil, err)
				return
			}
		}
		if exists && project != d.Project && body.Move != nil && !*body.Move {
			reply(w, nil, fmt.Errorf("%w: segment %s is not in project %s", store.ErrConflict, d.Key, d.Project))
			return
		}
		err := a.segmentTx(r, d.Key, project, exists, func(tx *sql.Tx) error {
			return a.store.PutSegmentTx(r.Context(), tx, d)
		})
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})))
	mux.Handle("DELETE /api/segments/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		project, exists := a.store.SegmentProject(key)
		if exists {
			if err := a.authorize(r, auth.PermSegmentManage, project, ""); err != nil {
				reply(w, nil, err)
				return
			}
		}
		err := a.segmentTx(r, key, project, exists, func(tx *sql.Tx) error {
			return a.store.DeleteSegmentTx(r.Context(), tx, key)
		})
		reply(w, map[string]bool{"ok": true}, err)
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

func (a *App) segmentTx(r *http.Request, key, project string, exists bool, write func(*sql.Tx) error) error {
	return a.withTx(r.Context(), func(tx *sql.Tx) error {
		if current, ok := a.store.SegmentProject(key); ok != exists || current != project {
			return fmt.Errorf("%w: segment %s was created, moved or deleted at the same time", store.ErrConflict, key)
		}
		return write(tx)
	})
}
