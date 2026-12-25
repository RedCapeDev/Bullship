package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/redcapedev/bullship/internal/store"
)

type Handler = func(context.Context, *sql.Tx, string) error

type periodicTask struct {
	interval time.Duration
	fn       func(context.Context) error
	next     time.Time
}

type Scheduler struct {
	db  *sql.DB
	now func() time.Time

	mu       sync.Mutex
	afterMu  sync.Mutex
	tickMu   sync.Mutex
	handlers map[string]Handler
	periodic map[string]*periodicTask
	after    map[*sql.Tx][]func()
	wake     chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
	started  bool

	writeLock sync.Locker
	onRun     func(name string, err error)
}

func New(db *sql.DB, now func() time.Time) *Scheduler {
	if now == nil {
		now = time.Now
	}
	return &Scheduler{
		db: db, now: now,
		handlers: make(map[string]Handler), periodic: make(map[string]*periodicTask), after: make(map[*sql.Tx][]func()),
		wake: make(chan struct{}, 1),
	}
}

// Handle registers a durable job handler. Handlers must use only the transaction
// passed to them; opening another DB transaction would deadlock SQLite's single connection.
func (s *Scheduler) Handle(kind string, fn Handler) {
	s.mu.Lock()
	s.handlers[kind] = fn
	s.mu.Unlock()
}

func (s *Scheduler) SetWriteLock(lock sync.Locker) {
	s.mu.Lock()
	s.writeLock = lock
	s.mu.Unlock()
}

func (s *Scheduler) OnRun(fn func(name string, err error)) {
	s.mu.Lock()
	s.onRun = fn
	s.mu.Unlock()
}

func (s *Scheduler) report(name string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.mu.Lock()
	fn := s.onRun
	s.mu.Unlock()
	if fn != nil {
		fn(name, err)
	}
}

func (s *Scheduler) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Concat(slices.Collect(maps.Keys(s.handlers)), slices.Collect(maps.Keys(s.periodic)))
}

func (s *Scheduler) Schedule(ctx context.Context, tx *sql.Tx, kind, ref string, due time.Time) (int64, error) {
	if kind == "" || ref == "" {
		return 0, fmt.Errorf("%w: scheduler job kind and reference are required", store.ErrInvalid)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO jobs(kind,ref,due_at,state) VALUES(?,?,?,'pending')`,
		kind, ref, due.UTC().UnixMilli())
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err == nil {
		s.poke()
	}
	return id, err
}

func (s *Scheduler) Cancel(ctx context.Context, tx *sql.Tx, id int64) error {
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET state='cancelled' WHERE id=? AND state='pending'`, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil {
		return err
	} else if changed == 1 {
		s.poke()
		return nil
	}
	var state string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM jobs WHERE id=?`, id).Scan(&state); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: scheduler job %d", store.ErrNotFound, id)
	} else if err != nil {
		return err
	}
	return fmt.Errorf("%w: scheduler job %d is %s", store.ErrConflict, id, state)
}

func (s *Scheduler) AfterCommit(tx *sql.Tx, fn func()) {
	if tx == nil || fn == nil {
		return
	}
	s.afterMu.Lock()
	s.after[tx] = append(s.after[tx], fn)
	s.afterMu.Unlock()
}

func (s *Scheduler) AfterCommitLen(tx *sql.Tx) int {
	s.afterMu.Lock()
	defer s.afterMu.Unlock()
	return len(s.after[tx])
}

func (s *Scheduler) TruncateAfterCommit(tx *sql.Tx, n int) {
	s.afterMu.Lock()
	if n <= 0 {
		delete(s.after, tx)
	} else if callbacks := s.after[tx]; len(callbacks) > n {
		s.after[tx] = callbacks[:n]
	}
	s.afterMu.Unlock()
}

func (s *Scheduler) RunAfterCommit(tx *sql.Tx) {
	s.afterMu.Lock()
	callbacks := s.after[tx]
	delete(s.after, tx)
	s.afterMu.Unlock()
	for _, fn := range callbacks {
		callAfterCommit(fn)
	}
}

func (s *Scheduler) DiscardAfterCommit(tx *sql.Tx) {
	s.afterMu.Lock()
	delete(s.after, tx)
	s.afterMu.Unlock()
}

func callAfterCommit(fn func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("scheduler: after-commit callback panicked", "err", recovered)
		}
	}()
	fn()
}

func (s *Scheduler) Every(name string, interval time.Duration, fn func(context.Context) error) {
	if name == "" || interval <= 0 || fn == nil {
		slog.Error("scheduler: invalid periodic task", "name", name, "interval", interval)
		return
	}
	s.mu.Lock()
	s.periodic[name] = &periodicTask{interval: interval, fn: fn}
	s.mu.Unlock()
	s.poke()
}

func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		slog.Error("scheduler: already started")
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel, s.done = cancel, make(chan struct{})
	s.started = true
	done := s.done
	s.mu.Unlock()
	go func() {
		defer close(done)
		for {
			next := s.tick(runCtx)
			delay := next.Sub(s.now())
			if delay < 0 {
				delay = 0
			}
			timer := time.NewTimer(delay)
			select {
			case <-runCtx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-s.wake:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			}
		}
	}()
	s.poke()
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
		s.mu.Lock()
		s.cancel = nil
		s.started = false
		s.mu.Unlock()
	}
}

func (s *Scheduler) wait() {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *Scheduler) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) tick(ctx context.Context) time.Time {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	now := s.now().UTC()
	s.runPeriodic(ctx, now)
	if err := s.runDue(ctx, now); err != nil {
		slog.Error("scheduler: process due jobs", "err", err)
		return now.Add(5 * time.Second)
	}
	return s.nextWake(ctx, now)
}

func (s *Scheduler) runPeriodic(ctx context.Context, now time.Time) {
	s.mu.Lock()
	due := make(map[string]*periodicTask)
	for name, task := range s.periodic {
		if task.next.IsZero() || !task.next.After(now) {
			due[name] = task
		}
	}
	s.mu.Unlock()
	for name, task := range due {
		if ctx.Err() != nil {
			return
		}
		err := callPeriodic(ctx, task.fn)
		if err != nil {
			slog.Error("scheduler: periodic task failed", "name", name, "err", err)
		}
		if ctx.Err() == nil {
			s.report(name, err)
		}
		s.mu.Lock()
		if s.periodic[name] == task {
			task.next = now.Add(task.interval)
		}
		s.mu.Unlock()
	}
}

func callPeriodic(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("periodic task panicked: %v", recovered)
		}
	}()
	return fn(ctx)
}

func (s *Scheduler) runDue(ctx context.Context, now time.Time) error {
	for ctx.Err() == nil {
		more, err := s.runNext(ctx, now)
		if err != nil || !more {
			return err
		}
	}
	return nil
}

func (s *Scheduler) runNext(ctx context.Context, now time.Time) (bool, error) {
	s.mu.Lock()
	lock := s.writeLock
	s.mu.Unlock()
	if lock != nil {
		lock.Lock()
		defer lock.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	var id int64
	var kind, ref string
	err = tx.QueryRowContext(ctx, `SELECT id,kind,ref FROM jobs
		WHERE state='pending' AND due_at<=? ORDER BY due_at,id LIMIT 1`, now.UnixMilli()).
		Scan(&id, &kind, &ref)
	if errors.Is(err, sql.ErrNoRows) {
		tx.Rollback()
		return false, nil
	}
	if err != nil {
		tx.Rollback()
		return false, err
	}
	s.mu.Lock()
	handler := s.handlers[kind]
	s.mu.Unlock()
	if handler == nil {
		err = fmt.Errorf("no handler for kind %q", kind)
	} else {
		err = callHandler(ctx, handler, tx, ref)
	}
	if ctx.Err() != nil {
		tx.Rollback()
		s.DiscardAfterCommit(tx)
		return false, nil
	}
	if err != nil && !errors.Is(err, store.ErrOutcomeStored) {
		tx.Rollback()
		s.DiscardAfterCommit(tx)
		s.report(kind, err)
		if markErr := s.markFailed(ctx, id, err); markErr != nil {
			return false, markErr
		}
		slog.Error("scheduler: job failed", "id", id, "kind", kind, "ref", ref, "err", err)
		return true, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='done',error='' WHERE id=? AND state='pending'`, id); err != nil {
		tx.Rollback()
		s.DiscardAfterCommit(tx)
		s.report(kind, err)
		return false, err
	}
	if err := tx.Commit(); err != nil {
		s.DiscardAfterCommit(tx)
		s.report(kind, err)
		return false, err
	}
	s.RunAfterCommit(tx)
	if err != nil {
		slog.Warn("scheduler: job did not take effect", "id", id, "kind", kind, "ref", ref, "err", err)
	}
	s.report(kind, err)
	return true, nil
}

func callHandler(ctx context.Context, handler Handler, tx *sql.Tx, ref string) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("job handler panicked: %v", recovered)
		}
	}()
	return handler(ctx, tx, ref)
}

func (s *Scheduler) markFailed(ctx context.Context, id int64, cause error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	message := cause.Error()
	if len(message) > 2048 {
		message = message[:2048]
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state='failed',error=? WHERE id=? AND state='pending'`, message, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Scheduler) nextWake(ctx context.Context, now time.Time) time.Time {
	var next time.Time
	s.mu.Lock()
	for _, task := range s.periodic {
		if task.next.IsZero() {
			s.mu.Unlock()
			return now
		}
		if next.IsZero() || task.next.Before(next) {
			next = task.next
		}
	}
	s.mu.Unlock()
	var due sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT min(due_at) FROM jobs WHERE state='pending'`).Scan(&due); err != nil {
		slog.Error("scheduler: find next job", "err", err)
		return now.Add(5 * time.Second)
	}
	if due.Valid {
		jobDue := time.UnixMilli(due.Int64).UTC()
		if next.IsZero() || jobDue.Before(next) {
			next = jobDue
		}
	}
	if next.IsZero() {
		return now.Add(time.Minute) // ponytail: cap idle sleeps so clock jumps are observed.
	}
	return next
}
