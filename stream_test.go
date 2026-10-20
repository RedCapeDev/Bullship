package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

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

func readEvent(t *testing.T, r *bufio.Reader) (event, data string, err error) {
	t.Helper()
	type result struct {
		event, data string
		err         error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		for {
			line, e := r.ReadString('\n')
			if e != nil {
				res.err = e
				break
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if res.event != "" || res.data != "" {
					break
				}
				continue
			}
			switch {
			case strings.HasPrefix(line, ":"):
			case strings.HasPrefix(line, "event: "):
				res.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				res.data = strings.TrimPrefix(line, "data: ")
			}
		}
		done <- res
	}()
	select {
	case res := <-done:
		return res.event, res.data, res.err
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream event")
		return "", "", nil
	}
}

func openStream(t *testing.T, srv *httptest.Server, env, ctxJSON string) (*http.Response, *bufio.Reader, context.CancelFunc) {
	t.Helper()
	u := srv.URL + "/api/environments/" + env + "/stream"
	if ctxJSON != "" {
		u += "?context=" + url.QueryEscape(ctxJSON)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	res, err := srv.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	return res, bufio.NewReader(res.Body), cancel
}

// noEvent asserts that nothing arrives on r within d.
func noEvent(t *testing.T, r *bufio.Reader, d time.Duration) {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		line, _ := r.ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		t.Fatalf("unexpected stream output %q", line)
	case <-time.After(d):
	}
}

func TestStreamSendsSnapshotThenUpdate(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, r, cancel := openStream(t, srv, "production", `{"country":"PL"}`)
	defer cancel()
	if ev, data, _ := readEvent(t, r); ev != "flags" || data != `{"f":false}` {
		t.Fatalf("snapshot %q %q", ev, data)
	}
	put(t, srv, "/api/environments/production/flags/f",
		`{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"in","value":["PL"]}],"value":true}]}`)
	if _, data, _ := readEvent(t, r); data != `{"f":true}` {
		t.Fatalf("update %q", data)
	}
}

func TestStreamIsolatesEnvironments(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, r, cancel := openStream(t, srv, "production", "")
	defer cancel()
	readEvent(t, r)
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`)
	noEvent(t, r, 200*time.Millisecond)
}

func TestStreamIsolatesEnvironmentsDeliversOwn(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, r, cancel := openStream(t, srv, "production", "")
	defer cancel()
	readEvent(t, r)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if _, data, _ := readEvent(t, r); data != `{"f":true}` {
		t.Fatalf("update %q", data)
	}
}

func TestStreamDropsDeletedFlag(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	_, r, cancel := openStream(t, srv, "production", "")
	defer cancel()
	if _, data, _ := readEvent(t, r); data != `{"f":true}` {
		t.Fatalf("snapshot %q", data)
	}
	if code, _ := do(t, srv, "DELETE", "/api/flags/f", ""); code/100 != 2 {
		t.Fatalf("delete flag: %d", code)
	}
	if _, data, _ := readEvent(t, r); data != `{}` {
		t.Fatalf("after delete %q", data)
	}
}

func TestStreamEndsWhenEnvDeleted(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	_, r, cancel := openStream(t, srv, "staging", "")
	defer cancel()
	readEvent(t, r)
	if code, _ := do(t, srv, "DELETE", "/api/environments/staging", ""); code/100 != 2 {
		t.Fatalf("delete env: %d", code)
	}
	if _, _, err := readEvent(t, r); err != io.EOF {
		t.Fatalf("err = %v, want io.EOF", err)
	}
}

func TestStreamErrors(t *testing.T) {
	_, srv := newTestApp(t)
	for _, c := range []struct {
		env, ctx string
		want     int
	}{
		{"nope", "", 404},
		{"production", `[1]`, 400},
		{"production", `nope`, 400},
		{"production", `null`, 400},
		{"production", "", 200},
	} {
		res, _, cancel := openStream(t, srv, c.env, c.ctx)
		if res.StatusCode != c.want {
			t.Errorf("env=%s ctx=%q: status %d, want %d", c.env, c.ctx, res.StatusCode, c.want)
		}
		cancel()
	}
}

func TestStreamUnsubscribesOnDisconnect(t *testing.T) {
	app, srv := newTestApp(t)
	_, r, cancel := openStream(t, srv, "production", "")
	readEvent(t, r)
	if n := app.store.broker.Len("production"); n != 1 {
		t.Fatalf("Len = %d, want 1", n)
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for app.store.broker.Len("production") != 0 {
		if time.Now().After(deadline) {
			t.Fatal("subscription leaked after disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamHeadersAndHeartbeat(t *testing.T) {
	app, _ := newTestApp(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/environments/{env}/stream", streamHandler(app.store, 20*time.Millisecond))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, r, cancel := openStream(t, srv, "production", "")
	defer cancel()
	for k, v := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"X-Accel-Buffering": "no",
	} {
		if got := res.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	readEvent(t, r) // snapshot
	done := make(chan string, 1)
	go func() {
		for {
			line, err := r.ReadString('\n')
			if err != nil || strings.HasPrefix(line, ": ping") {
				done <- line
				return
			}
		}
	}()
	select {
	case line := <-done:
		if !strings.HasPrefix(line, ": ping") {
			t.Fatalf("got %q, want heartbeat", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no heartbeat")
	}
}
