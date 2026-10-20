package main

import "sync"

// Broker fans out coalescing wake-up signals per environment. Publish never blocks,
// so flag writers are independent of slow stream clients.
// ponytail: one goroutine + channel per connected client; fine for thousands, move to fan-out workers beyond that.
type Broker struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func newBroker() *Broker {
	return &Broker{subs: map[string]map[chan struct{}]struct{}{}}
}

// Subscribe returns a buffer-1 signal channel for env and an idempotent cancel.
// The channel is closed only by CloseEnv, never by cancel.
func (b *Broker) Subscribe(env string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.subs[env] == nil {
		b.subs[env] = map[chan struct{}]struct{}{}
	}
	b.subs[env][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if m := b.subs[env]; m != nil {
			delete(m, ch)
			if len(m) == 0 {
				delete(b.subs, env)
			}
		}
	}
}

func (b *Broker) Publish(env string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	signal(b.subs[env])
}

func (b *Broker) PublishAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range b.subs {
		signal(m)
	}
}

func signal(m map[chan struct{}]struct{}) {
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
	defer b.mu.Unlock()
	for ch := range b.subs[env] {
		close(ch)
	}
	delete(b.subs, env)
}

func (b *Broker) Len(env string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[env])
}
