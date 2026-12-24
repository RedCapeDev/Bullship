package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type endedPlan struct {
	ID        int64  `json:"id"`
	Template  string `json:"template"`
	Project   string `json:"project"`
	Flag      string `json:"flag"`
	Env       string `json:"env"`
	Current   int    `json:"current"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	jobID     sql.NullInt64
	pendingCR sql.NullInt64
}

func (s *Store) endReleasePlans(ctx context.Context, tx *sql.Tx, where, key, reason string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,template,project,flag,env,current_idx,job_id,pending_cr FROM release_plans
		WHERE state IN ('active','paused','awaiting_approval') AND `+where, key)
	if err != nil {
		return err
	}
	defer rows.Close()
	var plans []endedPlan
	for rows.Next() {
		p := endedPlan{State: "rolled_back", Reason: reason}
		if err := rows.Scan(&p.ID, &p.Template, &p.Project, &p.Flag, &p.Env, &p.Current, &p.jobID, &p.pendingCR); err != nil {
			return err
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, p := range plans {
		if _, err := tx.ExecContext(ctx, `UPDATE release_plans SET state=?,reason=?,job_id=NULL,pending_cr=NULL WHERE id=?`, p.State, reason, p.ID); err != nil {
			return err
		}
		if p.jobID.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='cancelled' WHERE id=? AND state='pending'`, p.jobID.Int64); err != nil {
				return err
			}
		}
		if p.pendingCR.Valid {
			if err := s.cancelPlanCR(ctx, tx, p.pendingCR.Int64, reason); err != nil {
				return err
			}
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := recordEvent(ctx, tx, Event{Type: "release.rolled_back", Project: p.Project, Env: p.Env, Flag: p.Flag, Data: data}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) cancelPlanCR(ctx context.Context, tx *sql.Tx, id int64, reason string) error {
	cr, err := scanChangeRequest(tx.QueryRowContext(ctx, `SELECT id,project,env,title,state,author_id,changes,approvals,scheduled_at,error,created_at,updated_at,job_id,segments
		FROM change_requests WHERE id=?`, id))
	if err != nil {
		return err
	}
	switch cr.State {
	case "draft", "in_review", "approved", "scheduled":
	default:
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE change_requests SET state='cancelled',error=?,updated_at=? WHERE id=?`,
		reason, s.crNow().UTC().Format(time.RFC3339Nano), id); err != nil {
		return err
	}
	if cr.JobID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='cancelled' WHERE id=? AND state='pending'`, cr.JobID); err != nil {
			return err
		}
	}
	data, err := crEventData(cr)
	if err != nil {
		return err
	}
	return recordEvent(ctx, tx, Event{Type: "cr.cancelled", Project: cr.Project, Env: cr.Env, Data: data})
}
