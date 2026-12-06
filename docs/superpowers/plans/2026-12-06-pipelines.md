# Pipelines Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A pipelines module: graphs of blocks edited in Svelte Flow, run by an engine inside the Bullship binary, container steps as Kubernetes Jobs, promotion between the existing environments, flag blocks, a plan preview and audit tables.

**Architecture:** New package `internal/pipeline` holds the graph model, validation, plan, repository (SQLite, no in-memory copy), engine and a `net/http` Kubernetes client. `internal/server/pipelines.go` exposes it. The UI adds four pages and one canvas component built on `@xyflow/svelte`.

**Tech Stack:** Go stdlib + existing `modernc.org/sqlite`; Svelte 5, `@xyflow/svelte` (pin an exact version published at least 14 days before the install date, peer `svelte ^5`).

**Spec:** [docs/superpowers/specs/2026-12-06-pipelines-design.md](../specs/2026-12-06-pipelines-design.md)

## Global Constraints

- No new Go dependency. One new npm runtime dependency: `@xyflow/svelte`.
- Schema change is one appended element `migration3` of `migrations`. Never edit steps 0–2.
- Every pipeline route requires the admin key: `a.require()`.
- Errors: wrap `store.ErrInvalid`, `store.ErrNotFound`, `store.ErrConflict`; `reply` maps them.
- No comments except hacks and non-obvious algorithms (user rule). Known ceilings get `ponytail:`.
- Gates per task: `go vet ./... && go test -race -count=1 ./...`; UI tasks also `cd web && npm run check && npm run build`; chart task also `make chart`.
- IDs: pipelines and runs use 26-char lowercase base32 random ids; node ids are user keys matching `store.ValidKey`.
- Times in SQLite: unix milliseconds `INTEGER`.
- Do not commit until the ticket number is known. Commit subject: `<TICKET> feat(pipelines): ...`.

## Review Focus

1. A server restart in the middle of a run: the run continues from stored step states, never re-runs a `succeeded` step, and re-attaches to an existing Job instead of creating a second one. `TestEngineResumesAfterRestart` (Task 5), `TestContainerStepReattaches` (Task 6).
2. A subflow that calls itself through another pipeline: save refuses it; the plan and the engine never hang. `TestValidateRejectsSubflowCycle` (Task 2).
3. A `${...}` that names an unknown param or step: the plan shows the error on that node, and the run fails that step; it never passes an empty string to `helm`. `TestExpandUnknownVariable` (Task 3).
4. A Job name over 63 characters or with characters Kubernetes refuses (node id `Deploy_API`): the step gets a valid DNS-1123 name. `TestJobNameIsDNS1123` (Task 6).
5. A cancel while an `approval` or `wait` waits: the run ends `cancelled` within 1 s, and later approve calls get 409. `TestCancelWhileWaiting` (Task 5).

---

### Task 1: Schema and audit table

**Files:**
- Modify: `internal/database/migrate.go` (append `migration3`)
- Modify: `internal/server/ops.go` (`observe` writes a row to `events`)
- Test: `internal/database/migrate_test.go`, `internal/server/ops_test.go`

**Interfaces:**
- Produces tables, exact columns:
  - `pipelines(id TEXT PRIMARY KEY, project TEXT NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`
  - `pipeline_versions(pipeline_id TEXT NOT NULL, version INTEGER NOT NULL, graph TEXT NOT NULL, author TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(pipeline_id, version))`
  - `runs(id TEXT PRIMARY KEY, pipeline_id TEXT NOT NULL, version INTEGER NOT NULL, parent_run_id TEXT NOT NULL DEFAULT '', parent_node TEXT NOT NULL DEFAULT '', params TEXT NOT NULL, status TEXT NOT NULL, actor TEXT NOT NULL, created_at INTEGER NOT NULL, started_at INTEGER, finished_at INTEGER, error TEXT NOT NULL DEFAULT '')` + index `(pipeline_id, created_at)` + index `(status)`
  - `run_steps(run_id TEXT NOT NULL, node_id TEXT NOT NULL, status TEXT NOT NULL, job_name TEXT NOT NULL DEFAULT '', output TEXT NOT NULL DEFAULT '{}', log TEXT NOT NULL DEFAULT '', started_at INTEGER, finished_at INTEGER, error TEXT NOT NULL DEFAULT '', PRIMARY KEY(run_id, node_id))`
  - `releases(pipeline_id TEXT NOT NULL, env TEXT NOT NULL, version TEXT NOT NULL, run_id TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY(pipeline_id, env, at))`
  - `events(id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, actor_id TEXT NOT NULL, actor_name TEXT NOT NULL, type TEXT NOT NULL, target TEXT NOT NULL, data TEXT NOT NULL DEFAULT '{}')` + index `(type, at)` + index `(target, at)`
- `observe` inserts directly: `type = "http." + method`, `target = r.URL.Path`, `data = {"route","status"}`.

- [ ] **Step 1:** Tests. `TestMigration3Tables`: fresh DB, `PRAGMA user_version` is 4, the six tables exist. `TestAuditRowForAdminChange`: `PUT /api/projects/p1` as admin, then `SELECT type, target, actor_name FROM events` gives `http.PUT`, `/api/projects/p1`, `admin`. A `GET` and a 4xx answer add no row.
- [ ] **Step 2:** Run `go test ./internal/database ./internal/server -run 'Migration3|AuditRow'`. Expected: FAIL.
- [ ] **Step 3:** Implement. A failed insert in `observe` logs an error and never changes the response.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 2: Graph model, block registry, validation

**Files:**
- Create: `internal/pipeline/graph.go`, `internal/pipeline/blocks.go`
- Test: `internal/pipeline/graph_test.go`

**Interfaces:**
- Produces:
  ```go
  type Graph struct { Nodes []Node `json:"nodes"`; Edges []Edge `json:"edges"` }
  type Node struct { ID, Type, Label string; Params map[string]any; Position struct{ X, Y float64 } } // json: id,type,label,params,position{x,y}
  type Edge struct { ID, Source, Target, On string; When *Cond }                                      // json: id,source,target,on,when
  type Cond struct { Param, Op, Value string }                                                         // json: param,op,value
  type Kind int // InProcess, Container
  type BlockSpec struct { Type string; Kind Kind; Group string; Required []string }
  var Blocks map[string]BlockSpec // the 17 types of spec §6
  type Lookup func(pipelineID string, version int) (Graph, bool)
  func (g Graph) Validate(selfID string, lookup Lookup) error // wraps store.ErrInvalid
  ```
- `On` empty means `success`. Allowed `On`: `success`, `failure`, `always`. Allowed `Op`: `==`, `!=`.
- Groups: `Flow` (start, approval, wait, subflow), `Kubernetes` (helm, kubectl, rollout_status, container), `Build` (build, script), `Flags` (flag, flag_gate), `Gates` (window, metric_gate), `Release` (promote, rollback), `Notify` (http).
- `subflow.params.version` is a positive integer; `subflow.params.pipeline` exists in `lookup`.

- [ ] **Step 1:** Table tests, each asserting `errors.Is(err, store.ErrInvalid)` and a message substring: `no start block`, `2 start blocks`, `cycle`, `unknown block type "nope"`, `node "d": missing parameter "release"`, `edge "e1": unknown target "zz"`, `edge "e1": on "maybe"`, `duplicate node id "a"`, `invalid node id`. A valid graph (start → helm → promote) returns nil. `TestValidateRejectsSubflowCycle`: A v1 subflows to B v1, B v1 subflows to A v1; `Validate("A", lookup)` returns `subflow cycle`. A self-subflow also returns `subflow cycle`.
- [ ] **Step 2:** Run `go test ./internal/pipeline -run Validate`. Expected: FAIL.
- [ ] **Step 3:** Implement. Cycle check: Kahn topological sort. Subflow cycle: DFS over `(pipeline, version)` via `lookup`; `selfID` stands for the graph under validation.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 3: Variable expansion and plan

**Files:**
- Create: `internal/pipeline/expand.go`, `internal/pipeline/plan.go`
- Test: `internal/pipeline/plan_test.go`

**Interfaces:**
- Consumes: Task 2 types.
- Produces:
  ```go
  type Vars struct { Params map[string]string; RunID string; Outputs map[string]map[string]string }
  func Expand(s string, v Vars) (string, error)
  func ExpandParams(p map[string]any, v Vars) (map[string]any, error) // strings recursively, other types unchanged
  type StepState string // pending, running, waiting, succeeded, failed, skipped, cancelled
  func Next(g Graph, params map[string]string, states map[string]StepState) (ready []string, skipped map[string]string)
  type PlanNode struct { ID, Type, Label string; Params map[string]any; WillRun bool; Reason, Error, Parent string }
  func Plan(g Graph, params map[string]string, lookup Lookup) ([]PlanNode, error)
  func Params(g Graph, given map[string]string) (map[string]string, error) // start.params defaults + given; unknown key -> ErrInvalid
  ```
- `Next` (spec §8): a node is decided when every incoming edge's source is final (`succeeded`, `failed`, `skipped`, `cancelled`). It is `ready` when at least one incoming edge is taken; else `skipped` with a reason such as `edge e2: env != "prod"` or `no taken edge: build failed`. A skipped source takes no edge. `start` is ready when it has no state. Only nodes without a state are returned.
- `Plan` assumes every ready node `succeeded`, loops `Next` to a fixed point, expands params, and inlines subflows with ids `<subflowNode>/<childNode>` and `Parent` set. In the plan an unresolved `${steps...}` stays literal; other expansion errors go in `PlanNode.Error`.

- [ ] **Step 1:** Tests. `TestExpand`: `"${param.tag}"` → `"v1"`, `"a-${run.id}"`, `"$x"` unchanged. `TestExpandUnknownVariable`: `${param.nope}`, `${steps.zz.output.k}` with `Outputs` non-nil, and `${foo}` return an error that names the variable. `TestNextConditions`: start →(when env==prod) a; start →(when env!=prod) b; `env=prod`, start succeeded → ready `[a]`, skipped `b` with reason containing `env != "prod"`. `TestNextFailureEdge`: start → build; build →(failure) notify; build →(success) deploy; build failed → ready `[notify]`, `deploy` skipped. `TestPlanInlinesSubflow`: node `s` subflows to child v1 (start → helm) → plan ids `s/start`, `s/helm` with `Parent == "s"`. `TestParamsRejectsUnknown`.
- [ ] **Step 2:** Run `go test ./internal/pipeline -run 'Expand|Next|Plan|Params'`. Expected: FAIL.
- [ ] **Step 3:** Implement. Accepted forms, regex `\$\{(param\.[A-Za-z0-9_-]+|run\.id|steps\.[A-Za-z0-9_-]+\.output\.[A-Za-z0-9_-]+)\}`; any other `${...}` is an error.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 4: Repository and events

**Files:**
- Create: `internal/pipeline/repo.go`, `internal/pipeline/events.go`
- Test: `internal/pipeline/repo_test.go`

**Interfaces:**
- Produces:
  ```go
  type Actor struct { ID, Name string }
  type Pipeline struct { ID, Project, Name string; Version int; Graph Graph; CreatedAt, UpdatedAt time.Time; Versions []VersionInfo }
  type VersionInfo struct { Version int; Author string; CreatedAt time.Time }
  type Run struct { ID, PipelineID string; Version int; ParentRunID, ParentNode string; Params map[string]string; Status, Actor string; CreatedAt time.Time; StartedAt, FinishedAt *time.Time; Error string; Steps []Step }
  type Step struct { RunID, NodeID string; Status StepState; JobName string; Output map[string]string; Log string; StartedAt, FinishedAt *time.Time; Error string }
  type Release struct { PipelineID, Env, Version, RunID string; At time.Time }
  type Event struct { ID int64; At time.Time; ActorID, ActorName, Type, Target string; Data json.RawMessage }
  func NewRepo(db *sql.DB, now func() time.Time) *Repo
  func (r *Repo) Create(ctx context.Context, project, name string, g Graph, a Actor) (Pipeline, error)
  func (r *Repo) Save(ctx context.Context, id string, g Graph, a Actor) (Pipeline, error)
  func (r *Repo) Get(ctx context.Context, id string) (Pipeline, error)
  func (r *Repo) GetVersion(ctx context.Context, id string, v int) (Graph, error)
  func (r *Repo) Lookup(ctx context.Context) Lookup
  func (r *Repo) List(ctx context.Context) ([]Pipeline, error) // without Graph
  func (r *Repo) Delete(ctx context.Context, id string, a Actor) error
  func (r *Repo) CreateRun(ctx context.Context, run Run) (Run, error)
  func (r *Repo) SetRun(ctx context.Context, id, status, errMsg string) error
  func (r *Repo) PutStep(ctx context.Context, s Step) error
  func (r *Repo) AppendLog(ctx context.Context, runID, nodeID, text string) error
  func (r *Repo) GetRun(ctx context.Context, id string) (Run, error)
  func (r *Repo) ListRuns(ctx context.Context, pipelineID string, limit int) ([]Run, error)
  func (r *Repo) ActiveRuns(ctx context.Context) ([]Run, error)
  func (r *Repo) AddRelease(ctx context.Context, rel Release) error
  func (r *Repo) Releases(ctx context.Context) ([]Release, error) // latest per (pipeline, env)
  func (r *Repo) ReleaseHistory(ctx context.Context, pipelineID, env string, limit int) ([]Release, error)
  func (r *Repo) Record(ctx context.Context, a Actor, typ, target string, data any) error
  func (r *Repo) Events(ctx context.Context, typ, target string, limit int) ([]Event, error) // newest first; default 100, max 1000
  ```
- `Save` creates version N+1 and records `pipeline.saved` with `{"from":N,"to":N+1,"before":<graph>,"after":<graph>}`. `Create` and `Save` call `Validate(id, r.Lookup(ctx))` first.
- `Delete`: `ErrConflict` when a run is active, or when the latest version of another pipeline has a subflow to it.
- `SetRun` sets `started_at` on the first `running` and `finished_at` on a final status.
- `AppendLog`: `ponytail: log in a TEXT column, 1 MiB per step, keeps the tail; move to files if logs grow`.
- Event types: `pipeline.created`, `pipeline.saved`, `pipeline.deleted`, `run.started`, `run.finished`, `run.cancelled`, `step.approved`, `step.rejected`, `release.promoted`, `flag.set_by_pipeline`.

- [ ] **Step 1:** Tests against a migrated temp DB (`database.Open`): `TestCreateSaveVersions` (v1, save → v2, `GetVersion(id,1)` is still the old graph, 2 `Versions`, 2 events). `TestSaveValidates` (invalid → `ErrInvalid`, version unchanged). `TestDeleteRefusedWhenCalled`. `TestReleasesLatestPerEnv`. `TestEventsFilter`. `TestAppendLogKeepsTail` (1.5 MiB in, ≤ 1 MiB stored, ends with the last line).
- [ ] **Step 2:** Run `go test ./internal/pipeline -run 'Create|Save|Delete|Releases|Events|AppendLog'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 5: Engine and in-process blocks

**Files:**
- Create: `internal/pipeline/engine.go`, `internal/pipeline/inproc.go`, `internal/pipeline/window.go`
- Test: `internal/pipeline/engine_test.go`, `internal/pipeline/window_test.go`

**Interfaces:**
- Consumes: Tasks 2–4; `store.Store.StateOf(env, key string) (store.State, bool)`, `store.Store.PutState(ctx, env, key string, st store.State) error`, `store.Store.Envs() []store.Env`.
- Produces:
  ```go
  type Flags interface {
      StateOf(env, key string) (store.State, bool)
      PutState(ctx context.Context, env, key string, st store.State) error
      Envs() []store.Env
  }
  func NewEngine(repo *Repo, flags Flags, jobs Jobs, now func() time.Time) *Engine // jobs may be nil
  func (e *Engine) Start(ctx context.Context) error // resumes ActiveRuns
  func (e *Engine) Stop()                           // waits for the run goroutines
  func (e *Engine) StartRun(ctx context.Context, pipelineID string, version int, params map[string]string, a Actor) (Run, error) // version 0 = latest
  func (e *Engine) Cancel(ctx context.Context, runID string, a Actor) error // ErrConflict when final
  func (e *Engine) Decide(ctx context.Context, runID, nodeID string, approve bool, comment string, a Actor) error // ErrConflict unless that approval waits
  func (e *Engine) Subscribe(runID string) (<-chan struct{}, func()) // buffer 1, coalesced
  ```
  `Engine` has an exported field `Tick time.Duration` (poll interval; default 2 s; tests use 10 ms).
- Lifecycle: `pending` → `running` or `waiting` → final. Each change: `PutStep`, then publish.
- Blocks (spec §6):
  - `wait`: sleeps `seconds`, state `waiting`.
  - `approval`: `waiting` until `Decide`; reject → `failed`, error `rejected: <comment>`.
  - `window`: `func NextOpen(now time.Time, days, from, to string) (open bool, at time.Time, err error)` in `window.go`. Days `mon-fri`, `sat,sun`, `*`; times `HH:MM` UTC; `from > to` spans midnight. `mode=fail` fails outside; `mode=wait` waits until `at`.
  - `flag`: `PutState` with `Enabled` and `Default` (param JSON-encoded; missing keeps the current one); rules kept. Records `flag.set_by_pipeline`.
  - `flag_gate`: polls `StateOf` every `Tick` until `enabled` matches, or fails `timeout` after `timeout` s.
  - `http`: 30 s client timeout; status not `expect` (default any 2xx) fails; first 4 KiB of the body to the log.
  - `metric_gate`: `GET <url>/api/v1/query?query=`; first sample of a vector or a scalar; the condition holds on every poll for `for` seconds, one miss fails.
  - `subflow`: child run with `ParentRunID`/`ParentNode`, same actor; the step ends with the child's final status.
  - `promote`: env must be in `Envs()`; `AddRelease`; `release.promoted`.
  - `rollback`: `ReleaseHistory(pipeline, env, 2)`; fewer than 2 → fails `nothing to roll back to`; else starts a run of the older release's run (its pipeline version and params) and waits for it.
- `StartRun` runs `Params(g, given)` and returns `ErrInvalid` before it creates a run.
- Final run status: `failed` when a step failed and no `failure`/`always` edge leaves it; else `succeeded`.

- [ ] **Step 1:** Tests: `TestRunLinear` (start → wait 0 → promote `env=prod version=${param.tag}`; succeeds; release `v1` in prod). `TestApprovalApproveAndReject`. `TestCancelWhileWaiting`. `TestFlagBlockSetsState` (fake Flags: enabled true, default `"on"`). `TestFlagGateTimeout`. `TestHTTPBlock` (httptest returns 500 → step failed; failure edge to a second http that runs; run succeeds). `TestSubflowRunsChild`. `TestRollbackStartsPreviousRun`. `TestEngineResumesAfterRestart` (approval waits; `Stop`; new Engine on the same DB; `Start`; approve; succeeds; `start` step `started_at` unchanged). `TestNextOpen` table: Friday 16:00 with `mon-fri 09:00-15:00` → closed, opens Monday 09:00; `22:00-02:00` at 01:00 → open.
- [ ] **Step 2:** Run `go test -race ./internal/pipeline -run 'Run|Approval|Cancel|Flag|HTTP|Subflow|Rollback|Resume|NextOpen'`. Expected: FAIL.
- [ ] **Step 3:** Implement. One goroutine per run: `Next` → start each ready node in its own goroutine → wait for one to finish → repeat. Store skipped nodes with status `skipped` and the reason in `error`.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 6: Kubernetes client and container blocks

**Files:**
- Create: `internal/pipeline/kube.go`, `internal/pipeline/container.go`
- Modify: `internal/pipeline/engine.go`, `internal/config/config.go` (`KubeAPI`, `KubeTokenFile`, `StepServiceAccount`, `StepNamespace` from `BULLSHIP_KUBE_API`, `BULLSHIP_KUBE_TOKEN_FILE`, `BULLSHIP_STEP_SERVICE_ACCOUNT`, `BULLSHIP_STEP_NAMESPACE`)
- Test: `internal/pipeline/kube_test.go`, `internal/pipeline/container_test.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces:
  ```go
  type JobSpec struct { Name, Namespace, Image string; Command, Args []string; Env map[string]string; SecretEnv string; Timeout time.Duration; ServiceAccount string; Labels map[string]string }
  type JobStatus struct { Done, Failed bool; Message string }
  type Jobs interface {
      Create(ctx context.Context, j JobSpec) error // AlreadyExists -> nil
      Status(ctx context.Context, ns, name string) (JobStatus, error)
      Logs(ctx context.Context, ns, name string) (string, error)
      Delete(ctx context.Context, ns, name string) error
  }
  func NewKube(apiURL, tokenFile, caFile string) (*Kube, error) // *Kube implements Jobs
  func InCluster() (*Kube, error) // KUBERNETES_SERVICE_HOST/PORT and /var/run/secrets/kubernetes.io/serviceaccount/{token,ca.crt}
  func JobName(runID, nodeID string) string
  type JobDefaults struct { Namespace, ServiceAccount string }
  func ContainerSpec(n Node, params map[string]any, runID string, d JobDefaults) (JobSpec, error)
  func ParseOutputs(log string) map[string]string // lines "::output k=v"
  func (e *Engine) SetJobDefaults(d JobDefaults)
  ```
- Images (`ponytail: tags; pin digests once releases are signed`): `helm` → `alpine/helm:3.19.0`; `kubectl`, `rollout_status` → `bitnami/kubectl:1.34`; `build` → `moby/buildkit:v0.25.0-rootless`; `script` → param `image`, default `alpine:3.22`.
- `JobName`: `bs-` + first 8 chars of the run id + `-` + node id lowercased, chars outside `[a-z0-9-]` → `-`, cut to 63, no trailing `-`.
- Job: `backoffLimit: 0`, `ttlSecondsAfterFinished: 3600`, `activeDeadlineSeconds` = timeout (default 1800), labels `app.kubernetes.io/managed-by=bullship`, `bullship.dev/run=<runID>`; pod `restartPolicy: Never`, `runAsNonRoot: true`, seccomp `RuntimeDefault`; container `allowPrivilegeEscalation: false`, `capabilities.drop: [ALL]`. `kubectl` passes the manifest in env `MANIFEST` with `sh -c 'printf %s "$MANIFEST" | kubectl apply -n "$NS" -f -'`. `SecretEnv` → `envFrom.secretRef`.
- The token file is re-read on each request (projected tokens rotate).
- Engine: container kind → store `job_name`, `Create`, poll `Status` every `Tick`; on final, `Logs` → `AppendLog`, `ParseOutputs` → step output. `jobs == nil` → step fails `kubernetes not configured`. `Cancel` → `Delete`.

- [ ] **Step 1:** Tests: `TestJobNameIsDNS1123` (`JobName` with node `Deploy_API` and with a 100-char node id matches `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`, length ≤ 63). `TestContainerSpecHelm` (release=api chart=oci://x version=1.2.3 namespace=prod → args contain `upgrade`, `--install`, `--wait`, `api`, `oci://x`, `--version`, `1.2.3`, `-n`, `prod`). `TestKubeCreateJob` (fake API: `POST /apis/batch/v1/namespaces/prod/jobs`, bearer from the file, body has `backoffLimit` 0 and `runAsNonRoot` true; 409 → nil). `TestKubeLogs` (pods by `job-name=<name>`, then `/log`). `TestContainerStepReattaches` (fake Jobs; engine restart while the step runs; one Job exists; output `digest=sha256:x` stored). `TestParseOutputs`. Config: `BULLSHIP_KUBE_API` without `BULLSHIP_KUBE_TOKEN_FILE` → error.
- [ ] **Step 2:** Run `go test -race ./internal/pipeline ./internal/config -run 'Job|Kube|Container|Outputs'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 7: HTTP API, stream, export

**Files:**
- Create: `internal/server/pipelines.go`
- Modify: `internal/server/server.go` (`App` gets `pipes *pipeline.Repo`, `engine *pipeline.Engine`; `New` builds them; `Close` stops the engine; `Handler` calls `a.pipelineRoutes(mux)`), `internal/server/serve.go` (engine `Start` with the serve context)
- Test: `internal/server/pipelines_test.go`

**Interfaces:**
- Consumes: Tasks 4–6. Actor: `auth.PrincipalFrom(r.Context())` → `Actor{ID, Name}`; the admin token is `{"admin","admin"}`.
- Produces: all routes of spec §9. `POST .../plan` → `{"nodes":[PlanNode]}`. `GET /api/runs/{id}/stream` → `event: run` with the `Run` JSON on connect and after each change, `: ping` every 25 s, ends after the final-status event. `GET /api/releases` → `{"envs":[Env],"releases":[Release]}`. `GET /api/pipelines/export` → `application/yaml`, one document per pipeline (`id, project, name, version, graph`), `---` separated, from a small emitter for this fixed shape (`ponytail: hand-written YAML for one shape; use a library if the shape grows`).
- Kube in `New`: `cfg.KubeAPI` → `NewKube`; else `InCluster()` when `KUBERNETES_SERVICE_HOST` is set; else nil. A failure logs a warning and never stops the start.

- [ ] **Step 1:** Tests with `newTestApp`: `TestPipelineCRUD` (create → version 1; PUT → 2; GET versions/1; DELETE; a server key → 403). `TestPipelinePlanRoute` (`when` edge, `env=dev` → skipped node has a reason). `TestRunRouteAndStream` (approval; open stream; approve; a `run` event with `succeeded`; stream ends). `TestExportYAML` (`name: deploy-api`, `type: helm`). `TestReleasesRoute`. `TestEventsRoute` (`?type=pipeline.created` → 1 item).
- [ ] **Step 2:** Run `go test -race ./internal/server -run 'Pipeline|RunRoute|Export|Releases|EventsRoute'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Gate. Expected: PASS.

### Task 8: Chart and docs

**Files:**
- Create: `charts/bullship/templates/pipelines-rbac.yaml`, `charts/bullship/templates/pipelines-gitexport.yaml`
- Modify: `charts/bullship/values.yaml`, `charts/bullship/templates/statefulset.yaml`, `charts/bullship/templates/serviceaccount.yaml`, `charts/bullship/ci/full-values.yaml`, `README.md` (config table), `docs/arc42.md` (5.2 blocks, 5.4 link to the spec, 8 persistence, 9 ADRs 26–30 for D4, D5, D7, D9, D11)

**Interfaces:**
- Values: `pipelines.enabled: false`, `pipelines.namespaces: []`, `pipelines.stepServiceAccount: ""`, `pipelines.gitExport: {enabled: false, schedule: "*/15 * * * *", repo: "", branch: "main", path: "pipelines", existingSecret: "", image: "alpine/git:2.49.1"}`. The Secret has keys `api-key` and `git-token`.
- Per namespace: `Role` (`batch/jobs`: create, get, list, watch, delete; `pods`, `pods/log`: get, list) and `RoleBinding` to the Bullship service account. Env `BULLSHIP_STEP_SERVICE_ACCOUNT`, `BULLSHIP_STEP_NAMESPACE` (first namespace).
- `automountServiceAccountToken` true only with `pipelines.enabled`.
- CronJob: downloads `/api/pipelines/export`, writes `<path>/pipelines.yaml`, commits only on change, pushes; same pod hardening as the StatefulSet.

- [ ] **Step 1:** Templates and values; `ci/full-values.yaml` turns on `pipelines` with two namespaces and `gitExport`.
- [ ] **Step 2:** Run `make chart`. Expected: lint clean, kubeconform passes.
- [ ] **Step 3:** README and arc42. Go gate. Expected: PASS.

### Task 9: UI: API client, block catalogue, editor

**Files:**
- Modify: `web/package.json`, `web/src/api.ts`, `web/src/store.svelte.ts` (`Page` gains `pipelines`, `runs`, `releases`, `audit`; `ui.pipeline`, `ui.run`), `web/src/App.svelte` (menu section "Pipelines")
- Create: `web/src/pipelines/blocks.ts`, `web/src/pipelines/Canvas.svelte`, `web/src/pipelines/BlockNode.svelte`, `web/src/pipelines/ParamPanel.svelte`, `web/src/pages/Pipelines.svelte`

**Interfaces:**
- `api.ts`: types `Graph`, `GNode`, `GEdge`, `Pipeline`, `Run`, `Step`, `PlanNode`, `Release`, `AuditEvent`; functions `listPipelines`, `getPipeline`, `getPipelineVersion`, `createPipeline`, `savePipeline`, `deletePipeline`, `planPipeline`, `startRun`, `listRuns`, `getRun`, `cancelRun`, `decideStep`, `stepLog`, `listReleases`, `listEvents`, `streamRun(id, onRun): () => void` (fetch + ReadableStream with the Bearer header; the token never goes in a URL).
- `blocks.ts`: `blocks: Record<string, { group: string; label: string; params: { key: string; label: string; kind: 'text'|'number'|'bool'|'textarea'|'env'|'flag'|'pipeline'; required?: boolean; default?: unknown }[]; summary: (p: Record<string, unknown>) => string }>`, the same 17 types and required params as `blocks.go`.
- `Canvas.svelte` props: `graph`, `mode: 'edit'|'plan'|'run'`, `plan?`, `steps?`, `onchange?(g)`, `onselect?(sel: {node?: string; edge?: string} | null)`. One component for all modes.
- `BlockNode.svelte`: label, type, `summary(params)`, status dot; plan mode shows `skipped: <reason>` or the error; a subflow node in plan mode toggles its inlined child nodes.
- Edge label: `on` when not `success`, and `when` as `param op "value"`.
- `Pipelines.svelte`: list (name, project, version) and editor: palette by group (click adds a node), canvas, `ParamPanel` (node params; edge `on` and `when`), Save (shows the new version), Preview (params form from the start block → plan mode), Run (same form → Runs page), version picker (old versions read-only).
- Import `@xyflow/svelte/dist/style.css`; use the tokens of `web/src/app.css`. Check the CSP in the browser console: no violations.

- [ ] **Step 1:** `cd web && npm install --save-exact @xyflow/svelte@<version>`; `npm view @xyflow/svelte time` shows the version is ≥ 14 days old.
- [ ] **Step 2:** `api.ts`, `blocks.ts`, store, menu. `npm run check`. Expected: 0 errors.
- [ ] **Step 3:** Canvas, node, panel, page. `npm run check && npm run build`. Expected: 0 errors.
- [ ] **Step 4:** Manual check: `make build && BULLSHIP_ADMIN_TOKEN=devdevdevdevdevdev ./bullship`; build start → approval → promote; Save; Preview with a `when` edge shows a skipped node; Run. Report what you saw.

### Task 10: UI: runs, releases, audit

**Files:**
- Create: `web/src/pages/Runs.svelte`, `web/src/pages/Releases.svelte`, `web/src/pages/Audit.svelte`
- Modify: `web/src/App.svelte`

**Interfaces:**
- `Runs.svelte`: list (pipeline, version, status, actor, started, duration), pipeline filter; a selected run shows `Canvas` in `run` mode, live via `streamRun`; side panel for a node: status, error, outputs, log (`stepLog`, refreshed while running), Approve/Reject with a comment, Cancel run.
- `Releases.svelte`: rows = pipelines, columns = environments in `listEnvs` order, cell = version, relative time, link to the run. Two env selects compare versions per pipeline and mark differences.
- `Audit.svelte`: events table (time, actor, type, target), type filter; a row shows `data`; `pipeline.saved` shows added, removed and changed node ids.

- [ ] **Step 1:** The three pages. `npm run check && npm run build`. Expected: 0 errors.
- [ ] **Step 2:** Manual check: the Task 9 run shows in Runs with its log, the release in Releases, the events in Audit.
- [ ] **Step 3:** Full gate: `go vet ./... && go test -race -count=1 ./... && make chart && (cd web && npm run check && npm run build)`. Expected: all PASS.
