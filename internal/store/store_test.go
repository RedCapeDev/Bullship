package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/database"
)

func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return st, path
}

var bg = context.Background()

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func putEnv(st *Store, key, name string) error {
	_, err := st.PutEnv(bg, key, name, nil)
	return err
}

func TestSameFlagDiffersByEnv(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, putEnv(st, "staging", ""))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "staging", "f", State{Enabled: true, Default: json.RawMessage(`true`)}))
	for env, want := range map[string]string{"staging": "true", "production": "false"} {
		f, ok := st.Get(env, "f")
		if !ok {
			t.Fatalf("%s: not found", env)
		}
		v, _ := f.Evaluate(nil)
		if string(v) != want {
			t.Errorf("%s = %s, want %s", env, v, want)
		}
	}
	f, _ := st.Get("production", "f")
	if _, why := f.Evaluate(nil); why != "disabled" {
		t.Errorf("reason = %q", why)
	}
	if envs := st.Envs(); len(envs) != 2 || envs[1].Name != "staging" {
		t.Errorf("envs = %+v", envs)
	}
}

func TestStateSurvivesReopen(t *testing.T) {
	st, path := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "d"}))
	rules := []eval.Rule{{Conditions: []eval.Condition{{Attr: "country", Op: "in", Value: []any{"PL"}}}, Value: json.RawMessage(`"x"`)}}
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true, Default: json.RawMessage(`"d"`), Rules: rules}))
	st.db.Close()
	db, err := database.Open(path)
	mustNil(t, err)
	defer db.Close()
	st2, err := New(db)
	mustNil(t, err)
	f, ok := st2.Get("production", "f")
	if !ok || !f.Enabled || f.Description != "d" || string(f.Default) != `"d"` {
		t.Fatalf("%+v ok=%v", f, ok)
	}
	if v, why := f.Evaluate(map[string]any{"country": "PL"}); string(v) != `"x"` || why != "rule:0" {
		t.Fatalf("%s %s", v, why)
	}
}

func TestInvalidRolloutRejected(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	bad := State{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules: []eval.Rule{{
			Value:   json.RawMessage(`true`),
			Rollout: &eval.Rollout{Percent: 12.345},
		}},
	}
	if err := st.PutState(bg, "production", "f", bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid rollout = %v, want ErrInvalid", err)
	}
	stored, ok := st.StateOf("production", "f")
	if ok && len(stored.Rules) != 0 {
		t.Fatalf("invalid state changed store: %+v", stored)
	}
}

func TestPutStateDefaults(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	v := st.List("")[0].Environments["production"]
	if string(v.Default) != "false" || v.Rules == nil || len(v.Rules) != 0 {
		t.Fatalf("%+v", v)
	}
}

func TestDeleteEnvRemovesState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, putEnv(st, "staging", ""))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "staging", "f", State{Enabled: true}))
	mustNil(t, st.DeleteEnv(bg, "staging"))
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env WHERE env_key='staging'`).Scan(&n)
	if n != 0 {
		t.Fatalf("rows left = %d", n)
	}
	if _, ok := st.Get("staging", "f"); ok {
		t.Fatal("env still resolvable")
	}
	mustNil(t, putEnv(st, "staging", "")) // recreate: no resurrected state
	if f, _ := st.Get("staging", "f"); f.Enabled {
		t.Fatal("state resurrected")
	}
}

func TestDeleteLastEnvRejected(t *testing.T) {
	st, _ := testStore(t)
	if err := st.DeleteEnv(bg, "production"); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if len(st.Envs()) != 1 {
		t.Fatal("env was deleted")
	}
}

func TestDeleteFlagThenRecreateHasNoState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	mustNil(t, st.DeleteFlag(bg, "f"))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	if f, _ := st.Get("production", "f"); f.Enabled {
		t.Fatal("state resurrected")
	}
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 {
		t.Fatalf("rows = %d", n)
	}
}

func TestRedefiningFlagOrRenamingEnvKeepsState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "one"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "two"}))
	mustNil(t, putEnv(st, "production", "Prod"))
	f, _ := st.Get("production", "f")
	if !f.Enabled || f.Description != "two" || st.Envs()[0].Name != "Prod" {
		t.Fatalf("%+v %+v", f, st.Envs())
	}
}

func TestStoreErrors(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	checks := map[string]struct{ got, want error }{
		"bad flag key":        {st.PutFlag(bg, FlagDef{Key: "Bad Key"}), ErrInvalid},
		"bad env key":         {putEnv(st, "", ""), ErrInvalid},
		"state unknown env":   {st.PutState(bg, "nope", "f", State{}), ErrNotFound},
		"state unknown flag":  {st.PutState(bg, "production", "nope", State{}), ErrNotFound},
		"delete unknown flag": {st.DeleteFlag(bg, "nope"), ErrNotFound},
		"delete unknown env":  {st.DeleteEnv(bg, "nope"), ErrNotFound},
	}
	for name, c := range checks {
		if !errors.Is(c.got, c.want) {
			t.Errorf("%s: got %v, want %v", name, c.got, c.want)
		}
	}
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 {
		t.Fatalf("failed PutState left %d rows", n)
	}
}

func TestEvaluateAllAndGetUnknown(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "a"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "b"}))
	mustNil(t, st.PutState(bg, "production", "b", State{Enabled: true, Default: json.RawMessage(`7`)}))
	out, ok := st.EvaluateAll("production", nil)
	if !ok || string(out["a"]) != "false" || string(out["b"]) != "7" {
		t.Fatalf("%v %v", out, ok)
	}
	if _, ok := st.EvaluateAll("nope", nil); ok {
		t.Fatal("unknown env evaluated")
	}
	if _, ok := st.Get("production", "nope"); ok {
		t.Fatal("unknown flag found")
	}
}

func TestPutStateInvalidKeyNamesOffender(t *testing.T) {
	st, _ := testStore(t)
	err := st.PutState(bg, "production", "Bad Flag", State{})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Bad Flag") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigJSONIsSharedPerView(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutProject(bg, Project{Key: "other", Name: "Other"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "a", Project: "default"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "b", Project: "other"}))
	first := map[string]*byte{}
	for name, projects := range map[string][]string{"all": nil, "default": {"default"}, "other": {"other"}} {
		got := make([][]byte, 50)
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() { got[i], _ = st.ConfigJSON("production", projects) })
		}
		wg.Wait()
		cfg, _ := st.Config("production", projects)
		want, err := json.Marshal(cfg)
		mustNil(t, err)
		for _, b := range got {
			if string(b) != string(want) {
				t.Fatalf("%s: %s, want %s", name, b, want)
			}
			if &b[0] != &got[0][0] {
				t.Fatalf("%s: two callers got separate copies", name)
			}
		}
		first[name] = &got[0][0]
	}
	mustNil(t, st.PutState(bg, "production", "a", State{Enabled: true, Default: json.RawMessage(`true`)}))
	b, err := st.ConfigJSON("production", nil)
	mustNil(t, err)
	if &b[0] == first["all"] || !strings.Contains(string(b), `"enabled":true`) {
		t.Fatalf("stale config after a write: %s", b)
	}
	if _, err := st.ConfigJSON("nope", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown environment: %v", err)
	}
}
