package store

import "sync"

// Broker fans out coalescing wake-up signals per environment. Publish never blocks,
// so flag writers are independent of slow stream clients.
// ponytail: one goroutine + channel per connected client; fine for thousands, move to fan-out workers beyond that.
type Broker struct {
	mu     sync.Mutex
	subs   map[string]map[chan struct{}]struct{}
	n      int // subscribers across all environments
	Max    int // open streams allowed at one time; 0: no cap. Set once, before the first Subscribe.
	closed bool
}

// NewBroker returns a broker with no subscribers and no cap.
func NewBroker() *Broker {
	return &Broker{subs: map[string]map[chan struct{}]struct{}{}}
}

// Subscribe returns a buffer-1 signal channel for env and an idempotent cancel.
// The channel is closed only by CloseEnv, Kick and Close, never by cancel.
// ok is false when the broker already holds Max subscribers.
// ponytail: one cap for all keys, so one client key can use it all; cap per key
// (or rate-limit at the ingress) when tenants must be isolated from each other.
func (b *Broker) Subscribe(env string) (_ <-chan struct{}, cancel func(), ok bool) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}, true
	}
	if b.Max > 0 && b.n >= b.Max {
		b.mu.Unlock()
		return nil, func() {}, false
	}
	b.n++
	if b.subs[env] == nil {
		b.subs[env] = map[chan struct{}]struct{}{}
	}
	b.subs[env][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		// The channel is gone already after CloseEnv or Kick, which also took it off the count.
		if _, ok := b.subs[env][ch]; ok {
			delete(b.subs[env], ch)
			b.n--
			if len(b.subs[env]) == 0 {
				delete(b.subs, env)
			}
		}
		b.mu.Unlock()
	}, true
}

func (b *Broker) Publish(env string) {
	b.mu.Lock()
	wake(b.subs[env])
	b.mu.Unlock()
}

func (b *Broker) PublishAll() {
	b.mu.Lock()
	for _, m := range b.subs {
		wake(m)
	}
	b.mu.Unlock()
}

// wake sends a coalescing signal to every subscriber in m.
func wake(m map[chan struct{}]struct{}) {
	for ch := range m {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// CloseEnv closes and forgets every subscriber channel of env.
func (b *Broker) CloseEnv(env string) {
	b.mu.Lock()
	for ch := range b.subs[env] {
		close(ch)
	}
	b.n -= len(b.subs[env])
	delete(b.subs, env)
	b.mu.Unlock()
}

// Kick ends every open stream; clients reconnect and authenticate again.
// Revoking a key calls it, because a stream is authenticated only when it opens.
func (b *Broker) Kick() {
	b.mu.Lock()
	for _, m := range b.subs {
		for ch := range m {
			close(ch)
		}
	}
	b.subs = map[string]map[chan struct{}]struct{}{}
	b.n = 0
	b.mu.Unlock()
}

// Close ends every stream for good: later Subscribe calls get a closed channel.
// Shutdown needs it: http.Server.Shutdown waits for handlers to return, and a
// stream handler never returns by itself.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.Kick()
}

func (b *Broker) Len(env string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[env])
}

// Total is the number of open streams across all environments.
func (b *Broker) Total() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.n
}
