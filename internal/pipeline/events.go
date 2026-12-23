package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type Event struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id"`
	ActorName string          `json:"actor_name"`
	Type      string          `json:"type"`
	Target    string          `json:"target"`
	Data      json.RawMessage `json:"data"`
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (r *Repo) record(ctx context.Context, x execer, a Actor, typ, target string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if a.Type == "" {
		a.Type = "system"
	}
	_, err = x.ExecContext(ctx, `INSERT INTO events (at, actor_type, actor_id, actor_name, type, target, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ms(r.now()), a.Type, a.ID, a.Name, typ, target, string(raw))
	return err
}

func (r *Repo) Record(ctx context.Context, a Actor, typ, target string, data any) error {
	return r.record(ctx, r.db, a, typ, target, data)
}

func (r *Repo) Events(ctx context.Context, typ, target string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 1000)
	rows, err := r.db.QueryContext(ctx, `SELECT id, at, actor_type, actor_id, actor_name, type, target, data FROM events
		WHERE (? = '' OR type = ?) AND (? = '' OR target = ?) ORDER BY id DESC LIMIT ?`, typ, typ, target, target, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var at int64
		var data string
		if err := rows.Scan(&e.ID, &at, &e.ActorType, &e.ActorID, &e.ActorName, &e.Type, &e.Target, &data); err != nil {
			return nil, err
		}
		e.At = unixMs(at)
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	return out, rows.Err()
}
