package server

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

type CRSettings = store.CRSettings
type Change = store.Change
type Approval = store.Approval
type ChangeRequest = store.ChangeRequest

func withCRBypass(ctx context.Context) context.Context {
	return store.WithCRBypass(ctx)
}

func crNext(from, action string, approvals, required int) (string, error) {
	return store.NextCRState(from, action, approvals, required)
}

func (a *App) OnChangeRequest(fn func(ctx context.Context, tx *sql.Tx, cr ChangeRequest)) {
	a.store.AddCRHook(fn)
}

func (a *App) CreateChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error) {
	required := a.store.CRRequired(cr.Project, cr.Env)
	if !required && cr.ScheduledAt == nil {
		return ChangeRequest{}, fmt.Errorf("%w: environment does not require change requests", store.ErrConflict)
	}
	if required && cr.ScheduledAt != nil {
		return ChangeRequest{}, fmt.Errorf("%w: this environment requires approval; schedule the request after it is approved", store.ErrInvalid)
	}
	if cr.ScheduledAt != nil && cr.State != "" {
		return ChangeRequest{}, fmt.Errorf("%w: a request with scheduled_at has no initial state", store.ErrInvalid)
	}
	if cr.State != "" && cr.State != "draft" && cr.State != "in_review" {
		return ChangeRequest{}, fmt.Errorf("%w: invalid initial change request state", store.ErrInvalid)
	}
	if strings.TrimSpace(cr.Title) == "" {
		return ChangeRequest{}, fmt.Errorf("%w: change request title is required", store.ErrInvalid)
	}
	if err := a.validateCRChanges(cr.Project, cr.Env, cr.Changes); err != nil {
		return ChangeRequest{}, err
	}
	principal, _ := auth.PrincipalFrom(ctx)
	cr.AuthorID = principal.UserID
	if cr.State == "" {
		cr.State = "draft"
	}
	cr.Approvals = []Approval{}
	cr.Error = ""
	cr.CreatedAt = a.now().UTC()
	cr.UpdatedAt = cr.CreatedAt
	return a.store.CreateChangeRequest(ctx, tx, cr)
}

func (a *App) checkNewChanges(env string, changes, stored []Change) error {
	for _, change := range changes {
		if change.Payload == nil {
			continue
		}
		var requested []eval.Rule
		for _, old := range stored {
			if old.Flag == change.Flag && old.Payload != nil {
				requested = old.Payload.Rules
			}
		}
		if err := a.checkNewState(env, change.Flag, *change.Payload, slices.Clone(requested)...); err != nil {
			return fmt.Errorf("%w (flag %s)", err, change.Flag)
		}
	}
	return nil
}

func (a *App) validateCRChanges(project, env string, changes []Change) error {
	if len(changes) == 0 || len(changes) > 100 {
		return fmt.Errorf("%w: change request must contain 1 to 100 changes", store.ErrInvalid)
	}
	seen := make(map[string]bool, len(changes))
	for i := range changes {
		change := &changes[i]
		if !store.ValidKey(change.Flag) {
			return fmt.Errorf("%w: invalid flag key %q", store.ErrInvalid, change.Flag)
		}
		if seen[change.Flag] {
			return fmt.Errorf("%w: duplicate flag %s", store.ErrInvalid, change.Flag)
		}
		seen[change.Flag] = true
		flagProject, ok := a.store.FlagProject(change.Flag)
		if !ok {
			return fmt.Errorf("%w: flag %s", store.ErrNotFound, change.Flag)
		}
		if flagProject != project {
			return fmt.Errorf("%w: flag %s does not belong to project %s", store.ErrInvalid, change.Flag, project)
		}
		switch change.Op {
		case "set_state":
			if change.Payload == nil {
				return fmt.Errorf("%w: set_state requires a payload", store.ErrInvalid)
			}
			if err := a.store.ValidateState(project, *change.Payload); err != nil {
				return err
			}
		case "clear_state":
			if change.Payload != nil {
				return fmt.Errorf("%w: clear_state does not accept a payload", store.ErrInvalid)
			}
		default:
			return fmt.Errorf("%w: unsupported change operation %q", store.ErrInvalid, change.Op)
		}
	}
	return nil
}

func (a *App) changeRequestRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/projects/{project}/environments/{env}/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project, env := r.PathValue("project"), r.PathValue("env")
		if err := a.requireVisible(r, project); err != nil {
			reply(w, nil, err)
			return
		}
		if !a.store.HasProject(project) || !a.store.HasEnv(env) {
			reply(w, nil, fmt.Errorf("%w: project or environment", store.ErrNotFound))
			return
		}
		reply(w, a.store.CRSettings(project, env), nil)
	})))
	mux.Handle("PUT /api/projects/{project}/environments/{env}/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project, env := r.PathValue("project"), r.PathValue("env")
		if err := a.authorize(r, auth.PermProjectManage, project, env); err != nil {
			reply(w, nil, err)
			return
		}
		var setting store.CRSettings
		if err := decode(w, r, &setting); err != nil {
			reply(w, nil, err)
			return
		}
		setting.Project, setting.Env = project, env
		if err := a.store.PutCRSettings(r.Context(), setting); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, a.store.CRSettings(project, env), nil)
	})))

	mux.Handle("GET /api/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project, env, state := r.URL.Query().Get("project"), r.URL.Query().Get("env"), r.URL.Query().Get("state")
		if project != "" {
			if !a.store.HasProject(project) {
				reply(w, nil, fmt.Errorf("%w: project %s", store.ErrNotFound, project))
				return
			}
			if err := a.requireVisible(r, project); err != nil {
				reply(w, nil, err)
				return
			}
		}
		requests, err := a.store.ChangeRequests(project, env, state)
		if err != nil {
			reply(w, nil, err)
			return
		}
		principal, _ := auth.PrincipalFrom(r.Context())
		visible := requests[:0]
		for _, cr := range requests {
			if a.authz.CanSeeProject(principal, cr.Project) {
				visible = append(visible, cr)
			}
		}
		reply(w, visible, nil)
	})))
	mux.Handle("POST /api/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cr store.ChangeRequest
		if err := decode(w, r, &cr); err != nil {
			reply(w, nil, err)
			return
		}
		if !a.store.HasProject(cr.Project) || !a.store.HasEnv(cr.Env) {
			reply(w, nil, fmt.Errorf("%w: project or environment", store.ErrNotFound))
			return
		}
		if err := a.authorize(r, auth.PermStateWrite, cr.Project, cr.Env); err != nil {
			reply(w, nil, err)
			return
		}
		var created store.ChangeRequest
		err := a.withTx(r.Context(), func(tx *sql.Tx) error {
			var err error
			if created, err = a.CreateChangeRequest(r.Context(), tx, cr); err != nil {
				return err
			}
			return a.checkNewChanges(cr.Env, cr.Changes, nil)
		})
		reply(w, created, err)
	})))
	mux.Handle("GET /api/change-requests/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cr, err := a.getVisibleChangeRequest(r, r.PathValue("id"))
		reply(w, cr, err)
	})))
	mux.Handle("PUT /api/change-requests/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cr, err := a.getVisibleChangeRequest(r, r.PathValue("id"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		if !a.isCRAuthor(r, cr) {
			reply(w, nil, auth.ErrForbidden)
			return
		}
		var body struct {
			Title   string         `json:"title"`
			Changes []store.Change `json:"changes"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		if strings.TrimSpace(body.Title) == "" {
			reply(w, nil, fmt.Errorf("%w: change request title is required", store.ErrInvalid))
			return
		}
		if err := cmp.Or(a.validateCRChanges(cr.Project, cr.Env, body.Changes), a.checkNewChanges(cr.Env, body.Changes, cr.Changes)); err != nil {
			reply(w, nil, err)
			return
		}
		ctx := r.Context()
		if principal, ok := auth.PrincipalFrom(ctx); ok {
			ctx = store.WithCRActor(ctx, store.CRActor{Kind: principal.Kind, UserID: principal.UserID})
		}
		updated, err := a.store.UpdateChangeRequest(ctx, cr.ID, body.Title, body.Changes)
		reply(w, updated, err)
	})))
	mux.Handle("POST /api/change-requests/{id}/{action}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cr, err := a.getVisibleChangeRequest(r, r.PathValue("id"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		action := r.PathValue("action")
		if _, err := crNext(cr.State, action, len(cr.Approvals), a.store.CRSettings(cr.Project, cr.Env).RequiredApprovals); err != nil {
			reply(w, nil, err)
			return
		}
		if err := a.authorizeCRAction(r, cr, action); err != nil {
			reply(w, nil, err)
			return
		}
		ctx := r.Context()
		if principal, ok := auth.PrincipalFrom(ctx); ok {
			ctx = store.WithCRActor(ctx, store.CRActor{Kind: principal.Kind, UserID: principal.UserID})
		}
		var in store.CRInput
		if action == "schedule" || action == "approve" {
			var body struct {
				ScheduledAt time.Time `json:"scheduled_at"`
				Revision    string    `json:"revision"`
			}
			if err := decode(w, r, &body); err != nil {
				reply(w, nil, err)
				return
			}
			in = store.CRInput{ScheduledAt: &body.ScheduledAt, Revision: body.Revision}
		}
		updated, err := a.store.CRAction(ctx, cr.ID, action, in)
		reply(w, updated, err)
	})))
}

func (a *App) getVisibleChangeRequest(r *http.Request, rawID string) (store.ChangeRequest, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		return store.ChangeRequest{}, fmt.Errorf("%w: invalid change request id", store.ErrInvalid)
	}
	cr, err := a.store.GetChangeRequest(id)
	if err != nil {
		return store.ChangeRequest{}, err
	}
	if err := a.requireVisible(r, cr.Project); err != nil {
		return store.ChangeRequest{}, err
	}
	return cr, nil
}

func (a *App) isCRAuthor(r *http.Request, cr store.ChangeRequest) bool {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return false
	}
	if principal.Kind == "user" {
		return principal.UserID != 0 && principal.UserID == cr.AuthorID
	}
	return cr.AuthorID == 0 && a.authorize(r, auth.PermStateWrite, cr.Project, cr.Env) == nil
}

func (a *App) authorizeCRAction(r *http.Request, cr store.ChangeRequest, action string) error {
	switch action {
	case "submit":
		if !a.isCRAuthor(r, cr) {
			return auth.ErrForbidden
		}
	case "approve":
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok || principal.Kind != "user" || principal.UserID == 0 || principal.UserID == cr.AuthorID {
			return auth.ErrForbidden
		}
		for _, approval := range cr.Approvals {
			if approval.UserID == principal.UserID {
				return fmt.Errorf("%w: user has already approved this request", store.ErrConflict)
			}
		}
		return a.authorize(r, auth.PermChangeRequestApprove, cr.Project, cr.Env)
	case "reject":
		return a.authorize(r, auth.PermChangeRequestApprove, cr.Project, cr.Env)
	case "cancel":
		if a.isCRAuthor(r, cr) {
			return nil
		}
		if cr.State == "scheduled" && len(cr.Approvals) == 0 && a.authorize(r, auth.PermStateWrite, cr.Project, cr.Env) == nil {
			return nil
		}
		return a.authorize(r, auth.PermChangeRequestApprove, cr.Project, cr.Env)
	case "apply", "schedule":
		return a.authorize(r, auth.PermStateWrite, cr.Project, cr.Env)
	case "edit":
		if !a.isCRAuthor(r, cr) {
			return auth.ErrForbidden
		}
	default:
		return fmt.Errorf("%w: unsupported change request action %q", store.ErrInvalid, action)
	}
	return nil
}
