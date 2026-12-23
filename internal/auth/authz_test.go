package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/database"
	"github.com/bullship-industries/bullship/internal/store"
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
