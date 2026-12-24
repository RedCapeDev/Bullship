package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

type FlagCodeReferences struct {
	Flag    string               `json:"flag"`
	Covered bool                 `json:"covered"`
	Places  int                  `json:"places"`
	Repos   []store.CodeFlagRepo `json:"repos"`
}

type codeUploadResult struct {
	store.CodeCounts
	Skipped int `json:"skipped"`
}

type codeAccess struct {
	app       *App
	r         *http.Request
	principal auth.Principal
	projects  map[string]bool
}

func (a *App) codeAccess(r *http.Request) *codeAccess {
	p, _ := auth.PrincipalFrom(r.Context())
	return &codeAccess{app: a, r: r, principal: p, projects: map[string]bool{}}
}

func (c *codeAccess) visible(flag string) bool {
	project, ok := c.app.store.FlagProject(flag)
	return ok && c.app.authz.CanSeeProject(c.principal, project)
}

func (c *codeAccess) mayUpdate(project string) bool {
	allowed, ok := c.projects[project]
	if !ok {
		allowed = c.app.authz.CanSeeProject(c.principal, project) && c.app.authorize(c.r, auth.PermFlagUpdate, project, "") == nil
		c.projects[project] = allowed
	}
	return allowed
}

func (c *codeAccess) writable(flag string) bool {
	project, ok := c.app.store.FlagProject(flag)
	return ok && c.mayUpdate(project)
}

func (c *codeAccess) requireWriter() error {
	for _, project := range c.app.store.Projects() {
		if c.mayUpdate(project.Key) {
			return nil
		}
	}
	return fmt.Errorf("%w: permission %s", auth.ErrForbidden, auth.PermFlagUpdate)
}

func decodeCodeUpload(w http.ResponseWriter, r *http.Request) (store.CodeUpload, error) {
	var upload store.CodeUpload
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(30 * time.Second))
	defer rc.SetReadDeadline(time.Time{})
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, store.MaxCodeUploadBytes))
	if err != nil {
		return upload, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	if !utf8.Valid(body) {
		return upload, fmt.Errorf("%w: the body is not valid UTF-8", store.ErrInvalid)
	}
	if err := json.Unmarshal(body, &upload); err != nil {
		return upload, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	if upload.Flags == nil {
		return upload, fmt.Errorf("%w: flags is required", store.ErrInvalid)
	}
	return upload, upload.Validate()
}

func (a *App) putCodeRefs(w http.ResponseWriter, r *http.Request) (codeUploadResult, error) {
	var out codeUploadResult
	repo := r.PathValue("repo")
	access := a.codeAccess(r)
	if err := access.requireWriter(); err != nil {
		return out, err
	}
	if !store.ValidKey(repo) {
		return out, fmt.Errorf("%w: repository name %q", store.ErrInvalid, repo)
	}
	upload, err := decodeCodeUpload(w, r)
	if err != nil {
		return out, err
	}
	err = a.withTx(r.Context(), func(tx *sql.Tx) error {
		out.Skipped = 0
		for flag := range upload.Flags {
			if !access.visible(flag) {
				out.Skipped++
				continue
			}
			if !access.writable(flag) {
				return fmt.Errorf("%w: permission %s is needed for every flag in the upload", auth.ErrForbidden, auth.PermFlagUpdate)
			}
		}
		counts, err := a.store.ReplaceCodeRefsTx(r.Context(), tx, repo, upload, access.writable, a.now())
		out.CodeCounts = counts
		return err
	})
	return out, err
}

func (a *App) flagCodeRefs(ctx context.Context, flag string) (FlagCodeReferences, error) {
	repos, err := a.store.CodeRefs(ctx, flag)
	out := FlagCodeReferences{Flag: flag, Covered: len(repos) > 0, Repos: repos}
	for _, repo := range repos {
		out.Places += len(repo.Places)
	}
	return out, err
}

func (a *App) codeRefRoutes(mux *http.ServeMux) {
	authenticated := a.require()
	mux.Handle("GET /api/code-references", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repos, err := a.store.CodeRepos(r.Context(), a.codeAccess(r).visible)
		reply(w, repos, err)
	})))
	mux.Handle("GET /api/flags/{key}/code-references", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		if !a.codeAccess(r).visible(key) {
			reply(w, nil, fmt.Errorf("%w: flag %s", store.ErrNotFound, key))
			return
		}
		out, err := a.flagCodeRefs(r.Context(), key)
		reply(w, out, err)
	})))
	mux.Handle("PUT /api/code-references/{repo}", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.putCodeRefs(w, r)
		reply(w, out, err)
	})))
	mux.Handle("DELETE /api/code-references/{repo}", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		access := a.codeAccess(r)
		if err := access.requireWriter(); err != nil {
			reply(w, nil, err)
			return
		}
		err := a.withTx(r.Context(), func(tx *sql.Tx) error {
			return a.store.DeleteCodeRepoTx(r.Context(), tx, r.PathValue("repo"), access.visible, access.writable, auth.ErrForbidden)
		})
		reply(w, map[string]bool{"ok": true}, err)
	})))
}
