// Package store keeps the flag data: SQLite is the durable copy, and every read
// is served from memory. It also holds the broker that wakes the streams.
package store

import (
	"errors"
	"regexp"
)

// Wrap with fmt.Errorf("%w: detail", ErrX); the HTTP layer maps them to 400/404/409.
var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

var keyRE = regexp.MustCompile("^[a-z0-9._-]{1,64}$")

// ValidKey reports whether s can be the key of a flag, environment or project.
func ValidKey(s string) bool { return keyRE.MatchString(s) }
