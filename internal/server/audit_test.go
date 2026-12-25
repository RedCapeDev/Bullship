package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/store"
)

func TestAuditStoreEventsAndPaging(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/f1", `{"description":"first"}`)
	put(t, srv, "/api/flags/f1", `{"description":"second"}`)
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	put(t, srv, "/api/environments/qa/flags/f1", `{"enabled":true,"default":true,"rules":[]}`)
	if code, _ := do(t, srv, http.MethodDelete, "/api/flags/f1", ""); code != http.StatusOK {
		t.Fatalf("delete flag: %d", code)
	}

	events, err := app.store.Events(store.EventQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Fatalf("events = %d, want five: %+v", len(events), events)
	}
	if events[0].Type != "flag.deleted" || string(events[0].Data) != "null" {
		t.Fatalf("delete event = %+v", events[0])
	}
	if events[1].Type != "state.updated" || events[1].Project != "default" || events[1].Env != "qa" || events[1].Flag != "f1" {
		t.Fatalf("state event = %+v", events[1])
	}
	if events[2].Type != "env.created" || events[3].Type != "flag.updated" || events[4].Type != "flag.created" {
		t.Fatalf("event order = %+v", events)
	}
	for _, event := range events {
		if event.ActorType != "api_key" || event.ActorID != "env-token" || event.ActorName == "" {
			t.Errorf("actor = %s/%s/%s", event.ActorType, event.ActorID, event.ActorName)
		}
	}

	code, body := do(t, srv, http.MethodGet, "/api/events?limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("events endpoint: %d %s", code, body)
	}
	var page []store.Event
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].ID != events[0].ID || page[1].ID != events[1].ID {
		t.Fatalf("page = %+v", page)
	}
	code, _ = do(t, srv, http.MethodGet, "/api/events?before="+strconvFormat(events[1].ID), "")
	if code != http.StatusOK {
		t.Fatalf("next page: %d", code)
	}
	if code, _ := do(t, srv, http.MethodGet, "/api/events?limit=-1", ""); code != http.StatusBadRequest {
		t.Fatalf("negative limit: %d", code)
	}
	client := mkKey(t, srv, `{"name":"client","type":"client","env":"production"}`)
	if code, _ := doAs(t, srv, client, http.MethodGet, "/api/events", ""); code != http.StatusForbidden {
		t.Fatalf("client read audit log: %d", code)
	}
}

func TestAuditCredentialEventsNeverContainSecrets(t *testing.T) {
	app, srv := newTestApp(t)
	code, body := do(t, srv, http.MethodPost, "/api/api-keys", `{"name":"ci","type":"server","env":"production"}`)
	if code != http.StatusOK {
		t.Fatalf("create key: %d %s", code, body)
	}
	var created struct {
		Key   auth.APIKey `json:"key"`
		Token string      `json:"token"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	events, err := app.store.Events(store.EventQuery{Type: "apikey.created"})
	if err != nil || len(events) != 1 {
		t.Fatalf("key events = %+v, %v", events, err)
	}
	data := strings.ToLower(string(events[0].Data))
	for _, secret := range []string{created.Token, "hash", "token", "secret"} {
		if strings.Contains(data, strings.ToLower(secret)) {
			t.Fatalf("secret %q in audit data: %s", secret, events[0].Data)
		}
	}
	if code, _ := do(t, srv, http.MethodDelete, "/api/api-keys/"+created.Key.ID, ""); code != http.StatusOK {
		t.Fatalf("revoke key: %d", code)
	}
	revoked, err := app.store.Events(store.EventQuery{Type: "apikey.revoked"})
	if err != nil || len(revoked) != 1 || string(revoked[0].Data) == "null" {
		t.Fatalf("revoke events = %+v, %v", revoked, err)
	}
	if strings.Contains(strings.ToLower(string(revoked[0].Data)), "hash") || strings.Contains(string(revoked[0].Data), created.Token) {
		t.Fatalf("revocation event contains a secret: %s", revoked[0].Data)
	}
}

func TestDeletingAKeyOwnerRevokesItsKeysInTheSameWrite(t *testing.T) {
	for _, tt := range []struct {
		name, create, keys, body, owner, event string
	}{
		{"environment", "/api/environments/staging", "/api/api-keys", `{"name":"%s","type":"server","env":"staging"}`, "/api/environments/staging", "env.deleted"},
		{"service account", "", "/api/service-accounts/1/keys", `{"name":"%s"}`, "/api/service-accounts/1", "service_account.deleted"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app, srv := newTestApp(t)
			if tt.create != "" {
				put(t, srv, tt.create, `{}`)
			} else if code, out := do(t, srv, "POST", "/api/service-accounts", `{"name":"bot","root_role":"admin"}`); code != 200 {
				t.Fatalf("service account: %d %s", code, out)
			}
			var tokens, ids []string
			for _, name := range []string{"one", "two", "gone"} {
				code, out := do(t, srv, "POST", tt.keys, fmt.Sprintf(tt.body, name))
				var created struct {
					Key   auth.APIKey `json:"key"`
					Token string      `json:"token"`
				}
				if err := json.Unmarshal([]byte(out), &created); code != 200 || err != nil {
					t.Fatalf("key: %d %s", code, out)
				}
				tokens, ids = append(tokens, created.Token), append(ids, created.Key.ID)
			}
			other := mkKey(t, srv, `{"name":"other","type":"server","env":"production"}`)
			if code, _ := do(t, srv, "DELETE", "/api/api-keys/"+ids[2], ""); code != 200 {
				t.Fatalf("revoke: %d", code)
			}
			works := func(token string) bool {
				r := httptest.NewRequest("GET", "/", nil)
				r.Header.Set("Authorization", "Bearer "+token)
				_, err := app.auth.Authenticate(r)
				return err == nil
			}

			if _, err := app.db.Exec(`CREATE TRIGGER block BEFORE INSERT ON events WHEN NEW.type = 'apikey.revoked' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
				t.Fatal(err)
			}
			if code, _ := do(t, srv, "DELETE", tt.owner, ""); code != 500 {
				t.Fatalf("delete without the events: %d, want 500", code)
			}
			if !works(tokens[0]) || !works(tokens[1]) {
				t.Fatal("a delete that was rolled back revoked the keys")
			}
			if _, err := app.db.Exec(`DROP TRIGGER block`); err != nil {
				t.Fatal(err)
			}

			if code, out := do(t, srv, "DELETE", tt.owner, ""); code != 200 {
				t.Fatalf("delete: %d %s", code, out)
			}
			if works(tokens[0]) || works(tokens[1]) || !works(other) {
				t.Fatal("the delete must revoke the keys of the owner and no others")
			}
			events, err := app.store.Events(store.EventQuery{Limit: 3})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range events {
				got = append(got, e.Type+" "+e.Target)
				if e.ActorID != "env-token" {
					t.Errorf("%s has the actor %q", e.Type, e.ActorID)
				}
				for _, token := range tokens {
					hash := sha256.Sum256([]byte(token))
					if text := string(e.Before) + string(e.Data); strings.Contains(text, token) || strings.Contains(text, hex.EncodeToString(hash[:])) {
						t.Errorf("%s contains a secret: %s", e.Type, text)
					}
				}
			}
			if !strings.HasPrefix(got[0], tt.event) {
				t.Errorf("last event = %q, want %s", got[0], tt.event)
			}
			revoked := got[1:]
			slices.Sort(revoked)
			if !slices.Equal(revoked, []string{"apikey.revoked one", "apikey.revoked two"}) {
				t.Errorf("events = %v", got)
			}
			all, err := app.store.Events(store.EventQuery{Type: "apikey.revoked"})
			if err != nil || len(all) != 3 {
				t.Errorf("revocations = %d, %v, want one per key", len(all), err)
			}
		})
	}
}

func TestAuditProjectAndSegmentEvents(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/projects/web", `{"name":"Web"}`)
	put(t, srv, "/api/projects/web", `{"name":"Website"}`)
	put(t, srv, "/api/segments/beta", `{"name":"Beta","project":"web","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	put(t, srv, "/api/segments/beta", `{"name":"Beta 2","project":"web","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
	if code, _ := do(t, srv, http.MethodDelete, "/api/segments/beta", ""); code != http.StatusOK {
		t.Fatalf("delete segment: %d", code)
	}
	if code, _ := do(t, srv, http.MethodDelete, "/api/projects/web", ""); code != http.StatusOK {
		t.Fatalf("delete project: %d", code)
	}
	events, err := app.store.Events(store.EventQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, event := range events {
		found[event.Type] = true
		if strings.HasPrefix(event.Type, "segment.") && event.Target != "beta" {
			t.Errorf("%s target = %q, want beta", event.Type, event.Target)
		}
	}
	for _, typ := range []string{"project.created", "project.updated", "project.deleted", "segment.created", "segment.updated", "segment.deleted"} {
		if !found[typ] {
			t.Errorf("missing %s event", typ)
		}
	}
}

func TestAuditStoreMutationRollsBackOnEventFailure(t *testing.T) {
	app, srv := newTestApp(t)
	if _, err := app.db.Exec(`CREATE TRIGGER audit_fail BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if code, _ := do(t, srv, http.MethodPut, "/api/flags/atomic", `{"description":"rollback"}`); code != http.StatusInternalServerError {
		t.Fatalf("put flag: %d", code)
	}
	if _, body := do(t, srv, http.MethodGet, "/api/flags", ""); strings.Contains(body, "atomic") {
		t.Fatalf("flag remains in memory after failed audit insert: %s", body)
	}
	var persisted int
	if err := app.db.QueryRow(`SELECT count(*) FROM flags WHERE key='atomic'`).Scan(&persisted); err != nil || persisted != 0 {
		t.Fatalf("flag persisted after failed audit insert: count=%d, err=%v", persisted, err)
	}
	var events int
	if err := app.db.QueryRow(`SELECT count(*) FROM events`).Scan(&events); err != nil || events != 0 {
		t.Fatalf("events persisted after failed audit insert: count=%d, err=%v", events, err)
	}
}

func TestAuditAuthzEventsAndAtomicity(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	user, err := app.authz.CreateUser(ctx, "audit@example.com", "Audit User", "s3cret-pw!", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.authz.PutRole(ctx, auth.Role{Key: "audit-editor", Name: "Audit Editor", Type: "project", Grants: []auth.Grant{{Perm: auth.PermFlagUpdate}}}); err != nil {
		t.Fatal(err)
	}
	group := auth.Group{Key: "audit-team", Name: "Audit Team", OIDCClaimValue: "audit-team", Members: []int64{user.ID}}
	if err := app.authz.PutGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.SyncOIDCGroups(ctx, user.ID, nil); err != nil {
		t.Fatal(err)
	}
	group.OIDCClaimValue = ""
	if err := app.authz.PutGroup(ctx, group); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.SetAssignments(ctx, "default", []auth.Assignment{{PrincipalType: "user", PrincipalID: strconvFormat(user.ID), Role: "audit-editor"}}); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.SetAssignments(ctx, "default", nil); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.SetSetting(ctx, "default_root_role", json.RawMessage(`"viewer"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.authz.UpdateUser(ctx, user.ID, auth.UserUpdate{Name: stringPtr("Audit User Updated")}); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.DeleteGroup(ctx, group.Key); err != nil {
		t.Fatal(err)
	}
	account, err := app.authz.CreateServiceAccount(ctx, "audit-bot", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.authz.DeleteServiceAccount(ctx, account.ID); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.DeleteRole(ctx, "audit-editor"); err != nil {
		t.Fatal(err)
	}
	if err := app.authz.DeleteUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	events, err := app.store.Events(store.EventQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, event := range events {
		found[event.Type] = true
		data := strings.ToLower(string(event.Data))
		for _, secret := range []string{"password", "hash", "secret", "s3cret-pw!"} {
			if strings.Contains(data, secret) {
				t.Fatalf("%s event leaked %q: %s", event.Type, secret, event.Data)
			}
		}
	}
	for _, typ := range []string{"user.created", "role.created", "role.deleted", "group.created", "group.updated", "group.deleted", "access.updated", "setting.updated", "user.updated", "user.deleted", "service_account.created", "service_account.deleted"} {
		if !found[typ] {
			t.Errorf("missing %s event", typ)
		}
	}

	if _, err := app.db.Exec(`CREATE TRIGGER audit_fail BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.authz.CreateUser(ctx, "rollback@example.com", "Rollback", "", "viewer"); err == nil {
		t.Fatal("expected user creation to fail with event insert")
	}
	for _, user := range app.authz.Users() {
		if user.Email == "rollback@example.com" {
			t.Fatal("user remained in memory after event failure")
		}
	}
	var count int
	if err := app.db.QueryRow(`SELECT count(*) FROM users WHERE email='rollback@example.com'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("user persisted after audit failure: count=%d, err=%v", count, err)
	}
}

func TestAuditTimelineFiltersRequestMetadataAndExportsNDJSON(t *testing.T) {
	_, srv := newTestApp(t, func(c *config.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	})
	put(t, srv, "/api/flags/timeline-flag", `{"description":"timeline"}`)
	start := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/api/environments/production/flags/timeline-flag", strings.NewReader(`{"enabled":true,"default":true,"rules":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	req.Header.Set("X-Forwarded-For", "198.51.100.42")
	req.Header.Set("User-Agent", "audit-test-agent")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("put state: %d", res.StatusCode)
	}
	put(t, srv, "/api/environments/production/flags/timeline-flag", `{"enabled":false,"default":false,"rules":[]}`)
	end := time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano)

	q := url.Values{
		"flag":    {"timeline-flag"},
		"env":     {"production"},
		"project": {"default"},
		"actor":   {"env-token"},
		"from":    {start},
		"to":      {end},
	}
	code, body := do(t, srv, http.MethodGet, "/api/events?"+q.Encode(), "")
	if code != http.StatusOK {
		t.Fatalf("filtered events: %d %s", code, body)
	}
	var events []store.Event
	if err := json.Unmarshal([]byte(body), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || string(events[0].Before) != `{"enabled":true,"default":true,"rules":[],"version":1}` {
		t.Fatalf("filtered timeline = %+v", events)
	}
	if events[1].IP != "198.51.100.42" || events[1].UserAgent != "audit-test-agent" {
		t.Fatalf("request metadata = %q %q", events[1].IP, events[1].UserAgent)
	}
	exportReq, err := http.NewRequest(http.MethodGet, srv.URL+"/api/events/export?flag=timeline-flag", nil)
	if err != nil {
		t.Fatal(err)
	}
	exportReq.Header.Set("Authorization", "Bearer "+testAdminToken)
	export, err := srv.Client().Do(exportReq)
	if err != nil {
		t.Fatal(err)
	}
	exportBody, err := io.ReadAll(export.Body)
	export.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if export.StatusCode != http.StatusOK || export.Header.Get("Content-Type") != "application/x-ndjson" ||
		!strings.Contains(string(exportBody), `"before"`) || !strings.Contains(string(exportBody), `"data"`) {
		t.Fatalf("event export: %d %s", export.StatusCode, exportBody)
	}
}

func TestClientIPTrustsOnlyConfiguredProxyChain(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, tc := range []struct {
		name, remote, forwarded, want string
		trusted                       []netip.Prefix
	}{
		{name: "ignore untrusted forwarded header", remote: "192.0.2.5:1234", forwarded: "198.51.100.7", want: "192.0.2.5"},
		{name: "rightmost untrusted hop beats spoofed left entry", remote: "10.1.2.3:1234", forwarded: "9.9.9.9, 198.51.100.7, 10.2.3.4", want: "198.51.100.7", trusted: trusted},
		{name: "multiple header lines", remote: "10.1.2.3:1234", forwarded: "198.51.100.7", want: "198.51.100.7", trusted: trusted},
		{name: "malformed forwarded header falls back", remote: "10.1.2.3:1234", forwarded: "not-an-ip", want: "10.1.2.3", trusted: trusted},
		{name: "all hops trusted gives leftmost", remote: "10.1.2.3:1234", forwarded: "10.0.0.9, 10.0.0.5", want: "10.0.0.9", trusted: trusted},
		{name: "ipv6 peer", remote: "[2001:db8::1]:80", want: "2001:db8::1"},
		{name: "mapped ipv4 peer", remote: "[::ffff:10.1.2.3]:1234", forwarded: "198.51.100.7", want: "198.51.100.7", trusted: trusted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &http.Request{RemoteAddr: tc.remote, Header: make(http.Header)}
			if tc.name == "multiple header lines" {
				r.Header.Add("X-Forwarded-For", "9.9.9.9")
				r.Header.Add("X-Forwarded-For", "198.51.100.7")
			} else if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if got := clientIP(r, tc.trusted); got != tc.want {
				t.Fatalf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func strconvFormat(n int64) string {
	return strconv.FormatInt(n, 10)
}

func stringPtr(s string) *string { return &s }
