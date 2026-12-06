package auth

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/bullship-industries/bullship/internal/database"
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
