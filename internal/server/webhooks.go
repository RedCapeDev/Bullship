package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/redcapedev/bullship/internal/audit"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/outbound"
	"github.com/redcapedev/bullship/internal/store"
)

const (
	maxWebhooks         = 20
	maxWebhookURL       = 2000
	maxWebhookProjects  = 100
	webhookSecretPrefix = "bs_whsec_"
)

const (
	formatJSON  = "json"
	formatSlack = "slack"
)

type Webhook struct {
	Key            string     `json:"key"`
	Host           string     `json:"host"`
	Format         string     `json:"format"`
	Events         []string   `json:"events"`
	Projects       []string   `json:"projects"`
	Enabled        bool       `json:"enabled"`
	CreatedAt      time.Time  `json:"created_at"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
	LastError      string     `json:"last_error"`
	FailingSince   *time.Time `json:"failing_since"`
	NextAttemptAt  *time.Time `json:"next_attempt_at"`
	Skipped        int64      `json:"skipped"`
}

type webhookRow struct {
	Webhook
	url      string
	secret   string
	revision int64
	cursor   int64
	failures int
}

type webhookInput struct {
	URL      string   `json:"url"`
	Format   string   `json:"format"`
	Events   []string `json:"events"`
	Projects []string `json:"projects"`
	Enabled  *bool    `json:"enabled"`
}

func webhookEventTypes() []string {
	out := slices.DeleteFunc(slices.Clone(audit.EventTypes), func(t string) bool { return strings.HasPrefix(t, "webhook.") })
	return append(out,
		"pipeline.created", "pipeline.saved", "pipeline.deleted", "run.started", "run.finished", "run.cancelled",
		"step.approved", "step.rejected", "release.promoted", "flag.set_by_pipeline")
}

const webhookColumns = `key,url,secret,format,events,projects,enabled,revision,created_at,cursor,skipped,failures,failing_since,next_attempt_at,last_delivery_at,last_error`

func scanWebhook(row interface{ Scan(...any) error }) (webhookRow, error) {
	var h webhookRow
	var events, projects string
	var created int64
	var failing, next, delivered sql.NullInt64
	if err := row.Scan(&h.Key, &h.url, &h.secret, &h.Format, &events, &projects, &h.Enabled, &h.revision, &created,
		&h.cursor, &h.Skipped, &h.failures, &failing, &next, &delivered, &h.LastError); err != nil {
		return h, err
	}
	if err := json.Unmarshal([]byte(events), &h.Events); err != nil {
		return h, fmt.Errorf("webhook %s events: %w", h.Key, err)
	}
	if err := json.Unmarshal([]byte(projects), &h.Projects); err != nil {
		return h, fmt.Errorf("webhook %s projects: %w", h.Key, err)
	}
	if u, err := url.Parse(h.url); err == nil {
		h.Host = u.Host
	}
	h.CreatedAt = time.UnixMilli(created).UTC()
	h.FailingSince, h.NextAttemptAt, h.LastDeliveryAt = timeFrom(failing), timeFrom(next), timeFrom(delivered)
	return h, nil
}

func timeFrom(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.UnixMilli(v.Int64).UTC()
	return &t
}

func webhookState(h Webhook) (json.RawMessage, error) {
	return json.Marshal(map[string]any{
		"key": h.Key, "host": h.Host, "format": h.Format, "events": h.Events, "projects": h.Projects, "enabled": h.Enabled,
	})
}

func (a *App) webhook(ctx context.Context, key string) (webhookRow, error) {
	h, err := scanWebhook(a.db.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE key=?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return h, fmt.Errorf("%w: webhook %s", store.ErrNotFound, key)
	}
	return h, err
}

func (a *App) Webhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT `+webhookColumns+` FROM webhooks ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		h, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h.Webhook)
	}
	return out, rows.Err()
}

func checkWebhookURL(raw string) error {
	if len(raw) > maxWebhookURL {
		return fmt.Errorf("%w: the URL is longer than %d bytes", store.ErrInvalid, maxWebhookURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return fmt.Errorf("%w: the URL must be a valid http or https URL", store.ErrInvalid)
	}
	if u.User != nil {
		return fmt.Errorf("%w: the URL must not hold a user name or password", store.ErrInvalid)
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && outbound.Blocked(ip) {
		return fmt.Errorf("%w: the address of the URL is not allowed", store.ErrInvalid)
	}
	return nil
}

func unique(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		out = []string{}
	}
	return out
}

func (a *App) checkWebhook(in *webhookInput) error {
	if in.Format == "" {
		in.Format = formatJSON
	}
	if in.Format != formatJSON && in.Format != formatSlack {
		return fmt.Errorf("%w: format must be json or slack", store.ErrInvalid)
	}
	in.Events, in.Projects = unique(in.Events), unique(in.Projects)
	known := webhookEventTypes()
	for _, e := range in.Events {
		if !slices.Contains(known, e) {
			return fmt.Errorf("%w: unknown event type", store.ErrInvalid)
		}
	}
	if len(in.Projects) > maxWebhookProjects {
		return fmt.Errorf("%w: at most %d projects", store.ErrInvalid, maxWebhookProjects)
	}
	if in.URL != "" {
		return checkWebhookURL(in.URL)
	}
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

const newestEventID = `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='events'),0)`

func (a *App) PutWebhook(ctx context.Context, key string, in webhookInput) (string, error) {
	if !store.ValidKey(key) {
		return "", fmt.Errorf("%w: webhook key %q", store.ErrInvalid, key)
	}
	if err := a.checkWebhook(&in); err != nil {
		return "", err
	}
	projects := map[string]bool{}
	for _, p := range a.store.Projects() {
		projects[p.Key] = true
	}
	events, err := json.Marshal(in.Events)
	if err != nil {
		return "", err
	}
	filter, err := json.Marshal(in.Projects)
	if err != nil {
		return "", err
	}
	revision := newRevision()
	token, err := randomHex(32)
	if err != nil {
		return "", err
	}
	secret := ""
	err = a.withTx(ctx, func(tx *sql.Tx) error {
		old, err := scanWebhook(tx.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE key=?`, key))
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, p := range in.Projects {
			if !projects[p] && !slices.Contains(old.Projects, p) {
				return fmt.Errorf("%w: unknown project %q", store.ErrInvalid, p)
			}
		}
		next := Webhook{Key: key, Format: in.Format, Events: in.Events, Projects: in.Projects, Enabled: true}
		target := in.URL
		if exists {
			next.Enabled = old.Enabled
			if target == "" {
				target = old.url
			}
		}
		if in.Enabled != nil {
			next.Enabled = *in.Enabled
		}
		if target == "" {
			return fmt.Errorf("%w: a new webhook needs a URL", store.ErrInvalid)
		}
		u, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("%w: the URL must be a valid http or https URL", store.ErrInvalid)
		}
		next.Host = u.Host
		event := audit.Event{Type: "webhook.created", Target: key}
		if exists {
			event.Type = "webhook.updated"
			if event.Before, err = webhookState(old.Webhook); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET url=?,format=?,events=?,projects=?,enabled=?,revision=?,
				failures=0,failing_since=NULL,next_attempt_at=NULL,last_error='' WHERE key=?`,
				target, next.Format, string(events), string(filter), next.Enabled, revision, key); err != nil {
				return err
			}
		} else {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM webhooks`).Scan(&count); err != nil {
				return err
			}
			if count >= maxWebhooks {
				return fmt.Errorf("%w: at most %d webhooks", store.ErrConflict, maxWebhooks)
			}
			secret = webhookSecretPrefix + token
			if _, err := tx.ExecContext(ctx, `INSERT INTO webhooks(key,url,secret,format,events,projects,enabled,revision,created_at,cursor)
				VALUES(?,?,?,?,?,?,?,?,?,(`+newestEventID+`))`,
				key, target, secret, next.Format, string(events), string(filter), next.Enabled, revision, a.now().UnixMilli()); err != nil {
				return err
			}
		}
		if event.Data, err = webhookState(next); err != nil {
			return err
		}
		return audit.Record(ctx, tx, event)
	})
	if err != nil {
		return "", err
	}
	a.hooks.poke()
	return secret, nil
}

func (a *App) RotateWebhookSecret(ctx context.Context, key string) (string, error) {
	random, err := randomHex(32)
	if err != nil {
		return "", err
	}
	secret, revision := webhookSecretPrefix+random, newRevision()
	err = a.withTx(ctx, func(tx *sql.Tx) error {
		old, err := scanWebhook(tx.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE key=?`, key))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: webhook %s", store.ErrNotFound, key)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET secret=?,revision=?,
			failures=0,failing_since=NULL,next_attempt_at=NULL,last_error='' WHERE key=?`, secret, revision, key); err != nil {
			return err
		}
		data, err := webhookState(old.Webhook)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "webhook.rotated", Target: key, Data: data})
	})
	if err != nil {
		return "", err
	}
	a.hooks.poke()
	return secret, nil
}

func (a *App) DeleteWebhook(ctx context.Context, key string) error {
	return a.withTx(ctx, func(tx *sql.Tx) error {
		old, err := scanWebhook(tx.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE key=?`, key))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: webhook %s", store.ErrNotFound, key)
		}
		if err != nil {
			return err
		}
		before, err := webhookState(old.Webhook)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM webhooks WHERE key=?`, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "webhook.deleted", Target: key, Before: before})
	})
}

func (a *App) webhookRoutes(mux *http.ServeMux) {
	authenticated := a.require()
	admin := func(next http.HandlerFunc) http.Handler {
		return authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, _ := auth.PrincipalFrom(r.Context()); !isAdmin(p) {
				reply(w, nil, fmt.Errorf("%w: admin required", auth.ErrForbidden))
				return
			}
			next(w, r)
		}))
	}
	mux.Handle("GET /api/webhooks", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.Webhooks(r.Context())
		reply(w, out, err)
	}))
	mux.Handle("GET /api/webhook-events", admin(func(w http.ResponseWriter, _ *http.Request) {
		reply(w, webhookEventTypes(), nil)
	}))
	mux.Handle("PUT /api/webhooks/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		var body webhookInput
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		secret, err := a.PutWebhook(r.Context(), r.PathValue("key"), body)
		if err != nil {
			reply(w, nil, err)
			return
		}
		h, err := a.webhook(r.Context(), r.PathValue("key"))
		reply(w, struct {
			Webhook
			Secret string `json:"secret,omitempty"`
		}{h.Webhook, secret}, err)
	}))
	mux.Handle("POST /api/webhooks/{key}/rotate", admin(func(w http.ResponseWriter, r *http.Request) {
		secret, err := a.RotateWebhookSecret(r.Context(), r.PathValue("key"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		h, err := a.webhook(r.Context(), r.PathValue("key"))
		reply(w, struct {
			Webhook
			Secret string `json:"secret"`
		}{h.Webhook, secret}, err)
	}))
	mux.Handle("DELETE /api/webhooks/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.DeleteWebhook(r.Context(), r.PathValue("key")))
	}))
	mux.Handle("POST /api/webhooks/{key}/test", admin(func(w http.ResponseWriter, r *http.Request) {
		h, err := a.webhook(r.Context(), r.PathValue("key"))
		if err != nil {
			reply(w, nil, err)
			return
		}
		failure, err := a.testWebhook(r.Context(), h)
		reply(w, struct {
			OK    bool   `json:"ok"`
			Error string `json:"error,omitempty"`
		}{failure == "", failure}, err)
	}))
}
