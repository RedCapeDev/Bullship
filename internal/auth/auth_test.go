package auth

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
)

func TestAdminCredentialRequired(t *testing.T) {
	db, _ := database.Open(filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()

	// 1. env token: no stored keys, auth works.
	auth1, err := New(db, "envtok")
	if err != nil {
		t.Fatal(err)
	}
	if len(auth1.Keys()) != 0 {
		t.Fatalf("keys %d", len(auth1.Keys()))
	}
	req1 := httptest.NewRequest("GET", "http://x/api/flags", nil)
	req1.Header.Set("Authorization", "Bearer envtok")
	p, err := auth1.Authenticate(req1)
	if err != nil {
		t.Fatal(err)
	}
	if p.KeyType != KeyAdmin || p.ID != "env-token" {
		t.Fatalf("%+v", p)
	}
	auth1.Close()

	// 2. no env token and no admin key: refuse to start. Nothing is generated,
	// so no token can reach the logs.
	if _, err := New(db, ""); err == nil {
		t.Fatal("started without an admin credential")
	}

	// 3. a stored admin key is a credential: start without the env token.
	// Close stops the flush loop only; CreateKey and RevokeKey still work.
	k, _, err := auth1.CreateKey(context.Background(), "root", KeyAdmin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	auth3, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	auth3.Close()

	// 4. revoke the only admin key: no credential again.
	if err := auth3.RevokeKey(context.Background(), k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := New(db, ""); err == nil {
		t.Fatal("started with only a revoked admin key")
	}
}

func TestLastUsedFlushed(t *testing.T) {
	db, _ := database.Open(filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	auth, err := New(db, "admintok")
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	_, token, err := auth.CreateKey(context.Background(), "x", KeyServer, "production", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://x/api/environments/production/stream", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if _, err := auth.Authenticate(req); err != nil {
		t.Fatal(err)
	}
	if err := auth.FlushUsed(context.Background()); err != nil {
		t.Fatal(err)
	}
	keys := auth.Keys()
	if len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("%+v", keys)
	}

	auth2, err := New(db, "admintok")
	if err != nil {
		t.Fatal(err)
	}
	defer auth2.Close()
	keys2 := auth2.Keys()
	if len(keys2) != 1 || keys2[0].LastUsedAt == nil {
		t.Fatalf("%+v", keys2)
	}
}

func TestAKeyDoesNotOutliveAnOwnerDeletedMeanwhile(t *testing.T) {
	z := newTestAuthz(t)
	ctx := context.Background()
	a, err := New(z.db, "envtok", z)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	account, err := z.CreateServiceAccount(ctx, "bot", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z.db.Exec(`DELETE FROM service_accounts`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.CreateKey(ctx, "late", KeyAdmin, "", nil, account.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("key of a deleted service account: %v", err)
	}
	if _, _, err := a.CreateKey(ctx, "late", KeyServer, "gone", nil); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("key of a deleted environment: %v", err)
	}

	created := APIKey{ID: "k1", Name: "k", Type: KeyServer, Env: "production"}
	a.Forget(RevokedKeys{keys: []*keyEntry{{APIKey: created, hash: "h1"}}, at: time.Now()})
	a.remember(&keyEntry{APIKey: created, hash: "h1"})
	if a.byHash["h1"] != nil || a.byID["k1"].RevokedAt == nil {
		t.Error("a key that was revoked before it reached memory is active")
	}
}
