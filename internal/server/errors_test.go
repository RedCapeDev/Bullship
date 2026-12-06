package server

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/store"
)

func TestReplyStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, 200},
		{fmt.Errorf("%w: bad key", store.ErrInvalid), 400},
		{fmt.Errorf("%w: flag x", store.ErrNotFound), 404},
		{fmt.Errorf("%w: last env", store.ErrConflict), 409},
		{errors.New("disk on fire"), 500},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		reply(w, map[string]bool{"ok": true}, c.err)
		if w.Code != c.want {
			t.Errorf("%v: got %d, want %d", c.err, w.Code, c.want)
		}
		// A 500 must not carry the cause to the client: it can hold SQLite text.
		if c.want == 500 && strings.Contains(w.Body.String(), "disk on fire") {
			t.Errorf("500 body leaks the cause: %q", w.Body.String())
		}
	}
}

func TestValidKey(t *testing.T) {
	good := []string{"a", "new-checkout", "v1.2_x", strings.Repeat("a", 64)}
	bad := []string{"", "Upper", "has space", "a/b", strings.Repeat("a", 65), "ü"}
	for _, k := range good {
		if !store.ValidKey(k) {
			t.Errorf("%q should be valid", k)
		}
	}
	for _, k := range bad {
		if store.ValidKey(k) {
			t.Errorf("%q should be invalid", k)
		}
	}
}

func TestDecode(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	try := func(s string) (body, error) {
		var b body
		r := httptest.NewRequest("PUT", "/", strings.NewReader(s))
		return b, decode(httptest.NewRecorder(), r, &b)
	}
	if b, err := try(`{"name":"x"}`); err != nil || b.Name != "x" {
		t.Fatalf("got %+v, %v", b, err)
	}
	if b, err := try(``); err != nil || b.Name != "" {
		t.Fatalf("empty body: %+v, %v", b, err)
	}
	if _, err := try(`{nope`); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("malformed: %v", err)
	}
	big := `{"name":"` + strings.Repeat("a", 1<<20) + `"}`
	if _, err := try(big); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("oversize: %v", err)
	}
	if _, err := try(`{"name":5}`); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("type error: %v", err)
	}
	if _, err := try(`{"name":"a"} {"name":"b"}`); err != nil {
		t.Fatalf("first value only: %v", err)
	}
}
