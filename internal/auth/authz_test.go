package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
	"golang.org/x/crypto/bcrypt"
)

func newTestAuthz(t *testing.T) *Authz {
	t.Helper()
	old := bcryptCost
	bcryptCost = bcrypt.MinCost
	t.Cleanup(func() { bcryptCost = old })
	db, err := database.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	z, err := NewAuthz(db)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestCreateUserAndLogin(t *testing.T) {
	z := newTestAuthz(t)
	u, err := z.CreateUser(context.Background(), "  Ann@Example.COM ", "Ann", "correct horse", "editor")
	if err != nil || u.Email != "ann@example.com" || u.RootRole != "editor" {
		t.Fatalf("create = %+v err=%v", u, err)
	}
	token, got, err := z.Login(context.Background(), "ann@example.com", "correct horse", "127.0.0.1", "test")
	if err != nil || token == "" || got.ID != u.ID {
		t.Fatalf("login = %q %+v %v", token, got, err)
	}
	_, _, err = z.Login(context.Background(), "missing@example.com", "wrong", "127.0.0.1", "test")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unknown login = %v", err)
	}
}

func TestDisableKillsSessionAndLastAdminGuard(t *testing.T) {
	z := newTestAuthz(t)
	a, err := z.CreateUser(context.Background(), "a@example.com", "A", "correct horse", "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := z.Login(context.Background(), a.Email, "correct horse", "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	disabled := true
	if _, err := z.UpdateUser(context.Background(), a.ID, UserUpdate{Disabled: &disabled}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("disable last admin = %v", err)
	}
	b, err := z.CreateUser(context.Background(), "b@example.com", "B", "correct horse", "admin")
	if err != nil {
		t.Fatal(err)
	}
	editor := "editor"
	if _, err := z.UpdateUser(context.Background(), a.ID, UserUpdate{RootRole: &editor}); err != nil {
		t.Fatalf("demote with second admin = %v", err)
	}
	if err := z.DeleteUser(context.Background(), b.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("delete last admin = %v", err)
	}
	if p, ok := z.PrincipalForSession(token); !ok || p.Name == "" {
		t.Fatalf("session principal = %+v ok=%v", p, ok)
	}
	disabled = true
	if _, err := z.UpdateUser(context.Background(), b.ID, UserUpdate{Disabled: &disabled}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("disable last admin = %v", err)
	}
}

func TestLoginValidationAndServiceAccount(t *testing.T) {
	z := newTestAuthz(t)
	for name, tc := range map[string]struct{ email, password, role string }{
		"bad email":      {"nope", "correct horse", "viewer"},
		"bad role":       {"x@example.com", "correct horse", "root"},
		"short password": {"x@example.com", "short", "viewer"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := z.CreateUser(context.Background(), tc.email, "N", tc.password, tc.role)
			if !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	sa, err := z.CreateServiceAccount(context.Background(), "ci-deploy", "admin")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := z.ServiceAccount(sa.ID)
	if !ok || got.Name != "ci-deploy" {
		t.Fatalf("service account = %+v ok=%v", got, ok)
	}
	events := z.LoginEvents(10)
	if len(events) != 0 {
		t.Logf("unexpected login events: %v", events)
	}
	if strings.TrimSpace(sa.Name) == "" {
		t.Fatal("empty service account")
	}
}

func TestSessionsEndWithTheirCredential(t *testing.T) {
	yes, no, password := true, false, "another horse"
	for _, tc := range []struct {
		name    string
		updates []UserUpdate
		alive   bool
	}{
		{"new name", []UserUpdate{{Name: new("B")}}, true},
		{"new password", []UserUpdate{{Password: &password}}, false},
		{"disabled and enabled again", []UserUpdate{{Disabled: &yes}, {Disabled: &no}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			z := newTestAuthz(t)
			u, err := z.CreateUser(t.Context(), "u@example.com", "U", "correct horse", "viewer")
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := z.Login(t.Context(), u.Email, "correct horse", "127.0.0.1", "test")
			if err != nil {
				t.Fatal(err)
			}
			for _, update := range tc.updates {
				if _, err := z.UpdateUser(t.Context(), u.ID, update); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := NewAuthz(z.db)
			if err != nil {
				t.Fatal(err)
			}
			for when, z := range map[string]*Authz{"running": z, "after a restart": reopened} {
				if _, ok := z.PrincipalForSession(token); ok != tc.alive {
					t.Errorf("%s: session valid = %v, want %v", when, ok, tc.alive)
				}
			}
		})
	}
}

func TestSessionNeedsThePasswordThatWasChecked(t *testing.T) {
	z := newTestAuthz(t)
	u, err := z.CreateUser(t.Context(), "u@example.com", "U", "correct horse", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	password := "another horse"
	if _, err := z.UpdateUser(t.Context(), u.ID, UserUpdate{Password: &password}); err != nil {
		t.Fatal(err)
	}
	if _, err := z.createSession(t.Context(), u.ID, u.passwordHash, "127.0.0.1", "test"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("session with the old password = %v", err)
	}
}

func TestLoginThrottle(t *testing.T) {
	z := newTestAuthz(t)
	now := time.Now()
	z.now = func() time.Time { return now }
	if _, err := z.CreateUser(t.Context(), "u@example.com", "U", "correct horse", "viewer"); err != nil {
		t.Fatal(err)
	}
	login := func(email, password, ip string) error {
		_, _, err := z.Login(t.Context(), email, password, ip, "test")
		return err
	}
	for _, email := range []string{"u@example.com", "nobody@example.com"} {
		errs := make([]error, loginMaxParallel*loginMaxAttempts)
		var wg sync.WaitGroup
		for worker := range loginMaxParallel {
			wg.Go(func() {
				for i := range loginMaxAttempts {
					errs[worker*loginMaxAttempts+i] = login(email, "wrong password", "2001:db8::1")
				}
			})
		}
		wg.Wait()
		checked := 0
		for _, err := range errs {
			if !errors.Is(err, ErrTooManyAttempts) {
				checked++
			}
		}
		if checked != loginMaxAttempts {
			t.Fatalf("%s: %d passwords checked, want %d", email, checked, loginMaxAttempts)
		}
	}
	if events := z.LoginEvents(100); len(events) != 2*loginMaxAttempts {
		t.Fatalf("%d login events, want none for a refused attempt", len(events))
	}
	if err := login(" U@example.com", "correct horse", "2001:db8::2"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("same network: %v", err)
	}
	if err := login("u@example.com", "correct horse", "2001:db8:0:1::1"); err != nil {
		t.Fatalf("other network: %v", err)
	}
	now = now.Add(loginWindow)
	for range 3 * loginMaxAttempts {
		if err := login("u@example.com", "correct horse", "2001:db8::1"); err != nil {
			t.Fatalf("after the window: %v", err)
		}
	}
}

func TestLoginThrottleIsBounded(t *testing.T) {
	throttle := newLoginThrottle()
	now := time.Now()
	for i := range loginMaxTracked + 5 {
		if err := throttle.attempt(loginKey(fmt.Sprint(i), "127.0.0.1"), now.Add(time.Duration(i))); err != nil {
			t.Fatal(err)
		}
	}
	if len(throttle.tracked) != loginMaxTracked {
		t.Fatalf("%d tracked", len(throttle.tracked))
	}
	if _, ok := throttle.tracked[loginKey("0", "127.0.0.1")]; ok {
		t.Fatal("the oldest entry was kept")
	}
}

func TestLoginRunsFewChecksPerNetwork(t *testing.T) {
	z := newTestAuthz(t)
	for range cap(z.passwordChecks) {
		z.passwordChecks <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for i := range loginMaxParallel {
		leave, err := z.throttle.enter("192.0.2.1")
		if err != nil {
			t.Fatal(err)
		}
		leave()
		wg.Go(func() {
			if _, _, err := z.Login(ctx, fmt.Sprint(i, "@example.com"), "wrong password", "192.0.2.1", "test"); !errors.Is(err, context.Canceled) {
				t.Errorf("waiting sign-in = %v", err)
			}
		})
		for running := 0; running <= i; runtime.Gosched() {
			z.throttle.mu.Lock()
			running = z.throttle.running["192.0.2.1"]
			z.throttle.mu.Unlock()
		}
	}
	if _, _, err := z.Login(ctx, "u@example.com", "wrong password", "192.0.2.1", "test"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("one more = %v", err)
	}
	if leave, err := z.throttle.enter("192.0.2.2"); err != nil {
		t.Fatalf("other network = %v", err)
	} else {
		leave()
	}
	cancel()
	wg.Wait()
	if len(z.throttle.running) != 0 || len(z.throttle.tracked) != 0 {
		t.Fatalf("cancelled sign-ins left %v and %d entries", z.throttle.running, len(z.throttle.tracked))
	}
}
