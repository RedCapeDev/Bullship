package server

import (
	"path/filepath"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
)

func TestNewAppReopensSameDB(t *testing.T) {
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "a.db"), AdminToken: testAdminToken}
	for i := 0; i < 2; i++ {
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.store.Envs(); len(got) != 1 || got[0].Key != "production" {
			t.Fatalf("round %d: %+v", i, got)
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
