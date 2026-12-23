package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type Change struct {
	Op          string `json:"op"`
	Flag        string `json:"flag"`
	Payload     *State `json:"payload,omitempty"`
	BaseVersion int64  `json:"base_version"`
}

type Approval struct {
	UserID int64     `json:"user_id"`
	At     time.Time `json:"at"`
}

type ChangeRequest struct {
	ID          int64      `json:"id"`
	Project     string     `json:"project"`
	Env         string     `json:"env"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	AuthorID    int64      `json:"author_id"`
	Changes     []Change   `json:"changes"`
	Approvals   []Approval `json:"approvals"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type CRActor struct {
	Kind   string
	UserID int64
}

type crActorKey struct{}

func NextCRState(from, action string, approvals, required int) (string, error) {
	states := map[string]bool{
		"draft": true, "in_review": true, "approved": true, "scheduled": true,
		"applied": true, "rejected": true, "cancelled": true, "conflict": true, "failed": true,
	}
	actions := map[string]bool{"submit": true, "approve": true, "reject": true, "cancel": true, "apply": true, "schedule": true, "run": true, "edit": true}
	if !states[from] || !actions[action] {
		return "", fmt.Errorf("%w: unknown change request state or action", ErrInvalid)
	}
	transitions := map[[2]string]string{
		{"draft", "submit"}: "in_review", {"draft", "cancel"}: "cancelled", {"draft", "edit"}: "draft",
		{"in_review", "approve"}: "in_review", {"in_review", "reject"}: "rejected", {"in_review", "cancel"}: "cancelled", {"in_review", "edit"}: "in_review",
		{"approved", "reject"}: "rejected", {"approved", "cancel"}: "cancelled", {"approved", "apply"}: "applied",
		{"approved", "schedule"}: "scheduled", {"approved", "edit"}: "in_review",
		{"scheduled", "reject"}: "rejected", {"scheduled", "cancel"}: "cancelled", {"scheduled", "run"}: "applied",
	}
	next, ok := transitions[[2]string{from, action}]
	if !ok {
		return "", fmt.Errorf("%w: cannot %s a %s change request", ErrConflict, action, from)
	}
	if action == "approve" && from == "in_review" && approvals >= required {
		next = "approved"
	}
	return next, nil
}

func WithCRActor(ctx context.Context, actor CRActor) context.Context {
	return context.WithValue(ctx, crActorKey{}, actor)
}

func (s *Store) GetChangeRequest(id int64) (ChangeRequest, error) {
	return scanChangeRequest(s.db.QueryRow(`SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at
		FROM change_requests WHERE id=?`, id))
}

func (s *Store) ChangeRequests(project, env, state string) ([]ChangeRequest, error) {
	rows, err := s.db.Query(`SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at
		FROM change_requests
		WHERE (?='' OR project=?) AND (?='' OR env=?) AND (?='' OR state=?)
		ORDER BY id DESC`, project, project, env, env, state, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	requests := []ChangeRequest{}
	for rows.Next() {
		cr, err := scanChangeRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, cr)
	}
	return requests, rows.Err()
}

type rowScanner interface {
	Scan(...any) error
}

func scanChangeRequest(row rowScanner) (ChangeRequest, error) {
	var cr ChangeRequest
	var changes, approvals, created, updated string
	var scheduled sql.NullString
	if err := row.Scan(&cr.ID, &cr.Project, &cr.Env, &cr.Title, &cr.State, &cr.AuthorID,
		&changes, &approvals, &scheduled, &cr.Error, &created, &updated); err != nil {
		if err == sql.ErrNoRows {
			return ChangeRequest{}, fmt.Errorf("%w: change request", ErrNotFound)
		}
		return ChangeRequest{}, err
	}
	if err := json.Unmarshal([]byte(changes), &cr.Changes); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d changes: %w", cr.ID, err)
	}
	if err := json.Unmarshal([]byte(approvals), &cr.Approvals); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d approvals: %w", cr.ID, err)
	}
	if cr.Changes == nil {
		cr.Changes = []Change{}
	}
	if cr.Approvals == nil {
		cr.Approvals = []Approval{}
	}
	var err error
	if scheduled.Valid {
		t, parseErr := time.Parse(time.RFC3339Nano, scheduled.String)
		if parseErr != nil {
			return ChangeRequest{}, fmt.Errorf("decode change request %d scheduled_at: %w", cr.ID, parseErr)
		}
		cr.ScheduledAt = &t
	}
	if cr.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d created_at: %w", cr.ID, err)
	}
	if cr.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d updated_at: %w", cr.ID, err)
	}
	return cr, nil
}

func (s *Store) insertChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error) {
	changes, err := json.Marshal(cr.Changes)
	if err != nil {
		return ChangeRequest{}, err
	}
	approvals, err := json.Marshal(cr.Approvals)
	if err != nil {
		return ChangeRequest{}, err
	}
	at := cr.CreatedAt.UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `INSERT INTO change_requests(project,env,title,state,author_id,changes,approvals,error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,'',?,?)`, cr.Project, cr.Env, cr.Title, cr.State, cr.AuthorID, string(changes), string(approvals), at, at)
	if err != nil {
		return ChangeRequest{}, err
	}
	cr.ID, err = result.LastInsertId()
	return cr, err
}

func (s *Store) CreateChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error) {
	if !s.CRRequired(cr.Project, cr.Env) {
		return ChangeRequest{}, fmt.Errorf("%w: environment does not require change requests", ErrConflict)
	}
	for i := range cr.Changes {
		var version int64
		err := tx.QueryRowContext(ctx, `SELECT version FROM flag_env WHERE flag_key=? AND env_key=?`, cr.Changes[i].Flag, cr.Env).Scan(&version)
		if err != nil && err != sql.ErrNoRows {
			return ChangeRequest{}, err
		}
		cr.Changes[i].BaseVersion = version
	}
	if cr.CreatedAt.IsZero() {
		cr.CreatedAt = s.crNow().UTC()
	}
	cr.UpdatedAt = cr.CreatedAt
	created, err := s.insertChangeRequest(ctx, tx, cr)
	if err != nil {
		return ChangeRequest{}, err
	}
	data, err := crEventData(created)
	if err != nil {
		return ChangeRequest{}, err
	}
	if err := recordEvent(ctx, tx, Event{Type: "cr.created", Project: created.Project, Env: created.Env, Data: data}); err != nil {
		return ChangeRequest{}, err
	}
	return created, nil
}

func (s *Store) UpdateChangeRequest(ctx context.Context, id int64, title string, changes []Change) (ChangeRequest, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var updated ChangeRequest
	err := s.tx(ctx, func(tx *sql.Tx) error {
		cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at
			FROM change_requests WHERE id=?`, id))
		if err != nil {
			return err
		}
		actor, _ := ctx.Value(crActorKey{}).(CRActor)
		if !crAuthor(actor, cr.AuthorID) {
			return fmt.Errorf("%w: only the author can edit a change request", ErrConflict)
		}
		state, err := NextCRState(cr.State, "edit", len(cr.Approvals), s.CRSettings(cr.Project, cr.Env).RequiredApprovals)
		if err != nil {
			return err
		}
		for i := range changes {
			var version int64
			err := tx.QueryRowContext(ctx, `SELECT version FROM flag_env WHERE flag_key=? AND env_key=?`, changes[i].Flag, cr.Env).Scan(&version)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			changes[i].BaseVersion = version
		}
		encodedChanges, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		before, err := json.Marshal(cr)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if s.crNow != nil {
			now = s.crNow().UTC()
		}
		encodedApprovals := []byte("[]")
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET title=?,state=?,changes=?,approvals=?,error='',updated_at=? WHERE id=?`,
			title, state, string(encodedChanges), string(encodedApprovals), now.Format(time.RFC3339Nano), id); err != nil {
			return err
		}
		updated = cr
		updated.Title, updated.State, updated.Changes, updated.Approvals = title, state, changes, []Approval{}
		updated.Error, updated.UpdatedAt = "", now
		data, err := crEventData(updated)
		if err != nil {
			return err
		}
		return recordEvent(ctx, tx, Event{Type: "cr.updated", Project: cr.Project, Env: cr.Env, Before: before, Data: data})
	})
	return updated, err
}

func (s *Store) CRAction(ctx context.Context, id int64, action string, at *time.Time) (ChangeRequest, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var updated ChangeRequest
	err := s.tx(ctx, func(tx *sql.Tx) error {
		cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at
			FROM change_requests WHERE id=?`, id))
		if err != nil {
			return err
		}
		if action == "apply" || action == "schedule" || action == "run" || action == "edit" {
			return fmt.Errorf("%w: unsupported change request action %s", ErrInvalid, action)
		}
		actor, _ := ctx.Value(crActorKey{}).(CRActor)
		approvals := len(cr.Approvals)
		if action == "approve" {
			if actor.Kind != "user" || actor.UserID == 0 || actor.UserID == cr.AuthorID {
				return fmt.Errorf("%w: only a different user can approve a change request", ErrConflict)
			}
			for _, approval := range cr.Approvals {
				if approval.UserID == actor.UserID {
					return fmt.Errorf("%w: user has already approved this request", ErrConflict)
				}
			}
			approvals++
		} else if action == "submit" && !crAuthor(actor, cr.AuthorID) {
			return fmt.Errorf("%w: only the author can submit a change request", ErrConflict)
		}
		next, err := NextCRState(cr.State, action, approvals, s.CRSettings(cr.Project, cr.Env).RequiredApprovals)
		if err != nil {
			return err
		}
		if action == "approve" {
			when := time.Now().UTC()
			if at != nil {
				when = at.UTC()
			} else if s.crNow != nil {
				when = s.crNow().UTC()
			}
			cr.Approvals = append(cr.Approvals, Approval{UserID: actor.UserID, At: when})
		}
		now := time.Now().UTC()
		if s.crNow != nil {
			now = s.crNow().UTC()
		}
		encodedApprovals, err := json.Marshal(cr.Approvals)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET state=?,approvals=?,updated_at=? WHERE id=?`,
			next, string(encodedApprovals), now.Format(time.RFC3339Nano), id); err != nil {
			return err
		}
		updated = cr
		updated.State, updated.UpdatedAt = next, now
		data, err := crEventData(updated)
		if err != nil {
			return err
		}
		eventType := map[string]string{
			"submit": "cr.submitted", "approve": "cr.approved",
			"reject": "cr.rejected", "cancel": "cr.cancelled",
		}[action]
		if err := recordEvent(ctx, tx, Event{Type: eventType, Project: cr.Project, Env: cr.Env, Data: data}); err != nil {
			return err
		}
		if next == "rejected" || next == "cancelled" {
			s.notifyCR(ctx, tx, updated)
		}
		return nil
	})
	return updated, err
}

func crAuthor(actor CRActor, authorID int64) bool {
	if actor.Kind == "user" {
		return actor.UserID != 0 && actor.UserID == authorID
	}
	return authorID == 0
}

func crEventData(cr ChangeRequest) (json.RawMessage, error) {
	data, err := json.Marshal(struct {
		ID        int64      `json:"id"`
		Title     string     `json:"title"`
		Approvals []Approval `json:"approvals"`
	}{cr.ID, cr.Title, cr.Approvals})
	return data, err
}

func (s *Store) SetCRClock(now func() time.Time) {
	s.crNow = now
}

func (s *Store) AddCRHook(fn func(context.Context, *sql.Tx, ChangeRequest)) {
	if fn != nil {
		s.crHooks = append(s.crHooks, fn)
	}
}

func (s *Store) notifyCR(ctx context.Context, tx *sql.Tx, cr ChangeRequest) {
	for _, fn := range s.crHooks {
		fn(ctx, tx, cr)
	}
}
