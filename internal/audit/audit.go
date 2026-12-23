package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Actor struct {
	Type string
	ID   string
	Name string
}

type actorKey struct{}

func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

type Event struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id"`
	ActorName string          `json:"actor_name"`
	Type      string          `json:"type"`
	Project   string          `json:"project"`
	Env       string          `json:"env"`
	Flag      string          `json:"flag"`
	Target    string          `json:"target"`
	Data      json.RawMessage `json:"data"`
}

type Query struct {
	Limit  int
	Before int64
	Type   string
	Target string
}

var EventTypes = []string{
	"flag.created", "flag.updated", "flag.deleted", "state.updated",
	"env.created", "env.updated", "env.deleted",
	"project.created", "project.updated", "project.deleted",
	"segment.created", "segment.updated", "segment.deleted",
	"setting.updated", "apikey.created", "apikey.revoked",
	"user.created", "user.updated", "user.deleted",
	"service_account.created", "service_account.deleted",
	"role.created", "role.updated", "role.deleted",
	"group.created", "group.updated", "group.deleted", "access.updated",
}

func WithTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func Record(ctx context.Context, tx *sql.Tx, event Event) error {
	if event.Type == "" {
		return fmt.Errorf("audit: event type is required")
	}
	if event.ActorType == "" {
		event.ActorType, event.ActorID, event.ActorName = "system", "system", "system"
		if actor, ok := ctx.Value(actorKey{}).(Actor); ok {
			event.ActorType, event.ActorID, event.ActorName = actor.Type, actor.ID, actor.Name
		}
	}
	data := []byte("null")
	if event.Data != nil {
		data = event.Data
	}
	if !json.Valid(data) {
		return fmt.Errorf("audit: invalid event data")
	}
	target := event.Target
	if target == "" {
		parts := make([]string, 0, 3)
		for _, part := range []string{event.Project, event.Env, event.Flag} {
			if part != "" {
				parts = append(parts, part)
			}
		}
		target = strings.Join(parts, "/")
	}
	now := time.Now().UTC()
	_, err := tx.ExecContext(ctx, `INSERT INTO events
		(at, actor_type, actor_id, actor_name, type, target, project, env, flag, data)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		now.UnixMilli(), event.ActorType, event.ActorID, event.ActorName, event.Type, target,
		event.Project, event.Env, event.Flag, string(data))
	return err
}

func NormalizeLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 500 {
		return 500
	}
	return limit
}

func Events(ctx context.Context, db *sql.DB, q Query) ([]Event, error) {
	q.Limit = NormalizeLimit(q.Limit)
	rows, err := db.QueryContext(ctx, `SELECT id, at, actor_type, actor_id, actor_name,
		type, project, env, flag, target, data FROM events
		WHERE (? = 0 OR id < ?) AND (? = '' OR type = ?) AND (? = '' OR target = ?)
		ORDER BY id DESC LIMIT ?`, q.Before, q.Before, q.Type, q.Type, q.Target, q.Target, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Event, 0)
	for rows.Next() {
		var event Event
		var at int64
		var data sql.NullString
		if err := rows.Scan(&event.ID, &at, &event.ActorType, &event.ActorID, &event.ActorName,
			&event.Type, &event.Project, &event.Env, &event.Flag, &event.Target, &data); err != nil {
			return nil, err
		}
		event.At = time.UnixMilli(at).UTC()
		if data.Valid {
			event.Data = json.RawMessage(data.String)
		} else {
			event.Data = json.RawMessage("null")
		}
		out = append(out, event)
	}
	return out, rows.Err()
}
