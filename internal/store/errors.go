// Package store keeps the flag data: SQLite is the durable copy, and every read
// is served from memory. It also holds the broker that wakes the streams.
package store

import (
	"errors"
	"regexp"
)

var (
	ErrInvalid            = errors.New("invalid")
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("conflict")
	ErrPreconditionFailed = errors.New("precondition failed")
	ErrOutcomeStored      = errors.New("the outcome is stored")
)

var keyRE = regexp.MustCompile("^[a-z0-9._-]{1,64}$")

// ValidKey reports whether s can be the key of a flag, environment or project.
func ValidKey(s string) bool { return keyRE.MatchString(s) }
