package server

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
)

func TestStorePublishesOnWrites(t *testing.T) {
	app, srv := newTestApp(t)
	st := app.store
	prod, c1, _ := st.Broker.Subscribe("production")
	defer c1()
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	stg, c2, _ := st.Broker.Subscribe("staging")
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
	ch, cancel, _ := app.store.Broker.Subscribe("production")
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

// The SDKs send the context in a header, so user attributes stay out of URL logs.
func TestStreamContextFromHeader(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f",
		`{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"in","value":["PL"]}],"value":true}]}`)
	hdr := map[string]string{"Bullship-Context": base64.StdEncoding.EncodeToString([]byte(`{"country":"PL"}`))}
	// The header wins over a context in the query.
	res := rawReq(t, srv, "GET", "/api/environments/production/stream?context="+url.QueryEscape(`{"country":"DE"}`), testAdminToken, hdr)
	defer res.Body.Close()
	if ev, data, _ := readEvent(t, bufio.NewReader(res.Body)); ev != "flags" || data != `{"f":true}` {
		t.Fatalf("%q %q", ev, data)
	}
	bad := rawReq(t, srv, "GET", "/api/environments/production/stream", testAdminToken, map[string]string{"Bullship-Context": "{not base64}"})
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatalf("a header that is not base64: %d", bad.StatusCode)
	}
	// The size limit applies to the decoded context.
	big := base64.StdEncoding.EncodeToString([]byte(`{"a":"` + strings.Repeat("x", maxStreamContext) + `"}`))
	tooBig := rawReq(t, srv, "GET", "/api/environments/production/stream", testAdminToken, map[string]string{"Bullship-Context": big})
	tooBig.Body.Close()
	if tooBig.StatusCode != 400 {
		t.Fatalf("a context over the limit: %d", tooBig.StatusCode)
	}
	// A header over the limit is fine when its decoded context is not.
	fits := base64.StdEncoding.EncodeToString([]byte(`{"a":"` + strings.Repeat("x", maxStreamContext*7/8) + `"}`))
	ok := rawReq(t, srv, "GET", "/api/environments/production/stream", testAdminToken, map[string]string{"Bullship-Context": fits})
	ok.Body.Close()
	if len(fits) <= maxStreamContext || ok.StatusCode != 200 {
		t.Fatalf("a context under the limit, header %d bytes: %d", len(fits), ok.StatusCode)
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
	if n := app.store.Broker.Len("production"); n != 1 {
		t.Fatalf("Len = %d, want 1", n)
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for app.store.Broker.Len("production") != 0 {
		if time.Now().After(deadline) {
			t.Fatal("subscription leaked after disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamHeadersAndHeartbeat(t *testing.T) {
	app, _ := newTestApp(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/environments/{env}/stream", app.streamHandler(20*time.Millisecond))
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

func TestConfigRoute(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	code, body := doAs(t, srv, server, "GET", "/api/environments/production/config", "")
	var c eval.Config
	json.Unmarshal([]byte(body), &c)
	if code != 200 || c.Version < 1 || !c.Flags["f"].Enabled {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := doAs(t, srv, client, "GET", "/api/environments/production/config", ""); code != 403 {
		t.Fatal(code)
	}
	if code, _ := do(t, srv, "GET", "/api/environments/nope/config", ""); code != 404 {
		t.Fatal(code)
	}
}

func TestConfigScopedToKeyProjects(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/a", `{"name":"A"}`)
	put(t, srv, "/api/projects/b", `{"name":"B"}`)
	put(t, srv, "/api/flags/fa", `{"project":"a"}`)
	put(t, srv, "/api/flags/fb", `{"project":"b"}`)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production","projects":["a"]}`)
	code, body := doAs(t, srv, server, "GET", "/api/environments/production/config", "")
	var c eval.Config
	json.Unmarshal([]byte(body), &c)
	if code != 200 || len(c.Flags) != 1 {
		t.Fatalf("%d %s", code, body)
	}
	if _, ok := c.Flags["fa"]; !ok {
		t.Fatalf("%d %s", code, body)
	}
}

func TestConfigStreamSnapshotThenUpdate(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	r, cancel := openSSE(t, srv, "/api/environments/production/config/stream", server)
	defer cancel()
	ev, data, err := readEvent(t, r)
	if err != nil || ev != "config" {
		t.Fatalf("%q %q %v", ev, data, err)
	}
	var c1 eval.Config
	json.Unmarshal([]byte(data), &c1)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	ev, data, err = readEvent(t, r)
	if err != nil || ev != "config" {
		t.Fatalf("%q %q %v", ev, data, err)
	}
	var c2 eval.Config
	json.Unmarshal([]byte(data), &c2)
	if c2.Version <= c1.Version || !c2.Flags["f"].Enabled {
		t.Fatalf("version %d -> %d, enabled %v", c1.Version, c2.Version, c2.Flags["f"].Enabled)
	}
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	if code, _ := doAs(t, srv, client, "GET", "/api/environments/production/config/stream", ""); code != 403 {
		t.Fatal(code)
	}
}

var loadValue = regexp.MustCompile(`"v(\d+)"`)

func followUntil(ctx context.Context, srv *httptest.Server, path, token string, last int, connected func()) error {
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := srv.Client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, res.StatusCode)
	}
	seen := -1
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		m := loadValue.FindStringSubmatch(lines.Text())
		if m == nil {
			continue
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			return err
		}
		if v < seen {
			return fmt.Errorf("%s: value %d came after %d", path, v, seen)
		}
		if seen < 0 {
			connected()
		}
		seen = v
		if v == last {
			return nil
		}
	}
	return fmt.Errorf("%s: stream ended at value %d of %d: %w", path, seen, last, errors.Join(lines.Err(), ctx.Err()))
}

func openStalledStream(t *testing.T, srv *httptest.Server, path, token string) {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	mustNil(t, err)
	t.Cleanup(func() { conn.Close() })
	mustNil(t, conn.(*net.TCPConn).SetReadBuffer(4096))
	_, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", path, token)
	mustNil(t, err)
}

func waitForStreams(t *testing.T, app *App, want int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for app.store.Broker.Total() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%d open streams, want %d", app.store.Broker.Total(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamsUnderLoad(t *testing.T) {
	const clients, churners, writes = 200, 20, 30
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"project":"default"}`)
	setValue := func(v int) {
		put(t, srv, "/api/environments/production/flags/f", fmt.Sprintf(`{"enabled":true,"default":"v%d"}`, v))
	}
	setValue(0)
	put(t, srv, "/api/projects/big", `{"name":"Big"}`)
	big := strings.Repeat("x", 1<<20-1024)
	for i := range 12 {
		put(t, srv, fmt.Sprintf("/api/flags/big%d", i), `{"project":"big"}`)
		put(t, srv, fmt.Sprintf("/api/environments/production/flags/big%d", i), fmt.Sprintf(`{"enabled":true,"default":%q}`, big))
	}
	key := mkKey(t, srv, `{"name":"load","type":"server","env":"production","projects":["default"]}`)
	stalledKey := mkKey(t, srv, `{"name":"stalled","type":"server","env":"production","projects":["big"]}`)
	paths := []string{"/api/environments/production/stream", "/api/environments/production/config/stream"}

	openStalledStream(t, srv, paths[1], stalledKey)
	waitForStreams(t, app, 1)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	results := make(chan error, clients)
	var connected, churning sync.WaitGroup
	connected.Add(clients)
	for i := range clients {
		go func() {
			once := sync.OnceFunc(connected.Done)
			defer once()
			results <- followUntil(ctx, srv, paths[i%2], key, writes, once)
		}()
	}
	connected.Wait()

	churnCtx, stopChurn := context.WithCancel(ctx)
	defer stopChurn()
	for i := range churners {
		churning.Go(func() {
			for churnCtx.Err() == nil {
				one, drop := context.WithCancel(churnCtx)
				err := followUntil(one, srv, paths[i%2], key, writes+1, drop)
				drop()
				if !errors.Is(err, context.Canceled) {
					t.Errorf("client that disconnects: %v", err)
					return
				}
			}
		})
	}
	for v := 1; v <= writes; v++ {
		setValue(v)
	}
	for range clients {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	stopChurn()
	churning.Wait()
	waitForStreams(t, app, 0)
}
