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
type requestKey struct{}

type Request struct {
	IP        string
	UserAgent string
}

func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

func WithRequest(ctx context.Context, request Request) context.Context {
	return context.WithValue(ctx, requestKey{}, request)
}

type Event struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id"`
	ActorName string          `json:"actor_name"`
	Before    json.RawMessage `json:"before"`
	IP        string          `json:"ip"`
	UserAgent string          `json:"user_agent"`
	Type      string          `json:"type"`
	Project   string          `json:"project"`
	Env       string          `json:"env"`
	Flag      string          `json:"flag"`
	Target    string          `json:"target"`
	Data      json.RawMessage `json:"data"`
}

type Query struct {
	Limit   int
	Before  int64
	Cursor  int64
	Type    string
	Target  string
	Project string
	Env     string
	Flag    string
	Actor   string
	From    time.Time
	To      time.Time
}

var EventTypes = []string{
	"flag.created", "flag.updated", "flag.deleted", "state.updated",
	"env.created", "env.updated", "env.deleted",
	"project.created", "project.updated", "project.deleted",
	"segment.created", "segment.updated", "segment.deleted",
	"setting.updated", "apikey.created", "apikey.revoked",
	"user.created", "user.updated", "user.deleted",
	"service_account.created", "service_account.updated", "service_account.deleted",
	"role.created", "role.updated", "role.deleted",
	"group.created", "group.updated", "group.deleted", "access.updated",
	"cr.settings", "cr.created", "cr.updated", "cr.submitted", "cr.approved", "cr.rejected", "cr.cancelled",
	"cr.scheduled", "cr.applied", "cr.conflict", "cr.failed",
	"signal_endpoint.put", "signal_endpoint.rotated", "signal_endpoint.deleted",
	"action_set.put", "action_set.deleted", "action.run",
	"release_template.put", "release_template.deleted",
	"release.started", "release.advanced", "release.paused", "release.resumed", "release.completed", "release.rolled_back",
	"experiment.created", "experiment.updated", "experiment.started", "experiment.stopped", "experiment.shipped", "experiment.deleted",
	"code_references.put", "code_references.deleted",
	"webhook.created", "webhook.updated", "webhook.rotated", "webhook.deleted", "webhook.disabled",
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
	if (strings.HasSuffix(event.Type, ".updated") || strings.HasSuffix(event.Type, ".deleted") ||
		strings.HasSuffix(event.Type, ".revoked")) && event.Before == nil {
		return fmt.Errorf("audit: %s event requires Before", event.Type)
	}
	if event.ActorType == "" {
		event.ActorType, event.ActorID, event.ActorName = "system", "system", "system"
		if actor, ok := ctx.Value(actorKey{}).(Actor); ok {
			event.ActorType, event.ActorID, event.ActorName = actor.Type, actor.ID, actor.Name
		}
	}
	if request, ok := ctx.Value(requestKey{}).(Request); ok {
		event.IP = request.IP
		event.UserAgent = request.UserAgent
	}
	if len(event.UserAgent) > 256 {
		event.UserAgent = event.UserAgent[:256]
	}
	data := []byte("null")
	if event.Data != nil {
		data = event.Data
	}
	if !json.Valid(data) {
		return fmt.Errorf("audit: invalid event data")
	}
	if event.Before != nil && !json.Valid(event.Before) {
		return fmt.Errorf("audit: invalid before state")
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
		(at, actor_type, actor_id, actor_name, ip, user_agent, type, target, project, env, flag, before_state, data)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		now.UnixMilli(), event.ActorType, event.ActorID, event.ActorName, event.IP, event.UserAgent,
		event.Type, target, event.Project, event.Env, event.Flag, nullableJSON(event.Before), string(data))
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

func eventWhere(q Query) (string, []any) {
	clauses := []string{"1=1"}
	args := make([]any, 0, 16)
	cursor := q.Cursor
	if cursor == 0 {
		cursor = q.Before
	}
	if cursor > 0 {
		clauses, args = append(clauses, "id < ?"), append(args, cursor)
	}
	for _, filter := range []struct{ column, value string }{
		{"type", q.Type}, {"target", q.Target}, {"project", q.Project}, {"env", q.Env}, {"flag", q.Flag},
	} {
		if filter.value != "" {
			clauses, args = append(clauses, filter.column+" = ?"), append(args, filter.value)
		}
	}
	if q.Actor != "" {
		clauses = append(clauses, "(actor_id = ? OR actor_name = ?)")
		args = append(args, q.Actor, q.Actor)
	}
	if !q.From.IsZero() {
		clauses, args = append(clauses, "at >= ?"), append(args, q.From.UTC().UnixMilli())
	}
	if !q.To.IsZero() {
		clauses, args = append(clauses, "at < ?"), append(args, q.To.UTC().UnixMilli())
	}
	return strings.Join(clauses, " AND "), args
}

func Events(ctx context.Context, db *sql.DB, q Query) ([]Event, error) {
	q.Limit = NormalizeLimit(q.Limit)
	where, args := eventWhere(q)
	args = append(args, q.Limit)
	return queryEvents(ctx, db, where, args, "DESC")
}

func EventsAfter(ctx context.Context, db *sql.DB, q Query, after int64, limit int) ([]Event, error) {
	q.Limit = 0
	q.Before, q.Cursor = 0, 0
	where, args := eventWhere(q)
	where += " AND id > ?"
	args = append(args, after, limit)
	return queryEvents(ctx, db, where, args, "ASC")
}

func queryEvents(ctx context.Context, db *sql.DB, where string, args []any, order string) ([]Event, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, at, actor_type, actor_id, actor_name,
		ip, user_agent, type, project, env, flag, target, before_state, data FROM events WHERE `+
		where+` ORDER BY id `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Event, 0)
	for rows.Next() {
		var event Event
		var at int64
		var before, data sql.NullString
		if err := rows.Scan(&event.ID, &at, &event.ActorType, &event.ActorID, &event.ActorName,
			&event.IP, &event.UserAgent, &event.Type, &event.Project, &event.Env, &event.Flag, &event.Target,
			&before, &data); err != nil {
			return nil, err
		}
		event.At = time.UnixMilli(at).UTC()
		if before.Valid {
			event.Before = json.RawMessage(before.String)
		}
		if data.Valid {
			event.Data = json.RawMessage(data.String)
		} else {
			event.Data = json.RawMessage("null")
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

func nullableJSON(value json.RawMessage) any {
	if value == nil {
		return nil
	}
	return string(value)
}
