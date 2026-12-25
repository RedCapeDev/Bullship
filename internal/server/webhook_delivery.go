package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/redcapedev/bullship/internal/audit"
	"github.com/redcapedev/bullship/internal/outbound"
)

const (
	webhookTimeout      = 10 * time.Second
	webhookPoll         = time.Second
	webhookHold         = 15 * time.Second
	webhookParallel     = 4
	webhookBatch        = 50
	webhookBatchBytes   = 1 << 20
	webhookMaxBehind    = 10_000
	webhookFirstWait    = 5 * time.Second
	webhookMaxWait      = 15 * time.Minute
	webhookGiveUp       = 24 * time.Hour
	webhookGiveUpAfter  = 4
	webhookAnswerLimit  = 4 << 10
	webhookSlackLines   = 20
	webhookSlackLineMax = 200
)

type webhookDispatcher struct {
	app    *App
	client *http.Client
	ctx    context.Context
	cancel context.CancelFunc
	now    func() time.Time
	wake   chan struct{}
	done   chan struct{}
}

func (a *App) startWebhooks() *webhookDispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	d := &webhookDispatcher{
		app: a, client: outbound.NoRedirectClient(webhookTimeout), ctx: ctx, cancel: cancel, now: time.Now,
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *webhookDispatcher) stop() {
	d.cancel()
	<-d.done
	d.client.CloseIdleConnections()
}

func (d *webhookDispatcher) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

type delivered struct {
	key string
	err error
}

func (d *webhookDispatcher) run() {
	defer close(d.done)
	ticker := time.NewTicker(webhookPoll)
	defer ticker.Stop()
	finished := make(chan delivered, webhookParallel)
	busy := map[string]bool{}
	held := map[string]time.Time{}
	turn := map[string]uint64{}
	var turns uint64
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-d.ctx.Done():
			return
		case r := <-finished:
			delete(busy, r.key)
			if r.err != nil && d.ctx.Err() == nil {
				held[r.key] = time.Now().Add(webhookHold)
				slog.Error("webhook", "webhook", r.key, "err", r.err)
			}
		case <-d.wake:
		case <-ticker.C:
		}
		if len(busy) >= webhookParallel {
			continue
		}
		due, err := d.due()
		if err != nil {
			if d.ctx.Err() == nil {
				slog.Error("webhooks", "err", err)
			}
			continue
		}
		slices.SortStableFunc(due, func(x, y string) int { return int(turn[x]) - int(turn[y]) })
		for _, key := range due {
			if len(busy) >= webhookParallel {
				break
			}
			if busy[key] || time.Now().Before(held[key]) {
				continue
			}
			busy[key] = true
			turns++
			turn[key] = turns
			wg.Go(func() { finished <- delivered{key, d.deliver(key)} })
		}
	}
}

func (d *webhookDispatcher) due() ([]string, error) {
	rows, err := d.app.db.QueryContext(d.ctx, `SELECT key,next_attempt_at FROM webhooks
		WHERE enabled=1 AND (failures>0 OR cursor < (`+newestEventID+`)) ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	var next []sql.NullInt64
	for rows.Next() {
		var key string
		var at sql.NullInt64
		if err := rows.Scan(&key, &at); err != nil {
			return nil, err
		}
		keys, next = append(keys, key), append(next, at)
	}
	if err := rows.Err(); err != nil || len(keys) == 0 {
		return nil, err
	}
	now := d.now().UnixMilli()
	due := keys[:0]
	for i, key := range keys {
		if !next[i].Valid || next[i].Int64 <= now {
			due = append(due, key)
		}
	}
	return due, nil
}

type webhookActor struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type webhookEvent struct {
	ID      int64           `json:"id"`
	At      time.Time       `json:"at"`
	Type    string          `json:"type"`
	Project string          `json:"project"`
	Env     string          `json:"env"`
	Flag    string          `json:"flag"`
	Target  string          `json:"target"`
	Actor   webhookActor    `json:"actor"`
	Before  json.RawMessage `json:"before,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

var webhookDetailTypes = []string{"flag.", "state.", "env.", "project.", "segment.", "cr.", "release_template.", "release.", "experiment."}

var webhookOutcomeTypes = []string{"action.run", "run.finished"}

func noEmail(s string) string {
	if strings.Contains(s, "@") {
		return ""
	}
	return s
}

func (e webhookEvent) hasDetails() bool {
	return slices.Contains(webhookOutcomeTypes, e.Type) ||
		slices.ContainsFunc(webhookDetailTypes, func(prefix string) bool { return strings.HasPrefix(e.Type, prefix) })
}

func (e webhookEvent) outcome() string {
	if !slices.Contains(webhookOutcomeTypes, e.Type) {
		return ""
	}
	var data struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return ""
	}
	return data.Status
}

func placeholders(values []string, args []any) (string, []any) {
	for _, v := range values {
		args = append(args, v)
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(values)), ","), args
}

func (d *webhookDispatcher) events(h webhookRow, newest int64) ([]webhookEvent, int64, error) {
	where := `id > ? AND id <= ? AND type NOT LIKE 'webhook.%'`
	args := []any{h.cursor, newest}
	for _, filter := range []struct {
		column string
		values []string
	}{{"type", h.Events}, {"project", h.Projects}} {
		if len(filter.values) > 0 {
			var marks string
			marks, args = placeholders(filter.values, args)
			where += " AND +" + filter.column + " IN (" + marks + ")"
		}
	}
	rows, err := d.app.db.QueryContext(d.ctx, `SELECT id,at,type,project,env,flag,target,actor_type,actor_id,actor_name,before_state,data
		FROM events WHERE `+where+` ORDER BY id LIMIT ?`, append(args, webhookBatch)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []webhookEvent
	size := 0
	for rows.Next() {
		var e webhookEvent
		var at int64
		var before, data sql.NullString
		if err := rows.Scan(&e.ID, &at, &e.Type, &e.Project, &e.Env, &e.Flag, &e.Target,
			&e.Actor.Type, &e.Actor.ID, &e.Actor.Name, &before, &data); err != nil {
			return nil, 0, err
		}
		e.At = time.UnixMilli(at).UTC()
		e.Target, e.Actor.ID, e.Actor.Name = noEmail(e.Target), noEmail(e.Actor.ID), noEmail(e.Actor.Name)
		if e.hasDetails() {
			if before.Valid && json.Valid([]byte(before.String)) {
				e.Before = json.RawMessage(before.String)
			}
			if data.Valid && json.Valid([]byte(data.String)) {
				e.Data = json.RawMessage(data.String)
			}
		}
		size += len(e.Before) + len(e.Data)
		if len(out) > 0 && size > webhookBatchBytes {
			return out, out[len(out)-1].ID, nil
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == webhookBatch {
		return out, out[len(out)-1].ID, nil
	}
	return out, newest, nil
}

func (d *webhookDispatcher) skipAhead(h *webhookRow, newest int64) error {
	if newest-h.cursor <= webhookMaxBehind {
		return nil
	}
	var from int64
	err := d.app.db.QueryRowContext(d.ctx, `SELECT id FROM events WHERE id <= ? ORDER BY id DESC LIMIT 1 OFFSET ?`,
		newest, webhookMaxBehind).Scan(&from)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && from <= h.cursor) {
		return nil
	}
	if err != nil {
		return err
	}
	var skipped int64
	if err := d.app.db.QueryRowContext(d.ctx, `SELECT count(*) FROM events WHERE id > ? AND id <= ?`, h.cursor, from).Scan(&skipped); err != nil {
		return err
	}
	err = d.app.withTx(d.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(d.ctx, `UPDATE webhooks SET cursor=?,skipped=skipped+? WHERE key=? AND revision=?`,
			from, skipped, h.Key, h.revision)
		return err
	})
	h.cursor = from
	return err
}

func (d *webhookDispatcher) deliver(key string) (err error) {
	var sent, accepted bool
	defer func() {
		if (sent || err != nil) && d.ctx.Err() == nil {
			d.app.ops.countWork(workWebhook, accepted && err == nil)
		}
	}()
	h, err := scanWebhook(d.app.db.QueryRowContext(d.ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE key=?`, key))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !h.Enabled) {
		return nil
	}
	if err != nil {
		return err
	}
	var newest int64
	if err := d.app.db.QueryRowContext(d.ctx, newestEventID).Scan(&newest); err != nil {
		return err
	}
	if err := d.skipAhead(&h, newest); err != nil {
		return err
	}
	events, cursor, err := d.events(h, newest)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return d.app.withTx(d.ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(d.ctx, `UPDATE webhooks SET cursor=?,failures=0,failing_since=NULL,next_attempt_at=NULL
				WHERE key=? AND revision=?`, max(cursor, h.cursor), h.Key, h.revision)
			return err
		})
	}
	body, err := webhookBody(h, events)
	if err != nil {
		return err
	}
	failure, retryAfter, err := d.send(d.ctx, h, body)
	if err != nil {
		return err
	}
	sent, accepted = true, failure == ""
	if failure == "" {
		ctx := context.WithoutCancel(d.ctx)
		return d.app.withTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE webhooks SET cursor=?,last_delivery_at=?,failures=0,failing_since=NULL,
				next_attempt_at=NULL,last_error='' WHERE key=? AND revision=?`, cursor, d.now().UnixMilli(), h.Key, h.revision)
			return err
		})
	}
	if d.ctx.Err() != nil {
		return nil
	}
	slog.Warn("webhook delivery failed", "webhook", h.Key, "reason", failure)
	return d.failed(h, failure, retryAfter)
}

func newRevision() int64 { return rand.Int64() }

func webhookWait(failures int, retryAfter time.Duration) time.Duration {
	wait := webhookFirstWait << min(failures-1, 10)
	if wait > webhookMaxWait {
		wait = webhookMaxWait
	}
	wait += rand.N(wait/4 + 1)
	return min(max(wait, retryAfter), webhookMaxWait)
}

func (d *webhookDispatcher) failed(h webhookRow, failure string, retryAfter time.Duration) error {
	now := d.now()
	since := now
	if h.FailingSince != nil {
		since = *h.FailingSince
	}
	enabled := now.Sub(since) < webhookGiveUp || h.failures+1 < webhookGiveUpAfter
	next := now.Add(webhookWait(h.failures+1, retryAfter))
	return d.app.withTx(d.ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(d.ctx, `UPDATE webhooks SET failures=failures+1,failing_since=?,next_attempt_at=?,last_error=?,enabled=?
			WHERE key=? AND revision=?`, since.UnixMilli(), next.UnixMilli(), failure, enabled, h.Key, h.revision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 || enabled {
			return err
		}
		before, err := webhookState(h.Webhook)
		if err != nil {
			return err
		}
		disabled := h.Webhook
		disabled.Enabled = false
		data, err := webhookState(disabled)
		if err != nil {
			return err
		}
		return audit.Record(d.ctx, tx, audit.Event{Type: "webhook.disabled", Target: h.Key, Before: before, Data: data})
	})
}

type webhookPayload struct {
	Webhook string         `json:"webhook"`
	Events  []webhookEvent `json:"events"`
}

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\n", " ", "\r", " ")

func slackLine(e webhookEvent) string {
	parts := []string{e.At.Format("2006-01-02 15:04:05"), e.Type}
	if e.Target != "" {
		parts = append(parts, e.Target)
	}
	if outcome := e.outcome(); outcome != "" {
		parts = append(parts, outcome)
	}
	if e.Actor.Name != "" {
		parts = append(parts, "by "+e.Actor.Name)
	}
	line := []rune(strings.Join(parts, " "))
	if len(line) > webhookSlackLineMax {
		line = append(line[:webhookSlackLineMax], '…')
	}
	return slackEscaper.Replace(string(line))
}

func webhookBody(h webhookRow, events []webhookEvent) ([]byte, error) {
	if h.Format != formatSlack {
		return json.Marshal(webhookPayload{h.Key, events})
	}
	lines := []string{}
	for _, e := range events[:min(len(events), webhookSlackLines)] {
		lines = append(lines, slackLine(e))
	}
	if more := len(events) - webhookSlackLines; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return json.Marshal(map[string]string{"text": strings.Join(lines, "\n")})
}

func signWebhook(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (d *webhookDispatcher) send(ctx context.Context, h webhookRow, body []byte) (failure string, retryAfter time.Duration, err error) {
	delivery, err := randomHex(16)
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return "the URL is not valid", 0, nil
	}
	timestamp := strconv.FormatInt(d.now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Bullship-Webhooks")
	req.Header.Set("X-Bullship-Delivery", delivery)
	req.Header.Set("X-Bullship-Timestamp", timestamp)
	req.Header.Set("X-Bullship-Signature", signWebhook(h.secret, timestamp, body))
	res, err := d.client.Do(req)
	if err != nil {
		return networkFailure(err), 0, nil
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, webhookAnswerLimit))
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return "", 0, nil
	}
	return fmt.Sprintf("the receiver answered %d", res.StatusCode), parseRetryAfter(res.Header.Get("Retry-After"), d.now()), nil
}

func networkFailure(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.Is(err, outbound.ErrNotAllowed):
		return "the address is not allowed"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "the request timed out"
	case errors.As(err, &dns):
		return "the host name could not be resolved"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "the connection was refused"
	case errors.As(err, &cert):
		return "the TLS certificate is not trusted"
	}
	return "network error"
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Duration(min(max(seconds, 0), int64(webhookMaxWait/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return min(max(at.Sub(now), 0), webhookMaxWait)
	}
	return 0
}

func (a *App) testWebhook(ctx context.Context, h webhookRow) (string, error) {
	body, err := webhookBody(h, []webhookEvent{{
		At: a.hooks.now().UTC(), Type: "webhook.test", Target: h.Key, Actor: webhookActor{Type: "system"},
	}})
	if err != nil {
		return "", err
	}
	failure, _, err := a.hooks.send(ctx, h, body)
	return failure, err
}
