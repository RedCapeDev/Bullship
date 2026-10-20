package main

import "testing"

func TestBrokerCoalesces(t *testing.T) {
	b := newBroker()
	ch, cancel := b.Subscribe("production")
	defer cancel()
	b.Publish("production")
	b.Publish("production")
	b.Publish("production")
	if len(ch) != 1 {
		t.Fatalf("pending signals = %d, want 1", len(ch))
	}
}

func TestBrokerIsolatesEnvs(t *testing.T) {
	b := newBroker()
	prod, c1 := b.Subscribe("production")
	defer c1()
	stg, c2 := b.Subscribe("staging")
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
	b := newBroker()
	ch, cancel := b.Subscribe("staging")
	b.CloseEnv("staging")
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed by CloseEnv")
	}
	cancel() // after CloseEnv: must not panic
	cancel() // idempotent
	if n := b.Len("staging"); n != 0 {
		t.Fatalf("Len = %d, want 0", n)
	}
	_, cancel2 := b.Subscribe("staging")
	cancel2()
	b.Publish("staging") // no subscribers: must not panic
	if n := b.Len("staging"); n != 0 {
		t.Fatalf("Len after cancel = %d, want 0", n)
	}
}

func TestStorePublishesOnWrites(t *testing.T) {
	app, srv := newTestApp(t)
	st := app.store
	prod, c1 := st.broker.Subscribe("production")
	defer c1()
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	stg, c2 := st.broker.Subscribe("staging")
	defer c2()
	if len(prod) != 0 || len(stg) != 0 {
		t.Fatal("PutEnv must not publish")
	}

	put(t, srv, "/api/flags/f", `{"description":"x"}`) // definition put → PublishAll
	if len(prod) != 1 || len(stg) != 1 {
		t.Fatalf("PutFlag: prod=%d stg=%d, want 1/1", len(prod), len(stg))
	}
	<-prod
	<-stg

	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if len(prod) != 1 || len(stg) != 0 {
		t.Fatalf("PutState: prod=%d stg=%d, want 1/0", len(prod), len(stg))
	}
	<-prod

	if code, _ := do(t, srv, "DELETE", "/api/flags/f", ""); code/100 != 2 {
		t.Fatalf("delete flag: %d", code)
	}
	if len(prod) != 1 || len(stg) != 1 {
		t.Fatal("DeleteFlag did not PublishAll")
	}
	<-prod
	<-stg

	if code, _ := do(t, srv, "DELETE", "/api/environments/staging", ""); code/100 != 2 {
		t.Fatalf("delete env: %d", code)
	}
	if _, ok := <-stg; ok {
		t.Fatal("DeleteEnv did not close staging subscribers")
	}
	if len(prod) != 0 {
		t.Fatal("DeleteEnv must not signal other envs")
	}
}

func TestStoreFailedWritePublishesNothing(t *testing.T) {
	app, srv := newTestApp(t)
	ch, cancel := app.store.broker.Subscribe("production")
	defer cancel()
	if code, _ := do(t, srv, "PUT", "/api/environments/production/flags/missing", `{"enabled":true,"default":true}`); code/100 == 2 {
		t.Fatalf("state write for unknown flag succeeded: %d", code)
	}
	if len(ch) != 0 {
		t.Fatal("failed write published")
	}
}
