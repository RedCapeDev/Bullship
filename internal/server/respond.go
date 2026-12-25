package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

const replyWriteTimeout = 30 * time.Second

// reply writes v as JSON, or err as plain text with the status its sentinel maps to.
func reply(w http.ResponseWriter, v any, err error) {
	// An answer can hold a new API key or the flag configuration: no cache keeps it.
	w.Header().Set("Cache-Control", "no-store")
	// The server has no WriteTimeout, because that would cut a stream. Without a
	// deadline here a client that stops reading holds the goroutine and the answer.
	// It is cleared afterwards: the connection can carry a stream next.
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Now().Add(replyWriteTimeout))
	defer rc.SetWriteDeadline(time.Time{})
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, store.ErrInvalid):
			code = http.StatusBadRequest
		case errors.Is(err, store.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, store.ErrConflict):
			code = http.StatusConflict
		case errors.Is(err, store.ErrPreconditionFailed):
			code = http.StatusPreconditionFailed
		case errors.Is(err, auth.ErrUnauthorized):
			code = http.StatusUnauthorized
		case errors.Is(err, auth.ErrForbidden):
			code = http.StatusForbidden
		case errors.Is(err, auth.ErrTooManyAttempts):
			code = http.StatusTooManyRequests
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
	return fmt.Errorf("%w: %v", store.ErrInvalid, err)
}
