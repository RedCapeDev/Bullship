# Milestone plans: index and interface contract

This document is the single source of truth for names that cross milestone boundaries. Every milestone plan **consumes** the names listed for earlier milestones and **produces** exactly the names listed for its own milestone. A plan may add private helpers, but it must not rename or re-sign anything listed here. If a plan has to deviate, update this file in the same change.

Specs: [M1](../milestone-1-flags-environments.md), [M2–M5](../design/2026-10-20-core-milestones-m2-m5-design.md), [B1–B10](../design/2026-10-20-beyond-unleash-oss-design.md)

## Build order and plan files

| # | Milestone | Plan |
|---|---|---|
| 1 | M1 Flags & environments | [2026-10-20-m1-flags-environments.md](2026-10-20-m1-flags-environments.md) |
| 2 | B1 Live flag stream | [2026-10-20-b1-live-flag-stream.md](2026-10-20-b1-live-flag-stream.md) |
| 3 | B2 Projects + migration runner | [2026-10-20-b2-projects.md](2026-10-20-b2-projects.md) |
| 4 | M2 Auth, API keys, SDKs | [2026-10-20-m2-auth-apikeys-sdks.md](2026-10-20-m2-auth-apikeys-sdks.md) |
| 5 | B3 Dependencies, naming, links | [2026-10-20-b3-dependencies-naming-links.md](2026-10-20-b3-dependencies-naming-links.md) |
| 6 | B4 Identity (users, OIDC, service accounts, login history, settings) | [2026-10-20-b4-identity.md](2026-10-20-b4-identity.md) |
| 7 | B5 RBAC, groups, private projects | [2026-10-20-b5-rbac.md](2026-10-20-b5-rbac.md) |
| 8 | M3 Segments + rule editor | [2026-10-20-m3-segments.md](2026-10-20-m3-segments.md) |
| 9 | M4 Audit log | [2026-10-20-m4-audit-log.md](2026-10-20-m4-audit-log.md) |
| 10 | B6 Advanced audit, timeline, scheduler | [2026-10-20-b6-advanced-audit.md](2026-10-20-b6-advanced-audit.md) |
| 11 | B7 Change requests + scheduled changes | [2026-10-20-b7-change-requests.md](2026-10-20-b7-change-requests.md) |
| 12 | B8 Analytics + network view | [2026-10-20-b8-analytics.md](2026-10-20-b8-analytics.md) |
| 13 | B9 Signals & actions | [2026-10-20-b9-signals-actions.md](2026-10-20-b9-signals-actions.md) |
| 14 | M5 Rollouts & A/B variants | [2026-10-20-m5-rollouts-variants.md](2026-10-20-m5-rollouts-variants.md) |
| 15 | B10 Release templates + safeguards | [2026-10-20-b10-release-templates.md](2026-10-20-b10-release-templates.md) |
| 16 | B11 Experiments | [2026-12-24-b11-experiments.md](2026-12-24-b11-experiments.md) |
| 17 | B12 Feature wave | [2026-12-24-b12-feature-wave.md](2026-12-24-b12-feature-wave.md) |

Each plan's precondition is that every earlier row has merged.

## Global rules for every plan

- Go `package main` stays at the repo root, one file per area (listed below). The only separate packages are `eval/` (from M2) and `sdk/go/` (M2).
- Gates for every task: `go vet ./... && go test -race ./...`. Tasks that touch the UI also run `cd web && npm run check && npm run build`. Tasks that touch `sdk/js` also run `cd sdk/js && npm test`.
- Tests use plain `testing`, table-driven where natural. HTTP behaviour is tested through `newTestApp` + `do` (below), never by calling handlers directly, unless a plan needs a custom mux (B1 heartbeat).
- Every UI task ends with a browser smoke step against `go run .` serving the built UI.
- Errors: plain-text bodies via `http.Error`. Status comes from the sentinel errors below and nothing else.
- Every schema change, from B2 on, is **one appended element** of `migrations`. Existing elements are never edited.
- Each milestone's last task updates `docs/arc42.md` (building blocks, runtime, crosscutting, ADR rows, glossary) and flips the matching spec section's status to implemented.
- `ponytail:` comments mark known ceilings.

## File layout (final)

| File | Introduced | Owns |
|---|---|---|
| `main.go` | M1 | `main()` only: `configFromEnv` → `newApp` → `ListenAndServe` |
| `config.go` | M1 | `Config`, `configFromEnv` |
| `app.go` | M1 | `App`, `newApp`, `(*App).Handler`, `(*App).Close` |
| `db.go` | M1 | `openDB` |
| `migrate.go` | B2 | `migration`, `migrations`, `migrate` |
| `errors.go` | M1 | sentinel errors, `reply`, `decode`, `validKey` |
| `store.go` | M1 | `Store`, flag/env/state methods |
| `api_flags.go`, `api_envs.go` | M1 | handlers |
| `stream.go` | B1 | `Broker`, `streamHandler`, `configStreamHandler` (M2) |
| `projects.go` | B2 | project store methods + handlers |
| `eval/eval.go`, `eval/config.go` | M2 | evaluation (moved from `eval.go`) |
| `auth.go`, `apikeys.go` | M2 | `Auth`, principals, API keys, CORS |
| `sdk/go/`, `sdk/js/` | M2 | SDKs |
| `links.go` | B3 | naming patterns + link resolution |
| `authz.go`, `users.go`, `oidc.go`, `settings.go` | B4 | identity, sessions, OIDC, settings |
| `rbac.go` | B5 | roles, groups, assignments, `Authorize` |
| `segments.go` | M3 | segment store + handlers |
| `internal/audit/audit.go`, `internal/store/audit.go` | M4 | shared audit events, transactional recording and queries |
| `scheduler.go` | B6 | `Scheduler` |
| `changerequests.go` | B7 | change requests |
| `insights.go` | B8 | counters, client tracker, insights handlers |
| `signals.go` | B9 | endpoints, action sets |
| `releases.go` | B10 | templates, release plans |
| `web/src/api.ts` | M1 | typed fetch wrappers |
| `web/src/pages/<Name>.svelte` | M1+ | one component per menu page |

## Contract per milestone

### M1: produces
```go
// config.go
type Config struct { DBPath, Addr string }          // later milestones append fields
func configFromEnv() Config                          // BULLSHIP_DB (default "bullship.db"), BULLSHIP_ADDR (":8080")

// app.go
type App struct { cfg Config; db *sql.DB; store *Store } // later milestones append fields
func newApp(cfg Config) (*App, error)
func (a *App) Handler() http.Handler                 // all routes + embedded UI
func (a *App) Close() error

// db.go
func openDB(path string) (*sql.DB, error)            // pragmas, SetMaxOpenConns(1), schema + one-shot seed (M1 spec §4)

// errors.go
var ErrInvalid, ErrNotFound, ErrConflict = errors.New("invalid"), errors.New("not found"), errors.New("conflict")
// wrap with fmt.Errorf("%w: detail", ErrX); reply maps Invalid→400, NotFound→404, Conflict→409, else 500
func reply(w http.ResponseWriter, v any, err error)
func decode(w http.ResponseWriter, r *http.Request, v any) error // 1 MiB cap; empty body → nil error, v untouched
func validKey(s string) bool                         // ^[a-z0-9._-]{1,64}$

// store.go
type FlagDef  struct { Key, Description string }
type Env      struct { Key, Name string }
type State    struct { Enabled bool `json:"enabled"`; Default json.RawMessage `json:"default"`; Rules []Rule `json:"rules"` }
type FlagView struct { Key string `json:"key"`; Description string `json:"description"`; Environments map[string]State `json:"environments"` }
func newStore(db *sql.DB) (*Store, error)
func (s *Store) Get(env, key string) (Flag, bool)
func (s *Store) List() []FlagView
func (s *Store) EvaluateAll(env string, ctx map[string]any) (map[string]json.RawMessage, bool)
func (s *Store) Envs() []Env
func (s *Store) PutFlag(ctx context.Context, d FlagDef) error
func (s *Store) DeleteFlag(ctx context.Context, key string) error
func (s *Store) PutEnv(ctx context.Context, e Env) error
func (s *Store) DeleteEnv(ctx context.Context, key string) error   // ErrConflict when last
func (s *Store) PutState(ctx context.Context, env, key string, st State) error
```
Test helpers (`helpers_test.go`):
```go
func newTestApp(t *testing.T, opts ...func(*Config)) (*App, *httptest.Server) // temp DB, t.Cleanup closes both
func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, string)
func put(t *testing.T, srv *httptest.Server, path, body string)                  // fails test on non-2xx
```
Routes: exactly M1 spec §5. UI: `web/src/api.ts`. Flags and Environments pages become live, in `web/src/pages/Flags.svelte` and `Environments.svelte`. `App.svelte` keeps the menu and renders the page component.

### B1: produces
```go
type Broker struct{ /* ... */ }
func newBroker() *Broker
func (b *Broker) Subscribe(env string) (<-chan struct{}, func())
func (b *Broker) Publish(env string)
func (b *Broker) PublishAll()
func (b *Broker) CloseEnv(env string)
func (b *Broker) Len(env string) int
// Store gains field `broker *Broker`; write methods publish after the in-memory update
const streamHeartbeat = 25 * time.Second
func streamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc
```
Route: `GET /api/environments/{env}/stream?context=`.

### B2: produces
```go
type migration func(tx *sql.Tx) error
var migrations []migration           // [0] = M1 schema + seed; openDB now calls migrate
func migrate(db *sql.DB) error       // PRAGMA user_version = applied count; pending steps in one tx
type Project struct { Key, Name, Description string }
// FlagDef gains:  Project string `json:"project"` (default "default")
// FlagView gains: Project string `json:"project"`
func (s *Store) List(project string) []FlagView      // signature change; "" = all
func (s *Store) Projects() []Project
func (s *Store) PutProject(ctx context.Context, p Project) error
func (s *Store) DeleteProject(ctx context.Context, key string) error // ErrConflict: "default" or non-empty
```
Routes: `GET /api/projects`, `PUT|DELETE /api/projects/{project}`, `GET /api/flags?project=`. UI: `pages/Projects.svelte` and a project filter on Flags.

### M2: produces
```go
// package eval (eval/): Condition, Rule, Flag moved unchanged in behaviour
type Config struct {
    Version int64           `json:"version"` // Store bumps it on every change in that env
    Flags   map[string]Flag `json:"flags"`
}
func (c *Config) Evaluate(key string, ctx map[string]any) (value json.RawMessage, reason string, ok bool)
func (c *Config) EvaluateAll(ctx map[string]any) map[string]json.RawMessage
// main: Store keeps an immutable *eval.Config per env, rebuilt on write
func (s *Store) Config(env string, projects []string) (*eval.Config, bool) // projects nil or ["*"] = all
// Store.EvaluateAll(env, ctx) now delegates to Config(env, nil).EvaluateAll

// auth.go / apikeys.go
type KeyType string
const ( KeyAdmin KeyType = "admin"; KeyServer KeyType = "server"; KeyClient KeyType = "client" )
type APIKey struct { ID, Name string; Type KeyType; Env string; Projects []string; Prefix string
    CreatedAt time.Time; LastUsedAt, RevokedAt *time.Time }
type Principal struct { Kind string /* "apikey" (B4 adds "user","service_account") */; ID, Name string
    KeyType KeyType; Env string; Projects []string }
var ErrUnauthorized, ErrForbidden = errors.New("unauthorized"), errors.New("forbidden") // reply: 401, 403
func withPrincipal(ctx context.Context, p Principal) context.Context
func principalFrom(ctx context.Context) (Principal, bool)
func newAuth(db *sql.DB, adminToken string) (*Auth, error)
func (a *Auth) Authenticate(r *http.Request) (Principal, error)                    // Bearer header, or ?key= on stream routes
func (a *Auth) Require(types ...KeyType) func(http.Handler) http.Handler          // + env path check for server/client
func (a *Auth) CreateKey(ctx context.Context, name string, t KeyType, env string, projects []string) (APIKey, string, error)
func (a *Auth) RevokeKey(ctx context.Context, id string) error
func (a *Auth) Keys() []APIKey
// Config gains: AdminToken string (BULLSHIP_ADMIN_TOKEN); CORSOrigins []string (BULLSHIP_CORS_ORIGINS)
// App gains: auth *Auth
func configStreamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc   // event: config
```
Test helpers change: `newTestApp` sets `cfg.AdminToken = testAdminToken`, and `do`/`put` send `Authorization: Bearer ` + `testAdminToken`. New helper: `func doAs(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string)`. `const testAdminToken = "bs_admin_testtoken0000000000000000"`.

Routes: `GET|POST /api/api-keys`, `DELETE /api/api-keys/{id}`, `GET /api/environments/{env}/config`, `GET /api/environments/{env}/config/stream`.

Go SDK (`sdk/go`, package `bullship`):
```go
type Options struct { URL, Key, Env string; HTTPClient *http.Client; PollInterval time.Duration /* 30s */ }
func New(ctx context.Context, o Options) (*Client, error)
func (c *Client) Bool(key string, ctx map[string]any, def bool) bool
func (c *Client) Value(key string, ctx map[string]any) (json.RawMessage, string, bool)
func (c *Client) Ready() <-chan struct{}
func (c *Client) Close() error
```
TS SDK (`sdk/js`): `BullshipClient` per the M2 spec. Tests use vitest.

UI: `pages/Login.svelte`, `pages/ApiKeys.svelte`. `api.ts` adds the token header and redirects to Login on 401.

### B3: produces
```go
// eval
type Requirement struct { Flag string `json:"flag"`; Values []json.RawMessage `json:"values,omitempty"` }
// eval.Flag gains: Requires []Requirement `json:"requires,omitempty"`; Config.Evaluate resolves them, reason "dependency:<parent>"
// main
type Link struct { Title string `json:"title"`; URL string `json:"url"` }
type NamingPattern struct { Pattern, Example, Description string }
// FlagDef gains: Requires []eval.Requirement; Links []Link
// Project gains: Naming *NamingPattern `json:"naming,omitempty"`; LinkTemplates []Link `json:"link_templates"`
// FlagView gains: Requires []eval.Requirement; Links []Link (flag links + resolved project templates)
func resolveLinks(p Project, flagKey string, own []Link) []Link
```

### B4: produces
```go
type User struct { ID int64; Email, Name, RootRole string; Disabled bool; CreatedAt time.Time }
type ServiceAccount struct { ID int64; Name, RootRole string; CreatedAt time.Time }
type LoginEvent struct { At time.Time; Email string; UserID *int64; Method string; OK bool; Reason, IP, UserAgent string }
// Principal gains: UserID, ServiceAccountID int64; RootRole string ("admin"|"editor"|"viewer"); Kind "user"|"service_account"
func newAuthz(db *sql.DB) (*Authz, error)              // own RWMutex; users, sessions in memory
func (z *Authz) CreateUser(ctx context.Context, email, name, password, rootRole string) (User, error)
func (z *Authz) Login(ctx context.Context, email, password, ip, ua string) (string, User, error) // session token
func (z *Authz) Logout(ctx context.Context, token string) error
func (z *Authz) SessionUser(token string) (User, bool)
func (z *Authz) UpsertOIDCUser(ctx context.Context, email, name string) (User, error)
func (z *Authz) CreateServiceAccount(ctx context.Context, name, rootRole string) (ServiceAccount, error)
func (z *Authz) LoginHistory(limit int, before time.Time) ([]LoginEvent, error)
func rootAllows(role, method string, path string) bool // coarse pre-B5 rule: admin all; editor no user/apikey/settings mgmt; viewer GET only
// api_keys gains column service_account_id; admin keys created for a service account carry its RootRole
// settings.go
type settingDef struct { Default any; Validate func(json.RawMessage) error }
var settingDefs map[string]settingDef                    // B4: "default_root_role"; later milestones add keys
func (s *Store) Setting(key string, dst any) error
func (s *Store) SetSetting(ctx context.Context, key string, v json.RawMessage) error
// Config gains: AdminEmail, AdminPassword string; OIDC OIDCConfig{Issuer, ClientID, ClientSecret, RedirectURL string}
```
Routes: `POST /auth/login`, `POST /auth/logout`, `GET /auth/oidc/login`, `GET /auth/oidc/callback`, `GET /api/me`, `GET|POST /api/users`, `PUT|DELETE /api/users/{id}`, `GET|POST /api/service-accounts`, `DELETE /api/service-accounts/{id}`, `POST /api/service-accounts/{id}/tokens`, `GET /api/admin/login-history`, `GET /api/settings`, `PUT /api/settings/{key}`. Session cookie: `bullship_session`. UI: Login with email/password + "Sign in with SSO", plus Users, Service accounts and Settings pages.

### B5: produces
```go
type Permission string // flag.create flag.update flag.delete state.write project.manage env.manage
                       // segment.manage apikey.manage user.manage changerequest.approve audit.read
type Grant struct { Perm Permission `json:"perm"`; Envs []string `json:"envs,omitempty"` } // Envs only for state.write / changerequest.approve; empty = all
type Role  struct { Key, Name, Type string /* root|project */; Grants []Grant }
type Group struct { Key, Name, OIDCClaimValue string; Members []int64 }
type Assignment struct { Project, PrincipalType /* user|group|service_account */, PrincipalID, Role string }
// Project gains: Visibility string `json:"visibility"` (open|protected|private, default open)
func (z *Authz) Authorize(p Principal, perm Permission, project, env string) error // ErrForbidden; ErrNotFound for private+non-member
func (z *Authz) CanSeeProject(p Principal, project string) bool
// rootAllows is deleted; every mutating handler calls Authorize
```
Routes: `GET /api/roles`, `PUT|DELETE /api/roles/{key}`, `GET /api/groups`, `PUT|DELETE /api/groups/{key}`, `GET|PUT /api/projects/{project}/access`. The OIDC group claim name comes from `Config.OIDC.GroupsClaim` (default `groups`).

### M3: produces
```go
// eval
type Segment struct { Key string `json:"key"`; Conditions []Condition `json:"conditions"` }
// eval.Rule gains Segments []string `json:"segments,omitempty"`; eval.Config gains Segments map[string]Segment `json:"segments"`
// main
type SegmentDef struct { Key, Name, Description, Project string; Conditions []eval.Condition }
type SegmentUse struct { Flag, Env string; Rule int }
func (s *Store) Segments() []SegmentDef
func (s *Store) PutSegment(ctx context.Context, d SegmentDef) error
func (s *Store) DeleteSegment(ctx context.Context, key string) error // ErrConflict when used
func (s *Store) SegmentUsage(key string) []SegmentUse
```
UI: `pages/Segments.svelte`, `pages/Playground.svelte`, and `components/RuleEditor.svelte`, used from the flag detail view in `pages/Flags.svelte`.

### M4: produces
```go
type Event struct { ID int64; At time.Time; ActorType, ActorID, ActorName, Type, Project, Env, Flag, Target string; Data json.RawMessage }
type EventQuery struct { Limit int; Before int64; Type, Target string }
func (s *Store) Events(q EventQuery) ([]Event, error)
// every Store / Auth / Authz write runs its SQL and recordEvent in one tx
```
`internal/audit.WithTx` and `internal/audit.Record` write domain events in the mutation transaction. Request principals supply actor metadata through context; absent an actor, the event is `system`. Existing pipeline events remain in the shared table.

Route: `GET /api/events` (requires `audit.read`; returns a bare JSON array). UI: `web/src/pages/Audit.svelte`.

### B6: produces
```go
// Event gains: Before json.RawMessage; IP, UserAgent string; ActorType adds "action"
func withRequestMeta(ctx context.Context, ip, ua string) context.Context
func clientIP(r *http.Request, trusted []netip.Prefix) string
// EventQuery gains: Flag, Env, Project, Actor string; From, To time.Time; Cursor int64
// Config gains: TrustedProxies []netip.Prefix (BULLSHIP_TRUSTED_PROXIES)
// settingDefs gains: "audit_retention_days" (default 365, 0 = forever)
// scheduler.go
func newScheduler(db *sql.DB, now func() time.Time) *Scheduler
func (s *Scheduler) Handle(kind string, fn func(ctx context.Context, tx *sql.Tx, ref string) error)
func (s *Scheduler) Schedule(ctx context.Context, tx *sql.Tx, kind, ref string, due time.Time) (int64, error)
func (s *Scheduler) Cancel(ctx context.Context, tx *sql.Tx, id int64) error
func (s *Scheduler) Every(name string, interval time.Duration, fn func(ctx context.Context) error)
func (s *Scheduler) Start(ctx context.Context)
// App gains: sched *Scheduler; table jobs(id, kind, ref, due_at, state pending|done|failed|cancelled, error)
```
Routes: `GET /api/events` (extended query), `GET /api/events/export`. UI: timeline + JSON diff on the flag detail view, and filters on AuditLog.

### B7: produces
```go
// State gains Version int64 `json:"version"` (read-only; flag_env.version)
type CRSettings struct { Project, Env string; Enabled bool; RequiredApprovals int }
type Change struct { Op string /* set_state|clear_state */; Flag string; Payload *State; BaseVersion int64 }
type Approval struct { UserID int64; At time.Time }
type ChangeRequest struct { ID int64; Project, Env, Title, State string; AuthorID int64; Changes []Change
    Approvals []Approval; ScheduledAt *time.Time; Error string; CreatedAt, UpdatedAt time.Time }
// states: draft in_review approved scheduled applied rejected cancelled conflict failed
func withCRBypass(ctx context.Context) context.Context // used only by CR apply and B9 actions
func (s *Store) ClearState(ctx context.Context, env, key string) error
// PutState/ClearState/DeleteFlag return ErrConflict "change request required" when protected and ctx lacks bypass
// Scheduler kind "cr.apply"
```
Routes: `GET|POST /api/change-requests`, `GET|PUT /api/change-requests/{id}`, `POST /api/change-requests/{id}/{action}` where action is one of `submit approve reject cancel apply schedule`, and `GET|PUT /api/projects/{project}/environments/{env}/change-requests`. UI: `pages/ChangeRequests.svelte`. Flag toggles in protected envs open a "create change request" dialog.

### B8: produces
```go
type counterKey struct{ Env, Flag, Reason string }
type Counters struct{ /* sync.Map[counterKey]*atomic.Int64 */ }
func (c *Counters) Inc(env, flag, reason string, n int64)
func (c *Counters) Swap() map[counterKey]int64
type ClientInfo struct { KeyID, App, SDK string; LastSeen time.Time; RequestsLastHour int64; Instances int }
type ClientTracker struct{ /* ... */ }
func (t *ClientTracker) Seen(keyID, app, sdk, instance string)
// App gains: counters *Counters; clients *ClientTracker; evaluate handlers call Inc; flush via sched.Every("insights.flush", time.Minute)
// settingDefs gains: "stale_after_days" (default 30)
```
Routes: `POST /api/metrics` (server key: `{buckets:[{flag, reason, count}]}`), `GET /api/insights/flags/{key}`, `GET /api/insights/clients`, `GET /api/insights/stale`. The Go SDK gains a metrics flush every 60 s. UI: `pages/Insights.svelte` and sparklines on Flags.

### B9: produces
```go
type SignalEndpoint struct { Key, Name string; CreatedAt time.Time }
type Action struct { Type string /* enable_flag|disable_flag */; Project, Env, Flag string }
type ActionSet struct { Key, Name, Endpoint string; Filters []eval.Condition; Actions []Action
    ServiceAccountID int64; CooldownSeconds int; Enabled bool; LastFiredAt *time.Time }
func flatten(v any) map[string]any                       // dot paths, arrays by index
func (a *App) OnSignal(fn func(ctx context.Context, endpoint string, payload map[string]any)) // B10 hooks here
```
Routes: `POST /api/signals/{endpoint}`, `GET /api/signal-endpoints`, `PUT|DELETE /api/signal-endpoints/{key}` (PUT on create returns token once), `GET /api/signal-endpoints/{key}/signals`, `GET /api/action-sets`, `PUT|DELETE /api/action-sets/{key}`, `GET /api/action-sets/{key}/runs`. UI: `pages/Signals.svelte`.

### M5: produces
```go
// eval
type Rollout struct { Percent float64 `json:"percent"`; Stickiness string `json:"stickiness,omitempty"` }
type Variant struct { Value json.RawMessage `json:"value"`; Weight int `json:"weight"` }
// Rule gains Rollout *Rollout `json:"rollout,omitempty"`; Variants []Variant `json:"variants,omitempty"`
func bucket(seed, value string, n uint32) uint32
func (r Rule) Validate() error
```

### B10: produces
```go
type ReleaseMilestone struct { Name string; Rules []eval.Rule; AdvanceAfter string /* Go duration, "" = manual */ }
type ReleaseTemplate  struct { Key, Name, Description string; Milestones []ReleaseMilestone }
type Safeguard struct { Endpoint string; Filters []eval.Condition; Rollback bool }
type ReleasePlan struct { ID int64; Template, Flag, Env string; Current int
    State string /* active paused awaiting_approval completed rolled_back */; Safeguards []Safeguard
    StartedAt, MilestoneStartedAt time.Time; PendingCR *int64 }
// Scheduler kind "release.advance"; safeguards register via App.OnSignal
```
Routes: `GET /api/release-templates`, `PUT|DELETE /api/release-templates/{key}`, `POST|GET /api/environments/{env}/flags/{key}/release`, `POST /api/environments/{env}/flags/{key}/release/{action}` where action is one of `advance pause resume rollback`. UI: `pages/Releases.svelte` and a release panel on the flag detail view.

## Amendments (from plan writing; binding, same weight as the blocks above)

Every plan's `## Contract deviations` section is the long form. This list is the integrated summary.

**Cross-cutting**
- All exported structs get snake_case `json` tags. Field names and types are unchanged.
- `decode` wraps every body error with `ErrInvalid`: syntax errors, type mismatches and the 1 MiB cap.
- `App` fields, in the order they appear: `cfg`, `db`, `store` (M1), `auth` (M2), `authz` (B4), `now func() time.Time` and `sched` (B6), `counters` and `clients` (B8).
- From B6 on, time-dependent logic uses `a.now()`. Scheduler `Handle` callbacks use **only** the `*sql.Tx` they receive. `Every` callbacks receive no tx and may use `a.db`. `Every` runs first at `Start`, then every interval.
- `recordEvent` requires `Before` for event types ending in `.updated`, `.deleted` or `.revoked` (B6). Pass `json.RawMessage("null")` when there is no prior object.

**M2**
- `reply` also maps `ErrUnauthorized`→401 and `ErrForbidden`→403.
- `Require()` with no args means admin only. Admin keys always pass. The env check applies to server and client keys.
- `POST /api/api-keys` returns `{"key": APIKey, "token": string}`. Bootstrap counts only active (non-revoked) admin keys.
- `(*Auth).Close`. The Go SDK `Options` gains `OnError func(error)`.
- `streamHandler` scopes projects using the request principal. B1's `openStream` test helper sends the admin token.

**B2**
- `GET /api/flags?project=` returns 400 for a malformed key and 404 for an unknown project.
- Private `runMigrations(db, steps)` backs `migrate`. An existing M1 database is stamped as step 0 without re-running it.

**B3**
- A child's own `disabled` wins over `dependency:<parent>`.
- Naming patterns are anchored as `^(?:pattern)$`.
- `resolveLinks` returns the flag's own links first, then the project templates.

**B4**
- Routes `POST /auth/setup` and `GET /auth/config`.
- `APIKey.ServiceAccountID`. `Auth.CreateServiceAccountToken(ctx, sa, name) (APIKey, string, error)`.
- User and service-account principals carry `KeyType = KeyAdmin`.
- `Authz` additions: `Users`, `UpdateUser`, `DeleteUser`, `ServiceAccounts`, `ServiceAccount(id) (ServiceAccount, bool)`, `DeleteServiceAccount`, `SetupToken`, `Setup`.
- `OIDCConfig` lives in `config.go`.

**B5**
- Permission constants: `PermFlagCreate`, `PermFlagUpdate`, `PermFlagDelete`, `PermStateWrite`, `PermProjectManage`, `PermEnvManage`, `PermSegmentManage`, `PermAPIKeyManage`, `PermUserManage`, `PermChangeRequestApprove`, `PermAuditRead`.
- `Config.OIDC.GroupsClaim` comes from `BULLSHIP_OIDC_GROUPS_CLAIM` (default `groups`).
- `(*App).authorize` and `(*App).requireVisible` are the handler entry points.
- Root roles may be any root-type role key. Root grants cover open projects; `admin` covers everything.
- Settings, role and group writes need `user.manage`. `PUT /api/projects/{project}` without `visibility` keeps the current visibility.
- Every later milestone guards its own routes with `authorize`.

**M3**
- An empty segment (no conditions) gives 400.
- `DeleteProject` returns 409 while segments reference the project.
- `Store.Config(env, projects)` ships only the segments its flags reference.

**M4**
- `GET /api/events` returns a bare JSON array.
- Additional event types:
  - settings: `setting.updated`
  - users: `user.created|updated|deleted`
  - service accounts: `service_account.created|deleted`
  - roles: `role.created|updated|deleted`
  - groups: `group.created|updated|deleted`
  - access: `access.updated`
- Service-account tokens record `apikey.created`. `internal/audit.WithTx` is the shared auth transaction helper; Store retains its existing writer transaction helper.

**B6**
- `Cancel` returns `ErrNotFound` for an unknown job and `ErrConflict` for a job that is not pending.
- `jobs.due_at` is stored as unix milliseconds.
- `web/package.json` gains `"test": "node --test"` for pure TS helpers.

**B7**
- `Scheduler.AfterCommit(tx, f)`. The run loop runs these funcs after commit and discards them on rollback.
- `Store.withTx` / `App.withTx(ctx, fn)` is the only non-scheduler way to open a write transaction.
- `Store.PutStateTx` and `ClearStateTx` (the plain versions wrap them), `Store.CRRequired(project, env) bool`.
- `App.CreateChangeRequest(ctx, tx, cr)` can create directly in `in_review`. `App.OnChangeRequest(fn)` runs inside the tx on terminal transitions.
- `DeleteEnv` and `DeleteProject` also drop `cr_settings` rows.
- Approvals come from users only.

**B9**
- `POST /api/signals/{endpoint}` sits outside `Auth.Require`, because it uses its own token. Endpoint create returns `{"token": ...}`.
- `actionFrom(ctx)`: B9 changes `recordEvent` to record `actor_type=action` while an action runs.

**M5**
- Variants without a rollout still use `userId` stickiness. A missing stickiness attribute means no match.

**B10**
- `withCRBypass` is also used by release rollback (manual and safeguard), so an emergency stop never waits for approval.
- All B10 transactions use B7's `App.withTx`.
