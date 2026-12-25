package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"
)

type Change struct {
	Op              string `json:"op"`
	Flag            string `json:"flag"`
	Payload         *State `json:"payload,omitempty"`
	BaseVersion     int64  `json:"base_version"`
	ExpectedVersion *int64 `json:"expected_version,omitempty"`
}

type Approval struct {
	UserID int64     `json:"user_id"`
	At     time.Time `json:"at"`
}

type ChangeRequest struct {
	ID          int64             `json:"id"`
	Project     string            `json:"project"`
	Env         string            `json:"env"`
	Title       string            `json:"title"`
	State       string            `json:"state"`
	AuthorID    int64             `json:"author_id"`
	Changes     []Change          `json:"changes"`
	Approvals   []Approval        `json:"approvals"`
	ScheduledAt *time.Time        `json:"scheduled_at,omitempty"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Revision    string            `json:"revision"`
	Segments    map[string]string `json:"-"`
	JobID       int64             `json:"-"`
}

type CRScheduler interface {
	SetWriteLock(sync.Locker)
	Handle(string, func(context.Context, *sql.Tx, string) error)
	Schedule(context.Context, *sql.Tx, string, string, time.Time) (int64, error)
	Cancel(context.Context, *sql.Tx, int64) error
	AfterCommit(*sql.Tx, func())
	RunAfterCommit(*sql.Tx)
	DiscardAfterCommit(*sql.Tx)
	AfterCommitLen(*sql.Tx) int
	TruncateAfterCommit(*sql.Tx, int)
}

type CRInput struct {
	ScheduledAt *time.Time
	Revision    string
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
	return scanChangeRequest(s.db.QueryRow(`SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
		FROM change_requests WHERE id=?`, id))
}

func (s *Store) ChangeRequests(project, env, state string) ([]ChangeRequest, error) {
	rows, err := s.db.Query(`SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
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
	var changes, approvals, created, updated, segments string
	var scheduled sql.NullString
	var jobID sql.NullInt64
	if err := row.Scan(&cr.ID, &cr.Project, &cr.Env, &cr.Title, &cr.State, &cr.AuthorID,
		&changes, &approvals, &scheduled, &cr.Error, &created, &updated, &jobID, &segments); err != nil {
		if err == sql.ErrNoRows {
			return ChangeRequest{}, fmt.Errorf("%w: change request", ErrNotFound)
		}
		return ChangeRequest{}, err
	}
	if jobID.Valid {
		cr.JobID = jobID.Int64
	}
	if err := json.Unmarshal([]byte(changes), &cr.Changes); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d changes: %w", cr.ID, err)
	}
	if err := json.Unmarshal([]byte(approvals), &cr.Approvals); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d approvals: %w", cr.ID, err)
	}
	if err := json.Unmarshal([]byte(segments), &cr.Segments); err != nil {
		return ChangeRequest{}, fmt.Errorf("decode change request %d segments: %w", cr.ID, err)
	}
	cr.Revision = crRevision(cr.Title, []byte(changes), []byte(segments))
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

func crRevision(title string, changes, segments []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s", len(title), title, len(changes), changes)
	h.Write(segments)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func (s *Store) SegmentHashes(changes []Change) (map[string]string, error) {
	hashes := map[string]string{}
	for _, change := range changes {
		if change.Payload == nil {
			continue
		}
		for _, rule := range change.Payload.Rules {
			for _, key := range rule.Segments {
				hash, err := s.segmentHash(key)
				if err != nil {
					return nil, err
				}
				hashes[key] = hash
			}
		}
	}
	return hashes, nil
}

func (s *Store) segmentHash(key string) (string, error) {
	s.mu.RLock()
	d, ok := s.segments[key]
	s.mu.RUnlock()
	if !ok {
		return "", nil
	}
	conditions, err := json.Marshal(d.Conditions)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(conditions)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Store) changedSegment(cr ChangeRequest) (string, error) {
	current, err := s.SegmentHashes(cr.Changes)
	if err != nil {
		return "", err
	}
	keys := make([]string, 0, len(current))
	for key := range current {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if reviewed, ok := cr.Segments[key]; !ok || reviewed != current[key] {
			return key, nil
		}
	}
	return "", nil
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
	cr.Segments, err = s.SegmentHashes(cr.Changes)
	if err != nil {
		return ChangeRequest{}, err
	}
	segments, err := json.Marshal(cr.Segments)
	if err != nil {
		return ChangeRequest{}, err
	}
	at := cr.CreatedAt.UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `INSERT INTO change_requests(project,env,title,state,author_id,changes,approvals,error,created_at,updated_at,segments)
		VALUES(?,?,?,?,?,?,?,'',?,?,?)`, cr.Project, cr.Env, cr.Title, cr.State, cr.AuthorID, string(changes), string(approvals), at, at, string(segments))
	if err != nil {
		return ChangeRequest{}, err
	}
	cr.Revision = crRevision(cr.Title, changes, segments)
	cr.ID, err = result.LastInsertId()
	return cr, err
}

func setBaseVersions(ctx context.Context, tx *sql.Tx, env string, changes []Change) error {
	for i := range changes {
		c := &changes[i]
		var version int64
		err := tx.QueryRowContext(ctx, `SELECT version FROM flag_env WHERE flag_key=? AND env_key=?`, c.Flag, env).Scan(&version)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if c.ExpectedVersion != nil && *c.ExpectedVersion != version {
			return fmt.Errorf("%w: %s in %s has version %d, not %d", ErrConflict, c.Flag, env, version, *c.ExpectedVersion)
		}
		c.BaseVersion, c.ExpectedVersion = version, nil
	}
	return nil
}

func (s *Store) CreateChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error) {
	if err := setBaseVersions(ctx, tx, cr.Env, cr.Changes); err != nil {
		return ChangeRequest{}, err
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
	if created.ScheduledAt == nil {
		return created, nil
	}
	created.State = "scheduled"
	if created.JobID, err = s.scheduleCR(ctx, tx, created.ID, *created.ScheduledAt); err != nil {
		return ChangeRequest{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET state=?,scheduled_at=?,job_id=? WHERE id=?`,
		created.State, created.ScheduledAt.UTC().Format(time.RFC3339Nano), created.JobID, created.ID); err != nil {
		return ChangeRequest{}, err
	}
	return created, recordEvent(ctx, tx, Event{Type: "cr.scheduled", Project: created.Project, Env: created.Env, Data: data})
}

func (s *Store) scheduleCR(ctx context.Context, tx *sql.Tx, id int64, at time.Time) (int64, error) {
	if !at.After(s.crNow()) {
		return 0, fmt.Errorf("%w: scheduled_at must be in the future", ErrInvalid)
	}
	if s.sched == nil {
		return 0, fmt.Errorf("change request scheduler is not configured")
	}
	return s.sched.Schedule(ctx, tx, "cr.apply", strconv.FormatInt(id, 10), at)
}

func (s *Store) UpdateChangeRequest(ctx context.Context, id int64, title string, changes []Change) (ChangeRequest, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var updated ChangeRequest
	err := s.tx(ctx, func(tx *sql.Tx) error {
		cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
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
		if err := setBaseVersions(ctx, tx, cr.Env, changes); err != nil {
			return err
		}
		encodedChanges, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		hashes, err := s.SegmentHashes(changes)
		if err != nil {
			return err
		}
		encodedSegments, err := json.Marshal(hashes)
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
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET title=?,state=?,changes=?,approvals=?,error='',updated_at=?,segments=? WHERE id=?`,
			title, state, string(encodedChanges), string(encodedApprovals), now.Format(time.RFC3339Nano), string(encodedSegments), id); err != nil {
			return err
		}
		updated = cr
		updated.Segments = hashes
		updated.Title, updated.State, updated.Changes, updated.Approvals = title, state, changes, []Approval{}
		updated.Error, updated.UpdatedAt = "", now
		updated.Revision = crRevision(title, encodedChanges, encodedSegments)
		data, err := crEventData(updated)
		if err != nil {
			return err
		}
		return recordEvent(ctx, tx, Event{Type: "cr.updated", Project: cr.Project, Env: cr.Env, Before: before, Data: data})
	})
	return updated, err
}

func (s *Store) CRAction(ctx context.Context, id int64, action string, in CRInput) (ChangeRequest, error) {
	if action == "apply" {
		var updated ChangeRequest
		err := s.WithTx(ctx, func(tx *sql.Tx) error {
			var err error
			updated, err = s.applyCRTx(ctx, tx, id, action)
			return err
		})
		if err != nil {
			return updated, err
		}
		if updated.State != "applied" {
			return updated, fmt.Errorf("%w: %s", ErrConflict, updated.Error)
		}
		return updated, nil
	}
	var updated ChangeRequest
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
			FROM change_requests WHERE id=?`, id))
		if err != nil {
			return err
		}
		if action == "run" || action == "edit" {
			return fmt.Errorf("%w: unsupported change request action %s", ErrInvalid, action)
		}
		actor, _ := ctx.Value(crActorKey{}).(CRActor)
		approvals := len(cr.Approvals)
		if action == "approve" {
			if actor.Kind != "user" || actor.UserID == 0 || actor.UserID == cr.AuthorID {
				return fmt.Errorf("%w: only a different user can approve a change request", ErrConflict)
			}
			if in.Revision == "" {
				return fmt.Errorf("%w: approve needs the revision that was reviewed", ErrInvalid)
			}
			if in.Revision != cr.Revision {
				return fmt.Errorf("%w: the change request was edited after this revision; review it again", ErrConflict)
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
		if action == "approve" || action == "schedule" {
			segment, err := s.changedSegment(cr)
			if err != nil {
				return err
			}
			if segment != "" {
				return fmt.Errorf("%w: segment %s changed after this request was written; the author must edit the request to start a new review", ErrConflict, segment)
			}
		}
		var jobID int64
		var scheduledAt *time.Time
		if action == "schedule" {
			if in.ScheduledAt == nil {
				return fmt.Errorf("%w: scheduled_at is required", ErrInvalid)
			}
			if jobID, err = s.scheduleCR(ctx, tx, id, *in.ScheduledAt); err != nil {
				return err
			}
			scheduledAt = in.ScheduledAt
		}
		if cr.State == "scheduled" && (action == "cancel" || action == "reject") {
			if s.sched == nil || cr.JobID == 0 {
				return fmt.Errorf("scheduled change request has no scheduler job")
			}
			if err := s.sched.Cancel(ctx, tx, cr.JobID); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
		}
		if action == "approve" {
			cr.Approvals = append(cr.Approvals, Approval{UserID: actor.UserID, At: s.crNow().UTC()})
		}
		now := s.crNow().UTC()
		encodedApprovals, err := json.Marshal(cr.Approvals)
		if err != nil {
			return err
		}
		var scheduledValue any
		if scheduledAt != nil {
			scheduledValue = scheduledAt.UTC().Format(time.RFC3339Nano)
		} else if cr.ScheduledAt != nil {
			scheduledValue = cr.ScheduledAt.UTC().Format(time.RFC3339Nano)
		}
		var jobValue any
		if jobID != 0 {
			jobValue = jobID
		} else if cr.JobID != 0 {
			jobValue = cr.JobID
		}
		if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET state=?,approvals=?,scheduled_at=?,job_id=?,updated_at=? WHERE id=?`,
			next, string(encodedApprovals), scheduledValue, jobValue, now.Format(time.RFC3339Nano), id); err != nil {
			return err
		}
		updated = cr
		updated.State, updated.UpdatedAt = next, now
		updated.JobID = cr.JobID
		if jobID != 0 {
			updated.JobID = jobID
		}
		if scheduledAt != nil {
			updated.ScheduledAt = scheduledAt
		}
		data, err := crEventData(updated)
		if err != nil {
			return err
		}
		eventType := map[string]string{
			"submit": "cr.submitted", "approve": "cr.approved",
			"reject": "cr.rejected", "cancel": "cr.cancelled", "schedule": "cr.scheduled",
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

func (s *Store) applyCRTx(ctx context.Context, tx *sql.Tx, id int64, action string) (ChangeRequest, error) {
	cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
		FROM change_requests WHERE id=?`, id))
	if err != nil {
		return ChangeRequest{}, err
	}
	policy := s.CRSettings(cr.Project, cr.Env)
	next, err := NextCRState(cr.State, action, len(cr.Approvals), policy.RequiredApprovals)
	if err != nil {
		return ChangeRequest{}, err
	}
	if policy.Enabled && len(cr.Approvals) < policy.RequiredApprovals {
		reason := fmt.Sprintf("the policy now requires %d approvals, this request has %d", policy.RequiredApprovals, len(cr.Approvals))
		if action != "run" {
			return ChangeRequest{}, fmt.Errorf("%w: %s; edit it to start a new review", ErrConflict, reason)
		}
		cr.State, cr.Error, cr.UpdatedAt = "failed", reason, s.crNow().UTC()
		return cr, s.persistCROutcome(ctx, tx, cr, "cr.failed", true)
	}
	for _, change := range cr.Changes {
		var current, created int64
		err := tx.QueryRowContext(ctx, `SELECT coalesce(e.version,0), f.created_at FROM flags f
			LEFT JOIN flag_env e ON e.flag_key=f.key AND e.env_key=? WHERE f.key=?`, cr.Env, change.Flag).Scan(&current, &created)
		if err != nil && err != sql.ErrNoRows {
			return ChangeRequest{}, err
		}
		recreated := created > cr.UpdatedAt.Unix()
		if recreated || current != change.BaseVersion {
			cr.State = "conflict"
			cr.Error = fmt.Sprintf("version moved: %s (%d -> %d)", change.Flag, change.BaseVersion, current)
			if recreated {
				cr.Error = "flag was deleted and created again: " + change.Flag
			}
			cr.UpdatedAt = s.crNow().UTC()
			if err := s.persistCROutcome(ctx, tx, cr, "cr.conflict", action == "run"); err != nil {
				return ChangeRequest{}, err
			}
			return cr, nil
		}
	}

	segment, err := s.changedSegment(cr)
	if err != nil {
		return ChangeRequest{}, err
	}
	if segment != "" {
		cr.State = "conflict"
		cr.Error = fmt.Sprintf("segment changed after the request was written: %s", segment)
		cr.UpdatedAt = s.crNow().UTC()
		return cr, s.persistCROutcome(ctx, tx, cr, "cr.conflict", action == "run")
	}

	savepointLen := s.afterCommitLen(tx)
	if _, err := tx.ExecContext(ctx, `SAVEPOINT cr_apply`); err != nil {
		return ChangeRequest{}, err
	}
	for _, change := range cr.Changes {
		project, exists := s.FlagProject(change.Flag)
		if exists && project != cr.Project {
			err = fmt.Errorf("%w: flag moved to another project", ErrConflict)
		} else {
			err = s.applyChangeTx(ctx, tx, cr.Env, change)
		}
		if err != nil {
			if _, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO cr_apply`); rollbackErr != nil {
				return ChangeRequest{}, rollbackErr
			}
			if _, releaseErr := tx.ExecContext(ctx, `RELEASE cr_apply`); releaseErr != nil {
				return ChangeRequest{}, releaseErr
			}
			s.truncateAfterCommit(tx, savepointLen)
			cr.State = "failed"
			cr.Error = fmt.Sprintf("%s: %v", change.Flag, err)
			cr.UpdatedAt = s.crNow().UTC()
			if persistErr := s.persistCROutcome(ctx, tx, cr, "cr.failed", action == "run"); persistErr != nil {
				return ChangeRequest{}, persistErr
			}
			return cr, nil
		}
	}
	if _, err := tx.ExecContext(ctx, `RELEASE cr_apply`); err != nil {
		return ChangeRequest{}, err
	}
	cr.State, cr.Error, cr.UpdatedAt = next, "", s.crNow().UTC()
	if err := s.persistCROutcome(ctx, tx, cr, "cr.applied", action == "run"); err != nil {
		return ChangeRequest{}, err
	}
	return cr, nil
}

func (s *Store) applyChangeTx(ctx context.Context, tx *sql.Tx, env string, change Change) error {
	switch change.Op {
	case "set_state":
		if change.Payload == nil {
			return fmt.Errorf("missing state payload")
		}
		return s.PutStateTx(WithCRBypass(ctx), tx, env, change.Flag, *change.Payload)
	case "clear_state":
		return s.ClearStateTx(WithCRBypass(ctx), tx, env, change.Flag)
	default:
		return fmt.Errorf("unsupported operation %q", change.Op)
	}
}

func (s *Store) persistCROutcome(ctx context.Context, tx *sql.Tx, cr ChangeRequest, eventType string, scheduled bool) error {
	if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET state=?,error=?,updated_at=? WHERE id=?`,
		cr.State, cr.Error, cr.UpdatedAt.Format(time.RFC3339Nano), cr.ID); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		ID        int64      `json:"id"`
		Title     string     `json:"title"`
		Approvals []Approval `json:"approvals"`
		Error     string     `json:"error,omitempty"`
		Scheduled bool       `json:"scheduled,omitempty"`
	}{cr.ID, cr.Title, cr.Approvals, cr.Error, scheduled})
	if err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, Event{Type: eventType, Project: cr.Project, Env: cr.Env, Data: data}); err != nil {
		return err
	}
	s.notifyCR(ctx, tx, cr)
	return nil
}

func (s *Store) runCR(ctx context.Context, tx *sql.Tx, ref string) error {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id < 1 {
		return fmt.Errorf("%w: invalid change request job reference", ErrInvalid)
	}
	cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
		FROM change_requests WHERE id=?`, id))
	if err != nil {
		return err
	}
	if cr.State != "scheduled" {
		return nil
	}
	cr, err = s.applyCRTx(ctx, tx, id, "run")
	if err == nil && cr.State != "applied" {
		return fmt.Errorf("%w: change request %d ended in %s: %s", ErrOutcomeStored, id, cr.State, cr.Error)
	}
	return err
}

func noOpenChangeRequests(ctx context.Context, tx *sql.Tx, where, key string) error {
	var open int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM change_requests
		WHERE state IN ('draft','in_review','approved','scheduled') AND `+where, key).Scan(&open)
	if err == nil && open > 0 {
		return fmt.Errorf("%w: %d open change requests; cancel or finish them first", ErrConflict, open)
	}
	return err
}

func (s *Store) InitCR(scheduler CRScheduler, now func() time.Time) {
	s.sched = scheduler
	if now != nil {
		s.crNow = now
	}
	if scheduler != nil {
		scheduler.SetWriteLock(&s.wmu)
		scheduler.Handle("cr.apply", s.runCR)
	}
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

func (s *Store) deferAfterCommit(tx *sql.Tx, fn func()) {
	if s.sched != nil {
		s.sched.AfterCommit(tx, fn)
		return
	}
	s.afterMu.Lock()
	s.afterCommit[tx] = append(s.afterCommit[tx], fn)
	s.afterMu.Unlock()
}

func (s *Store) afterCommitLen(tx *sql.Tx) int {
	if s.sched != nil {
		return s.sched.AfterCommitLen(tx)
	}
	s.afterMu.Lock()
	defer s.afterMu.Unlock()
	return len(s.afterCommit[tx])
}

func (s *Store) truncateAfterCommit(tx *sql.Tx, n int) {
	if s.sched != nil {
		s.sched.TruncateAfterCommit(tx, n)
		return
	}
	s.afterMu.Lock()
	if n <= 0 {
		delete(s.afterCommit, tx)
	} else if callbacks := s.afterCommit[tx]; len(callbacks) > n {
		s.afterCommit[tx] = callbacks[:n]
	}
	s.afterMu.Unlock()
}

func (s *Store) runAfterCommit(tx *sql.Tx) {
	if s.sched != nil {
		s.sched.RunAfterCommit(tx)
		return
	}
	s.afterMu.Lock()
	callbacks := s.afterCommit[tx]
	delete(s.afterCommit, tx)
	s.afterMu.Unlock()
	for _, fn := range callbacks {
		fn()
	}
}

func (s *Store) discardAfterCommit(tx *sql.Tx) {
	if s.sched != nil {
		s.sched.DiscardAfterCommit(tx)
		return
	}
	s.afterMu.Lock()
	delete(s.afterCommit, tx)
	s.afterMu.Unlock()
}
