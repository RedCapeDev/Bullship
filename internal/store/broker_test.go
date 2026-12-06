package store

import "testing"

func TestBrokerCoalesces(t *testing.T) {
	b := NewBroker()
	ch, cancel, _ := b.Subscribe("production")
	defer cancel()
	b.Publish("production")
	b.Publish("production")
	b.Publish("production")
	if len(ch) != 1 {
		t.Fatalf("pending signals = %d, want 1", len(ch))
	}
}

func TestBrokerIsolatesEnvs(t *testing.T) {
	b := NewBroker()
	prod, c1, _ := b.Subscribe("production")
	defer c1()
	stg, c2, _ := b.Subscribe("staging")
	defer c2()
	b.Publish("staging")
	if len(prod) != 0 || len(stg) != 1 {
		t.Fatalf("prod=%d stg=%d, want 0/1", len(prod), len(stg))
	}
	b.PublishAll()
	if len(prod) != 1 {
		t.Fatal("PublishAll did not reach production")
	}
}

func TestBrokerCancelAndClose(t *testing.T) {
	b := NewBroker()
	ch, cancel, _ := b.Subscribe("staging")
	b.CloseEnv("staging")
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed by CloseEnv")
	}
	cancel() // after CloseEnv: must not panic
	cancel() // idempotent
	if n := b.Len("staging"); n != 0 {
		t.Fatalf("Len = %d, want 0", n)
	}
	_, cancel2, _ := b.Subscribe("staging")
	cancel2()
	b.Publish("staging") // no subscribers: must not panic
	if n := b.Len("staging"); n != 0 {
		t.Fatalf("Len after cancel = %d, want 0", n)
	}
}
