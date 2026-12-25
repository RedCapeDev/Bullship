package auth

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"
)

const (
	loginWindow      = 15 * time.Minute
	loginMaxAttempts = 10
	loginMaxTracked  = 10_000
	loginMaxParallel = 4
)

var ErrTooManyAttempts = errors.New("too many attempts")

type ThrottledError struct{ RetryAfter time.Duration }

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("%v: try to sign in again in %v", ErrTooManyAttempts, e.RetryAfter.Truncate(time.Second)+time.Second)
}

func (e *ThrottledError) Unwrap() error { return ErrTooManyAttempts }

type loginAttempts struct {
	count int
	ends  time.Time
}

type loginThrottle struct {
	mu      sync.Mutex
	tracked map[[sha256.Size]byte]loginAttempts
	running map[string]int
}

func newLoginThrottle() loginThrottle {
	return loginThrottle{tracked: map[[sha256.Size]byte]loginAttempts{}, running: map[string]int{}}
}

func loginNetwork(ip string) string {
	if addr, err := netip.ParseAddr(ip); err == nil && addr.Is6() {
		if network, err := addr.Prefix(64); err == nil {
			return network.String()
		}
	}
	return ip
}

func loginKey(email, network string) [sha256.Size]byte {
	return sha256.Sum256([]byte(network + "\x00" + email))
}

func (t *loginThrottle) enter(network string) (leave func(), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running[network] >= loginMaxParallel {
		return nil, &ThrottledError{}
	}
	t.running[network]++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.running[network]--; t.running[network] == 0 {
			delete(t.running, network)
		}
	}, nil
}

func (t *loginThrottle) attempt(key [sha256.Size]byte, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	a, ok := t.tracked[key]
	if !ok || !now.Before(a.ends) {
		if !ok && len(t.tracked) >= loginMaxTracked {
			t.makeRoom(now)
		}
		a = loginAttempts{ends: now.Add(loginWindow)}
	}
	if a.count >= loginMaxAttempts {
		return &ThrottledError{RetryAfter: a.ends.Sub(now)}
	}
	a.count++
	t.tracked[key] = a
	return nil
}

func (t *loginThrottle) makeRoom(now time.Time) {
	var oldest [sha256.Size]byte
	var ends time.Time
	for key, a := range t.tracked {
		if !now.Before(a.ends) {
			delete(t.tracked, key)
		} else if ends.IsZero() || a.ends.Before(ends) {
			oldest, ends = key, a.ends
		}
	}
	if len(t.tracked) >= loginMaxTracked {
		delete(t.tracked, oldest)
	}
}

func (t *loginThrottle) clear(key [sha256.Size]byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.tracked, key)
}
