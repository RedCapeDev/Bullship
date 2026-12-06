package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"
)

// Wrap with fmt.Errorf("%w: detail", ErrX); reply maps them to 400/404/409.
var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

var keyRE = regexp.MustCompile("^[a-z0-9._-]{1,64}$")

func validKey(s string) bool { return keyRE.MatchString(s) }

// reply writes v as JSON, or err as plain text with the status its sentinel maps to.
func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrInvalid):
			code = http.StatusBadRequest
		case errors.Is(err, ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, ErrConflict):
			code = http.StatusConflict
		case errors.Is(err, ErrUnauthorized):
			code = http.StatusUnauthorized
		case errors.Is(err, ErrForbidden):
			code = http.StatusForbidden
		}
		if code == http.StatusInternalServerError {
			// The cause can hold SQLite text: it goes to the log, not to the client.
			slog.Error("internal error", "err", err)
			err = errors.New("internal error")
		}
		http.Error(w, err.Error(), code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// decode reads the first JSON value of the body (max 1 MiB) into v.
// An empty body is valid and leaves v untouched.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	// The body must arrive within 30 s, or a slow sender holds the connection forever.
	// The deadline is cleared afterwards so that it cannot cancel a slow handler.
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(30 * time.Second))
	defer rc.SetReadDeadline(time.Time{})
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v)
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrInvalid, err)
}
