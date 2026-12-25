package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newSchedForTest(t *testing.T) (*Scheduler, *sql.DB, *fakeClock) {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "scheduler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE scratch(v TEXT)`); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	return New(db, clock.Now), db, clock
}

func schedule(t *testing.T, s *Scheduler, db *sql.DB, clock *fakeClock, kind, ref string, due time.Time) int64 {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Schedule(context.Background(), tx, kind, ref, due)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

func jobState(t *testing.T, db *sql.DB, id int64) (string, string) {
	t.Helper()
	var state, message string
	if err := db.QueryRow(`SELECT state,error FROM jobs WHERE id=?`, id).Scan(&state, &message); err != nil {
		t.Fatal(err)
	}
	return state, message
}

func TestSchedulerRunsDueJobOnce(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	var got []string
	s.Handle("k", func(_ context.Context, _ *sql.Tx, ref string) error {
		got = append(got, ref)
		return nil
	})
	id := schedule(t, s, db, clock, "k", "r1", clock.Now().Add(time.Hour))
	s.tick(context.Background())
	if len(got) != 0 {
		t.Fatalf("ran early: %v", got)
	}
	clock.Advance(time.Hour)
	s.tick(context.Background())
	s.tick(context.Background())
	if !reflect.DeepEqual(got, []string{"r1"}) {
		t.Fatalf("got %v, want [r1] once", got)
	}
	if state, _ := jobState(t, db, id); state != "done" {
		t.Fatalf("state %q, want done", state)
	}
}

func TestSchedulerFailureRollsBackAndDoesNotRetry(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	calls := 0
	s.Handle("k", func(ctx context.Context, tx *sql.Tx, _ string) error {
		calls++
		if _, err := tx.ExecContext(ctx, `INSERT INTO scratch VALUES('x')`); err != nil {
			return err
		}
		return errors.New("boom")
	})
	id := schedule(t, s, db, clock, "k", "failure", clock.Now())
	s.tick(context.Background())
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM scratch`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("scratch rows=%d err=%v, want rollback", count, err)
	}
	if state, message := jobState(t, db, id); state != "failed" || message != "boom" {
		t.Fatalf("job = %s/%q", state, message)
	}
	s.tick(context.Background())
	if calls != 1 {
		t.Fatalf("handler called %d times", calls)
	}
}

func TestSchedulerRecoversPanicAndContinues(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	first := schedule(t, s, db, clock, "panic", "first", clock.Now())
	second := schedule(t, s, db, clock, "ok", "second", clock.Now())
	var ran string
	s.Handle("panic", func(context.Context, *sql.Tx, string) error { panic("kaboom") })
	s.Handle("ok", func(_ context.Context, _ *sql.Tx, ref string) error { ran = ref; return nil })
	s.tick(context.Background())
	if state, message := jobState(t, db, first); state != "failed" || !strings.Contains(message, "kaboom") {
		t.Fatalf("panic job = %s/%q", state, message)
	}
	if state, _ := jobState(t, db, second); state != "done" || ran != "second" {
		t.Fatalf("later job = %s, ran=%q", state, ran)
	}
}

func TestSchedulerUnknownKindFails(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	id := schedule(t, s, db, clock, "nope", "x", clock.Now())
	s.tick(context.Background())
	if state, message := jobState(t, db, id); state != "failed" || message != `no handler for kind "nope"` {
		t.Fatalf("job = %s/%q", state, message)
	}
}

func TestSchedulerSuccessCommitsAtomically(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	s.Handle("k", func(ctx context.Context, tx *sql.Tx, _ string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO scratch VALUES('committed')`)
		return err
	})
	id := schedule(t, s, db, clock, "k", "success", clock.Now())
	s.tick(context.Background())
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM scratch`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("scratch rows=%d err=%v", count, err)
	}
	if state, _ := jobState(t, db, id); state != "done" {
		t.Fatalf("state = %q", state)
	}
}

func TestSchedulerReportsRuns(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	var runs []string
	s.OnRun(func(name string, err error) { runs = append(runs, fmt.Sprintf("%s %v", name, err == nil)) })
	insert := func(outcome error) Handler {
		return func(ctx context.Context, tx *sql.Tx, ref string) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO scratch VALUES(?)`, ref); err != nil {
				return err
			}
			return outcome
		}
	}
	s.Handle("fine", insert(nil))
	s.Handle("broken", insert(errors.New("broken")))
	s.Handle("stored", insert(fmt.Errorf("%w: conflict", store.ErrOutcomeStored)))
	want := map[string]string{"fine": "done", "broken": "failed", "stored": "done", "ghost": "failed"}
	ids := map[string]int64{}
	for _, kind := range []string{"fine", "broken", "stored", "ghost"} {
		ids[kind] = schedule(t, s, db, clock, kind, kind, clock.Now())
	}
	s.tick(context.Background())
	s.Every("task", time.Minute, func(context.Context) error { return errors.New("broken") })
	s.tick(context.Background())
	if !slices.Equal(runs, []string{"fine true", "broken false", "stored false", "ghost false", "task false"}) {
		t.Errorf("runs = %q", runs)
	}
	for kind, id := range ids {
		if state, _ := jobState(t, db, id); state != want[kind] {
			t.Errorf("%s job is %s, want %s", kind, state, want[kind])
		}
	}
	var kept string
	if err := db.QueryRow(`SELECT group_concat(v) FROM (SELECT v FROM scratch ORDER BY v)`).Scan(&kept); err != nil || kept != "fine,stored" {
		t.Errorf("committed %q %v", kept, err)
	}
}

func TestSchedulerReportsJobThatCannotBeStored(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	failed := 0
	s.OnRun(func(_ string, err error) {
		if err != nil {
			failed++
		}
	})
	if _, err := db.Exec(`CREATE TRIGGER full BEFORE UPDATE ON jobs BEGIN SELECT RAISE(ABORT,'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	s.Handle("k", func(context.Context, *sql.Tx, string) error { return nil })
	schedule(t, s, db, clock, "k", "x", clock.Now())
	s.tick(context.Background())
	if failed != 1 {
		t.Fatalf("reported %d failed runs, want 1", failed)
	}
}

func TestSchedulerCancel(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	id := schedule(t, s, db, clock, "k", "cancel", clock.Now().Add(time.Hour))
	tx, _ := db.Begin()
	if err := s.Cancel(context.Background(), tx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx, _ = db.Begin()
	if err := s.Cancel(context.Background(), tx, id); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("cancel completed job = %v", err)
	}
	tx.Rollback()
	tx, _ = db.Begin()
	if err := s.Cancel(context.Background(), tx, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cancel unknown job = %v", err)
	}
	tx.Rollback()
	clock.Advance(2 * time.Hour)
	s.tick(context.Background())
	if state, _ := jobState(t, db, id); state != "cancelled" {
		t.Fatalf("state = %q", state)
	}
}

func TestSchedulerScheduleRollsBackWithCaller(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Schedule(context.Background(), tx, "k", "rolled-back", clock.Now()); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("jobs=%d err=%v", count, err)
	}
}

func TestAfterCommitCallbacksRunOnlyAfterSuccessfulJobCommit(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	var committed, rolledBack int
	s.Handle("hook.ok", func(_ context.Context, tx *sql.Tx, _ string) error {
		s.AfterCommit(tx, func() { committed++ })
		return nil
	})
	s.Handle("hook.fail", func(_ context.Context, tx *sql.Tx, _ string) error {
		s.AfterCommit(tx, func() { rolledBack++ })
		return errors.New("expected failure")
	})
	schedule(t, s, db, clock, "hook.ok", "ok", clock.Now())
	schedule(t, s, db, clock, "hook.fail", "fail", clock.Now())
	s.tick(context.Background())
	if committed != 1 || rolledBack != 0 {
		t.Fatalf("callbacks committed=%d rolledBack=%d, want 1/0", committed, rolledBack)
	}
}

func TestAfterCommitRegistryCanTruncateSavepointCallbacks(t *testing.T) {
	s, db, _ := newSchedForTest(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var ran int
	s.AfterCommit(tx, func() { ran++ })
	savepointLen := s.AfterCommitLen(tx)
	s.AfterCommit(tx, func() { ran += 10 })
	s.TruncateAfterCommit(tx, savepointLen)
	if got := s.AfterCommitLen(tx); got != savepointLen {
		t.Fatalf("callback count=%d, want %d", got, savepointLen)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.RunAfterCommit(tx)
	if ran != 1 {
		t.Fatalf("callbacks ran %d, want 1", ran)
	}
}

func TestSchedulerEvery(t *testing.T) {
	s, _, clock := newSchedForTest(t)
	calls := 0
	s.Every("x", time.Hour, func(context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("logged but nonfatal")
		}
		return nil
	})
	s.tick(context.Background())
	s.tick(context.Background())
	if calls != 1 {
		t.Fatalf("calls=%d, want initial run only", calls)
	}
	clock.Advance(59 * time.Minute)
	s.tick(context.Background())
	if calls != 1 {
		t.Fatalf("calls=%d before interval", calls)
	}
	clock.Advance(time.Minute)
	s.tick(context.Background())
	if calls != 2 {
		t.Fatalf("calls=%d after interval", calls)
	}
}

func TestSchedulerNextWakeAndStartWakesOnSchedule(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	due := clock.Now().Add(10 * time.Minute)
	schedule(t, s, db, clock, "k", "later", due)
	if next := s.tick(context.Background()); !next.Equal(due) {
		t.Fatalf("next wake = %s, want %s", next, due)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop()
	done := make(chan struct{})
	s.Handle("now", func(context.Context, *sql.Tx, string) error {
		close(done)
		return nil
	})
	schedule(t, s, db, clock, "now", "wake", clock.Now())
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler did not wake for a newly scheduled job")
	}
}

func TestSchedulerHoldsWriteLockThroughAfterCommit(t *testing.T) {
	s, db, clock := newSchedForTest(t)
	var lock sync.Mutex
	s.SetWriteLock(&lock)
	var inHandler, inCallback bool
	s.Handle("k", func(_ context.Context, tx *sql.Tx, _ string) error {
		if inHandler = !lock.TryLock(); !inHandler {
			lock.Unlock()
		}
		s.AfterCommit(tx, func() {
			if inCallback = !lock.TryLock(); !inCallback {
				lock.Unlock()
			}
		})
		return nil
	})
	schedule(t, s, db, clock, "k", "ref", clock.Now())
	if err := s.runDue(context.Background(), clock.Now()); err != nil {
		t.Fatal(err)
	}
	if !inHandler || !inCallback {
		t.Fatalf("write lock held in handler=%v, in callback=%v, want both", inHandler, inCallback)
	}
	if !lock.TryLock() {
		t.Fatal("write lock not released")
	}
	lock.Unlock()
}
