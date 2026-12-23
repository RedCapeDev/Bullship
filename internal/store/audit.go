package store

import (
	"context"
	"database/sql"

	"github.com/bullship-industries/bullship/internal/audit"
)

type Event = audit.Event
type EventQuery = audit.Query

func (s *Store) Events(q EventQuery) ([]Event, error) {
	return s.EventsContext(context.Background(), q)
}

func (s *Store) EventsContext(ctx context.Context, q EventQuery) ([]Event, error) {
	return audit.Events(ctx, s.db, q)
}

func (s *Store) EventsAfter(ctx context.Context, q EventQuery, after int64, limit int) ([]Event, error) {
	return audit.EventsAfter(ctx, s.db, q, after, limit)
}

func recordEvent(ctx context.Context, tx *sql.Tx, event Event) error {
	return audit.Record(ctx, tx, event)
}
