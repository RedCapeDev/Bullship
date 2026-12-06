# Rebuild plan: Bullship as a Kubernetes-native feature-flag service

**Status:** proposal, 2026-12-04. Branch `rebuild/k8s-native` (cut from `main` at `b8d958b`).
**Inputs:** the code on `main`, [arc42](arc42.md), the specs under `superpowers/specs/`, and the unmerged draft `docs/suggestions-2026-10.md` on branch `docs/sebastian`.

Sizes: **S** ≤ 1 day, **M** ≤ 1 week.

## 1. Goal

Ship Bullship as an open-source feature-flag service that a team installs with one `helm install`, that stays small, and that never makes an application evaluate a flag wrongly because Bullship restarted.

Three properties define "done":

1. **Light.** One static binary, one SQLite file, no other process. No new Go dependency in this plan.
2. **Reliable.** A Bullship outage means "nobody can change flags". It never means "flags evaluate wrong". No acknowledged write is lost when a pod or node dies.
3. **Helm-native.** The chart passes Pod Security Standards "restricted", works as a subchart, needs no CRDs, hooks or cluster-scoped objects, and a full install needs no manual step in the UI.

## 2. What the code is today

About 4,400 lines of Go in `package main` at the repo root, a Svelte 5 UI embedded with `go:embed`, a Go SDK and a TypeScript SDK. The design is sound and stays: the whole dataset lives in memory, writes go to SQLite first, and clients get changes over SSE.

It is not deployable yet. Evidence:

| Area | Finding | Where |
|---|---|---|
| Lifecycle | Bare `http.ListenAndServe`. No timeouts, no signal handling, no `Shutdown`. `app.Close()` is never called. | `main.go:17`, `app.go:84` |
| Probes | No health, readiness or metrics route. | `app.go:44-80` |
| Logs | Stdlib `log`, unstructured. A generated admin token is written to the log. | `apikeys.go:117` |
| Config | Environment variables only, no validation, no `_FILE` variants. DB path defaults to a relative `bullship.db`. | `config.go:16-34` |
| Durability | `synchronous(NORMAL)`: a node power loss can drop the last commits. | `db.go:6` |
| Evaluation path | Writers hold the global store lock across the SQLite write, so a slow disk blocks every read. | `store.go:303-341` |
| Streams | No write deadline. A stalled client pins a goroutine forever. Streams are cut hard on SIGTERM. | `stream.go:97-137` |
| Replicas | State and stream fan-out are per process. Two pods diverge silently. | `store.go:52-65`, `stream.go:17` |
| Auth | `?key=` is accepted for every key type on stream routes, including admin. Keys can only be created through the API, so an install cannot be automated. | `auth.go:50`, `app.go:58` |
| Bugs | `eq`/`neq`/`in` panic on a JSON array or object in the context. Two data races on key metadata. An empty PUT body resets a flag state. | `eval/eval.go:35-41`, `apikeys.go:175,297`, `errors.go:46` |
| Go SDK | Fixed 30 s wait after a stream drop. No jitter, no dead-connection watchdog. | `sdk/go/client.go:134` |
| TS SDK | Fixed 1 s retry, no jitter. A 404 kills the client for good. `ready()` can hang forever. | `sdk/js/src/index.ts:125,132` |
| UI | Segments, Settings and Playground render hard-coded mock data. | `web/src/App.svelte:69-96`, `web/src/mock.ts` |
| Packaging | No Dockerfile, chart, CI, README, LICENSE or SECURITY.md. `web/dist` is not committed, so a plain `go build` yields an empty UI. | repo root |
| Module path | `go.mod` says `github.com/bullship/bullship`. The repo is `Bullship-Industries/Bullship`. `go get` of the SDK cannot work. | `go.mod:1` |

## 3. Target shape

```
                    ┌──────────── StatefulSet, 1 replica ────────────┐
 UI / API  ──────▶  │ bullship  ──▶ /data/bullship.db (PVC, RWO)      │
 apps (SDK) ─SSE─▶  │ in-memory snapshot serves every read           │
                    └────────────────────────────────────────────────┘
 apps keep the last config in memory and evaluate locally (Go SDK)
```

Decisions, with the reason for each:

- **One replica, on purpose.** SQLite has one writer, and HA is a documented non-goal (`spec-B:23`, `arc42:188`). The chart does not expose a replica count.
- **StatefulSet, not Deployment + `Recreate`.** Same size. A StatefulSet never runs two pods with one identity, and its PVC survives `helm uninstall`. This differs from the October draft; say so if you prefer the Deployment.
- **Reliability comes from the clients, not from server replicas.** The Go SDK already evaluates locally from its last config. This plan makes reconnects well-behaved and documents one rule for applications: gate the readiness probe on `client.Ready()`. A new application pod then waits for flags instead of serving code defaults.
- **Evaluation never waits on disk.** The store takes a separate writer mutex for SQLite and holds the read-write lock only for the in-memory swap.
- **Secrets arrive as files.** `BULLSHIP_ADMIN_TOKEN_FILE`, and the chart takes `auth.existingSecret`. The chart never generates a secret. The server refuses to start without an admin credential instead of logging a generated one.
- **Stdlib only.** `log/slog`, `signal.NotifyContext`, `http.ResponseController`, and a hand-written Prometheus text endpoint (counters and gauges; no histograms yet).
- **No migration hook Jobs.** Migrations keep running at start, as they do now.

## 4. Phases

Each phase lands as its own PR into `rebuild/k8s-native` and adds its own CI job. A phase is done only when its check passes.

### Phase 1 — Runtime hardening (M)

Files: `main.go`, `config.go`, `db.go`, `store.go`, `stream.go`, `auth.go`, `apikeys.go`, `errors.go`, `eval/eval.go`, one new `ops.go`.

1. `http.Server` with `ReadHeaderTimeout` and `IdleTimeout`. No global `WriteTimeout`; streams set a per-write deadline through `ResponseController`.
2. `signal.NotifyContext` for SIGTERM and SIGINT. On signal: the broker closes every stream so the handlers return, `Shutdown` runs with a timeout, then `app.Close()` checkpoints the WAL. There is no drain delay and `/readyz` does not turn 503: with one replica there is no other pod to drain to.
3. `ops.go`: `/livez`, `/readyz`, and `/metrics` on a second listener (`BULLSHIP_METRICS_ADDR`). Metrics: build info, requests by status code, open streams, config version per environment.
4. Subcommands by `os.Args[1]`: `healthcheck` (GET `/readyz`, exit code), `version`. The image has no shell, so `helm test` needs this.
5. Config: validate at start and fail fast. Add `BULLSHIP_ADMIN_TOKEN_FILE`. Remove the token-to-log bootstrap.
6. `slog` JSON logs. One access line per request with the route pattern, never the URL, so `?key=` cannot leak.
7. `synchronous(FULL)`. Writes are human-paced, so the cost is nil.
8. Single-writer guard: `flock` on `<db>.lock` at start. A second process fails with a clear message instead of diverging.
9. Store: writer mutex around SQLite, read-write lock only around the memory swap.
10. Bug fixes from the table in section 2: evaluator panic, the two data races, `?key=` limited to client keys, empty PUT body, raw error text on 500.

**Done when:** `go test -race ./...` passes; a new test starts the server, opens a stream, sends SIGTERM and asserts a clean exit under 5 s with the stream closed; `kill -9` during a write loop loses no acknowledged write.

**Status (2026-12-04): implemented.** Measured on the real binary: SIGTERM with one open stream exits with code 0 in about 20 ms; `kill -9` during a write loop kept 238 of 238 acknowledged writes; a second process on the same file is refused.

Differences from the list above:

- Metrics do not report a config version. The version is a process-local counter, so it means nothing across a restart.
- `BULLSHIP_LOG_LEVEL` is new. Successful requests log at `debug`; the default level shows 5xx, 401 and 403 only.
- `decode` sets a 30 s read deadline for request bodies, which closes the slow-body hole that `ReadHeaderTimeout` leaves.
- The TypeScript SDK now sends its key in the `Authorization` header. This came forward from phase 5, because the server no longer accepts a server key in `?key=`. The SDK unit test is updated but was not run (no `node_modules`); the SDK was checked end to end against the real server with both key types.
- New environment variables: `BULLSHIP_ADMIN_TOKEN_FILE`, `BULLSHIP_METRICS_ADDR`, `BULLSHIP_LOG_LEVEL`. `arc42.md` still describes the old `?key=` rule and the token bootstrap; phase 6 updates it.

Two independent reviews (Go, security) ran on the diff. Fixed from them:

- Revoking a key ends all open streams (`Broker.Kick`). A stream is authenticated only when it opens, so a revoked key kept its stream before.
- `?context=` on the flag stream is capped at 8 KiB. The server keeps it in memory for the life of the stream.
- `serve` closes the HTTP server before it returns on a listener error, so no handler runs against a closed database.
- The metrics server has an `IdleTimeout`.

Known gaps, with the phase that closes them:

| Gap | Where |
|---|---|
| No cap on open streams per key or in total. A client key is public, so anyone can open many. The cap needs the memory cost of one stream. | Closed in phase 3: `BULLSHIP_MAX_STREAMS`, one cap in total |
| The metrics port has no authentication. | Closed in phase 3: `ClusterIP` only, and the `NetworkPolicy` blocks it by default |
| The TypeScript SDK reconnects every 1 s with no backoff. | Done in phase 5 |
| Every route that reads a body calls `decode`, which sets a deadline. A route that reads no body (GET, DELETE) sets none, so a client can hold one connection with a slow body that nobody reads. | Accept; the cost is one connection per client. An ingress in front limits it. |
| The admin token is checked for length only, and the value from the environment variable is not trimmed. | Accept; the chart generates the token |
| 401 and 403 log lines carry no client address or key ID. | Add when someone needs audit logs |

### Phase 2 — Container image (S)

1. `Dockerfile`, three stages: Node builds `web/dist`, Go builds with `CGO_ENABLED=0 -trimpath`, final stage is `gcr.io/distroless/static:nonroot` pinned by digest. Go cross-compiles for `amd64` and `arm64` without QEMU.
2. `.dockerignore`.
3. `Makefile` with `web`, `build`, `test`, `image`, `chart`. CI calls the same targets.
4. Delete the three mock UI pages and `web/src/mock.ts`. A release must not show fake data.

**Done when:** `docker run` with a token file serves the UI and `/readyz`; the image runs as UID 65532 with a read-only root filesystem. Record image size and idle memory; targets are under 30 MB and under 50 MiB. Both targets are estimates until measured.

**Status (2026-12-05): implemented.** Measured on `linux/arm64` with the container started as `--read-only --cap-drop ALL --security-opt no-new-privileges`:

| What | Result |
|---|---|
| Image size | 23.8 MB (target: under 30 MB) |
| Idle memory, empty database | 4.8 MiB (target: under 50 MiB) |
| Idle memory, 51 flags | 6.2 MiB |
| Memory per open flag stream | about 40 KiB (1000 streams: 46 MiB; 4000 streams: 165 MiB) |
| One flag change with 4000 streams open | all 4000 got the event; memory rose by 12 MiB |
| Process user | UID and GID 65532, no capabilities, `NoNewPrivs: 1` |
| `docker stop` | exit code 0 in 0.16 s |
| Restart | the flag and its state are still there |
| Build for `linux/amd64` and `linux/arm64` together | works; Go cross-compiles, no emulated build step |

Differences from the list above:

- The `Makefile` has no `chart` target yet; phase 3 adds it with the chart. It has a `run` target, which starts the image on `http://localhost:8080` with a generated token in `.admin-token`.
- The version comes from `-ldflags "-X main.stamped=…"`. The image build has no `.git` directory, so the Go toolchain cannot stamp it.
- The image has a `HEALTHCHECK` that calls `bullship healthcheck`. Kubernetes ignores it; docker and compose use it.
- The build stages use tags (`node:24-alpine`, `golang:1.27-alpine`). Only the final stage is pinned by digest, because only it ships.

Inputs for phase 3:

- A stream costs about 40 KiB, so the stream cap and the memory limit are one decision. For example, a 128 MiB limit holds about 2000 streams with headroom.
- After the clients leave, the Go runtime gives memory back slowly: 237 MiB fell to 95 MiB in 3 minutes and to 33 MiB in 7. Set `GOMEMLIMIT` from the memory limit in the chart, so the runtime collects harder near the limit instead of the kernel killing the pod.

Found on the way, not fixed: the API accepts a rule condition with an unknown field or an empty `attr` and stores it. Such a rule does not do what the user wanted, and the user gets no error. Fix with the validation work in the frozen feature milestones, or earlier if a user hits it.

### Phase 3 — Helm chart (M)

`charts/bullship/`, version in lockstep with the app.

- `StatefulSet` (1 replica), `volumeClaimTemplates` 1 Gi `ReadWriteOnce`, mounted at `/data`. `ReadWriteOncePod` is a values option; whether kind's default provisioner supports it is unverified.
- `Service` (ClusterIP, named ports `http` and `metrics`), `ServiceAccount` with `automountServiceAccountToken: false`.
- Security context: non-root 65532, `readOnlyRootFilesystem`, drop all capabilities, `seccompProfile: RuntimeDefault`. `/tmp` is an `emptyDir`.
- Startup, liveness and readiness probes on the serving port.
- Resources: requests `25m` / `64Mi`, memory limit `256Mi`, no CPU limit. Adjust after the phase 2 measurement.
- `auth.existingSecret` is required; the template fails with a one-line fix if it is missing.
- Off by default: `Ingress` (class name only, no controller annotations), Gateway API `HTTPRoute`, `NetworkPolicy` (deny all egress; the server calls nothing), `ServiceMonitor`.
- `values.schema.json`, `NOTES.txt`, a `helm test` pod that runs `/bullship healthcheck`.
- Escape hatches: `extraEnv`, `extraVolumes`, `extraVolumeMounts`, `sidecars`, `podAnnotations`, scheduling fields.
- Subchart-safe: every name goes through the `fullname` helper; nothing is cluster-scoped.

**Done when:** `helm lint --strict` and `kubeconform` pass; CI installs the chart with chart-testing on kind into a namespace that enforces `restricted`, runs `helm test`, deletes the pod with `--grace-period=0`, and reads back a flag written before the delete.

**Status (2026-12-05): implemented.** `make chart` runs the lint and schema checks. `make chart-e2e` runs `hack/chart-e2e.sh` on a throwaway kind cluster with its own kubeconfig. Results on kind v0.33:

| Check | Result |
|---|---|
| `helm lint --strict`, smallest and fullest values | pass |
| `kubeconform -strict` | all core objects valid; `HTTPRoute` and `ServiceMonitor` skipped (no schema) |
| Namespace that enforces `restricted` | the pod is admitted |
| `helm test` | pass, also when the NetworkPolicy lets in one other namespace only |
| SIGKILL of the server process on the node | the flag is still there |
| Forced pod delete (`--grace-period=0 --force`) | the flag is still there |
| `helm upgrade` to a higher chart version | pass |
| `helm uninstall`, then install again | the PVC stays and the flag is back |
| NetworkPolicy on kind | the API port answers; the metrics port is blocked |
| `ReadWriteOncePod` on kind | works |
| As a subchart, with `global` values and a dependency condition | renders; names are `<release>-bullship` |
| Stream cap in the cluster (`streams.max=2`) | the third stream gets 503 and `Retry-After` |
| Worst-case memory: 1000 streams, each with the largest request the server accepts, 256 MiB limit | 195 MiB; the container is not killed and the API still answers in 3 ms |

Server changes that came with the chart:

- `BULLSHIP_MAX_STREAMS` caps the open streams. Above it the server answers 503 with `Retry-After: 5` and logs at `warn`. The metric `bullship_stream_clients_max` reports the cap.
- The Go runtime gets a soft memory limit of 80 % of the container limit. The binary reads the cgroup v2 file itself, so the chart needs no `GOMEMLIMIT` arithmetic. Set `GOMEMLIMIT` to override it.
- `MaxHeaderBytes` is 32 KiB. A stream keeps its request line and headers in memory, and the default of 1 MiB let one stream hold that much.

Differences from the list above:

- `streams.max` defaults to 1000, not to a number from the typical cost. A stream costs about 40 KiB, but a client that sends the largest request makes it cost about 190 KiB, and a client key is public. 1000 worst-case streams fit in the 256 MiB limit.
- `podManagementPolicy: Parallel`. With the default, a pod that never gets ready blocked every later `helm upgrade`; this was reproduced on kind with a wrong image tag. The field cannot change after the first install.
- The Service is always `ClusterIP`, with no `service.type` value, so the metrics port cannot be published by accident.
- `ingress.hosts` is a list of host names. The path is always `/`, because the UI loads its files from absolute paths.
- The security contexts are values. OpenShift users must remove the fixed user and group IDs.
- No chart-testing (`ct`). There is one chart and two values files; the script calls `helm` directly. The CI workflow is phase 6 and calls `make chart chart-e2e`.
- `HTTPRoute` and `ServiceMonitor` are rendered and linted only. kind has neither resource, so they were not installed.

Known gaps:

| Gap | Where |
|---|---|
| The TypeScript SDK retries a 503 every second, does not read `Retry-After`, and `ready()` never settles above the cap. The server does not expose `Retry-After` to browsers through CORS. | Done in phase 5 |
| The cap is one number for all keys, so one client key can use it all. | Cap per key, or rate-limit at the ingress, when tenants must be isolated |
| Connections that are not streams are not capped. An idle keep-alive connection lives for 2 minutes and needs no key. | Limit connections at the ingress |
| The `HTTPRoute` has no timeout settings. Whether a gateway cuts a long stream depends on the gateway. | Check with the first user of Gateway API |
| No `persistence.existingClaim` and no `service.type`. | Add when someone asks |

### Phase 4 — Zero-touch install and data safety (M)

1. **Static API keys from a Secret** (`BULLSHIP_KEYS_FILE`: name, type, environment, token per line). They load into the in-memory key map at start and have no database row. An application chart can then reference the same Secret, and `helm install` of app plus Bullship needs no click in the UI.
2. `bullship backup <path|->`: `VACUUM INTO` a temp file, stream it out. Works with `kubectl exec` in a distroless image.
3. `docs/operations.md`: backup, restore, upgrade (N-1 to N, forward-only migrations, roll back by restore), and a tested Litestream sidecar example that uses the chart's `sidecars` value.

**Done when:** a restore drill on kind passes: back up, delete the PVC, reinstall, restore, flags and keys are back.

**Status (2026-12-05): implemented.** Procedures are in `docs/operations.md`. Results on kind v0.33:

| Check | Result |
|---|---|
| Go tests with `-race` (static key lines, backup, restore, refused files, a start that dies halfway through a restore, a restore from a file with a WAL) | 119 pass |
| Static key from a Secret, through the chart | the key reads `/api/environments/production/config` |
| Restore drill in `hack/chart-e2e.sh`: back up, uninstall, delete the PVC, install, restore, restart | the flag and an API key made in the API are back |
| Phase 3 checks (SIGKILL, forced delete, upgrade, `helm test`) | still pass |
| Litestream 0.5.19 sidecar, namespace that enforces `restricted`, `rclone serve s3` as the store | replicates; a restart skips the restore; after the PVC is deleted the data comes back from the replica |
| `bullship restore` with the Litestream sidecar running | the replica follows the restored data |
| Restore to a point in time from the replica | the state at that time is back |

Differences from the list above:

- `BULLSHIP_KEYS`, not `BULLSHIP_KEYS_FILE`: one key per line with the path of its token file. The chart builds the list from `staticKeys` and mounts each token from its Secret, so tokens never appear in the pod spec. A change to the list changes the pod template and restarts the pod.
- Static keys are `server` or `client`, never `admin`. The UI marks them "Static" and has no Revoke button for them.
- `bullship restore` is new. The image has no shell, so a restore must be a command too. The server keeps the data in memory, so a restore cannot happen under it: the command checks and stages the file, and the next start swaps it in under the lock, before the database opens.
- A new `initContainers` value, for the Litestream restore before the server starts.

Known gaps:

| Gap | Where |
|---|---|
| Roll back after a schema change is documented but not run: no release has a schema change yet. | First release with a migration |
| The chart has no scheduled backup. A CronJob cannot `kubectl exec` without RBAC, and the server holds the volume. | Litestream, or a cron job outside the cluster |
| `bullship.db.before-restore` stays on the volume until the next restore. The image has no shell to delete it. | Add a cleanup command if the volume gets tight |
| A new static key token needs a restart; the server does not watch the files. | Add when someone needs rotation without a restart |
| Litestream was tested with `rclone serve s3`, not with AWS S3 or with workload identity. | Check with the first user on a cloud |

### Phase 5 — Client resilience (S)

1. Go SDK: exponential backoff with full jitter (1 s to 30 s) in place of the fixed 30 s; reconnect when no byte arrives for two heartbeat periods; `http.Client` with dial and header timeouts.
2. TS SDK: the same backoff and watchdog; retry on 404 and 5xx; stop only on 401 and 403; `ready({ timeoutMs })`.
3. README section "Run it safely": gate readiness on `Ready()`, both defaults are the safe state.

**Done when:** an integration test restarts the server under 50 connected clients; every client reconnects, no value changes during the gap, and reconnect times are spread, not synchronised.

**Status (2026-12-06): implemented.** Results:

| Check | Result |
|---|---|
| `TestSDKClientsSurviveARestart`: 50 Go SDK clients, graceful stop, 200 ms down, start on the same address and database | every client opens a new stream (0.2 s to 3 s after the restart); no client reads a changed value during the gap; no 100 ms window holds more than half of them; a change after the restart reaches all 50 |
| Same test with a fixed 1 s wait in place of the jitter | fails: 50 of 50 clients come back within the same 100 ms |
| Go SDK: a stream that goes quiet, backoff bounds | replaced after `staleAfter`; waits are random, capped, and grow |
| TS SDK (vitest): 50 clients lose their streams at once | they come back spread over about 1 s; a fixed wait fails the test |
| TS SDK: 404 and 502 retried, 403 stops, `ready({ timeoutMs })`, `Retry-After` on 503 and its cap, quiet stream replaced, a bad event closes its connection | 15 pass; each test fails when its fix is removed |
| Go tests with `-race` | 122 pass |

Differences from the list above:

- No custom `http.Client` in the Go SDK. The watchdog starts before the request, so it also ends a dial or a response that never comes; the config GET has a 10 s timeout. The default transport already limits the dial to 30 s.
- `PollInterval` (Go) and `reconnectMs` (TS) keep their names and are now the longest wait, default 30 s. In TS, `reconnectMs` was a fixed 1 s wait. The TS watchdog is the new option `idleMs`.
- The TS SDK waits for `Retry-After` on a 503, capped at `reconnectMs`, and the server now sends `Access-Control-Expose-Headers: Retry-After`, so a browser can read it. The Go SDK ignores `Retry-After`: with no stream it polls the config, which has no cap.
- From the review: the TS SDK no longer uses `AbortSignal.any` (missing in browsers before 2024), always closes its connection when a stream ends, treats a `reconnectMs` or `idleMs` that is not positive as the default, and `getValue` reads only the flag map's own keys (`getValue('constructor', x)` gave `Object`).
- The README has only the "Run it safely" section. Phase 6 adds the rest.

Known gaps:

| Gap | Where |
|---|---|
| The TS SDK has no error callback. A failed attempt is silent until `ready()` rejects or times out. | Add `onError` when someone needs to log reconnects |
| The 50-client check for the TS SDK uses a fake server in vitest, not the real server. The Go test covers the real server. | Phase 6 CI can run the TS SDK against the built binary |
| The TS SDK sends the evaluation context in the stream URL, so user attributes (an email, a user ID) can land in proxy and ingress logs. The key already moved to a header for this reason. | Done in phase 6: the `Bullship-Context` header |
| A `change` listener that throws, or a malformed event, ends the stream and the client reconnects once. Older than this phase. | Catch per listener when someone hits it |
| The Go SDK reports the end of every stream to `OnError`, also a clean end at a restart, and a failed attempt reports twice (stream and config). Older than this phase. | Separate "stream ended" from errors if the logs get noisy |

### Phase 6 — Open-source release (M)

1. `LICENSE`, `README.md` (what it is, `docker run`, `helm install`, config table, reliability model), `SECURITY.md` with private reporting, `CONTRIBUTING.md` with DCO sign-off.
2. Fix the module path to match the repo (see decision D2).
3. `.github/workflows/ci.yml`: vet, race tests, `govulncheck`, UI check and build, SDK tests, chart lint and kind install. Actions pinned by commit SHA. `dependabot.yml` for Go, npm, Actions and Docker.
4. `.github/workflows/release.yml` on `v*` tags: multi-arch image to `ghcr.io/bullship-industries/bullship`, chart to `oci://ghcr.io/bullship-industries/charts`, keyless cosign signatures, SBOM attestation from buildx.
5. Update `arc42.md` sections 7, 8 and 9 with the decisions in section 3 of this plan. Mark the stale statements listed by the docs review.

**Done when:** tag `v0.1.0` produces a signed image and chart, and `helm install bullship oci://…` on a clean cluster reaches Ready with the documented two commands.

**Status (2026-12-06): implemented, not released.** The "done when" needs a push, a merge to `main` and the tag. Rehearsal results:

| Check | Result |
|---|---|
| Every CI job on a clean copy of the tree (tracked and new files, no `node_modules`) | gofmt clean; 123 Go tests pass with `-race`; govulncheck clean after the Go bump below; UI check 0 errors, build ok; TS SDK 15 tests and build ok; chart lint ok, kubeconform 4 of 4 valid |
| `make chart-e2e` on kind | ok: Pod Security "restricted", `helm test`, SIGKILL and forced delete, upgrade, static keys, restore drill |
| Release rehearsal against a local registry | two-platform image with SBOM (17 SPDX packages per platform) and provenance; `version` prints the tag on amd64 and arm64; the tag check accepts `v0.1.0` and refuses `v0.2.0`; the digest is parsed from `helm push`; cosign sign and verify for image and chart (with a key: keyless needs GitHub's OIDC); `helm template` from the OCI chart |
| `actionlint` on both workflows | clean |
| Stream context header | the header wins over `?context=`; a header that is not base64 gives 400; the 8 KiB limit applies to the decoded context; the TS SDK sends no query string |

Differences from the list above:

- govulncheck found GO-2026-6859 (an HTTP/1 server crash, a `MaxBytesReader` header race in `net/http`), fixed in Go 1.27.4. `go.mod` now says `go 1.27.4`: CI, the image build and SDK users get the fix, and a build with an older Go and `GOTOOLCHAIN=local` (as in the `golang` image) stops.
- The release workflow publishes only a commit that is on `main`, so a stray tag cannot publish.
- The TS SDK is not on npm yet. The README says so.
- From the review: `SECURITY.md` said the Service has no metrics port (it has one, ClusterIP only); the admin token is optional when the database has an active admin key; the DCO check skips Dependabot by PR author, not by the person who runs the job.

Known gaps:

| Gap | Where |
|---|---|
| Owner steps before `v0.1.0`: make the GHCR packages `bullship` and `charts/bullship` public after the first release; turn on private vulnerability reporting; rename the repo to lower case (D2); sign off the earlier commits of this branch, or the DCO check fails | Repository settings, `git rebase --signoff main` |
| `go get` of the Go SDK pulls the whole module, SQLite included | Move `sdk/go` to its own module when someone asks |
| A context over about 6 KB decoded makes a header over the default 8 KiB buffer of ingress-nginx | Raise `large_client_header_buffers`, or keep contexts small |
| The DCO check uses the base SHA of the event. A re-run after `main` moved can list commits from `main` | Use the merge base if it happens |
| No protection rule for `v*` tags | A tag ruleset in the repository settings |
| The TS SDK runs against a fake server only (from phase 5) | A CI job against the built binary |

## 5. Not in this plan

Each item has the trigger that brings it back.

| Item | Add when |
|---|---|
| Read-only relay replicas (same binary, stateless Deployment, PDB, rolling updates) | Applications need remote evaluation to stay up during a Bullship restart, or TS-SDK cold starts during an outage become a real complaint. |
| OFREP endpoints (`/ofrep/v1`) | A team wants OpenFeature providers instead of the first-party SDKs. The evaluate routes already exist, so the adapter is small. |
| PostgreSQL | Never, unless the "one binary, one file" goal is dropped (`spec-B:27-30`). |
| Flags declared in Helm values (seed file) | A team asks for flags in Git. Create-only semantics, so the UI stays the source of truth. |
| Histograms, tracing, `client_golang` | Latency questions that counters cannot answer. |
| GoReleaser and bare binaries | Someone wants to run it outside a container. |
| Docker Compose file, PDB, HPA, CPU limits, CRDs, an operator | Not planned. One replica makes each of them useless or harmful. |
| Feature milestones B3 to B10, M3 to M5 | After `v0.1.0`. Recommended: freeze them until this plan ships. |

## 6. Owner decisions

None of these blocks phases 1 to 5.

| # | Decision | Option A | Option B | Pick | Needed by |
|---|---|---|---|---|---|
| D1 | Licence | Apache-2.0 for everything | AGPL-3.0 for the server, Apache-2.0 for chart and SDKs (the October draft's pick) | **A**: firms that ban AGPL cannot adopt B, and a chart meant to be embedded lives on adoption. | Phase 6 |
| D2 | Module path | `github.com/bullship-industries/bullship`, and rename the repo to lower case | Keep `github.com/bullship/bullship` and move the repo to that organisation | **A**: one free rename, no new organisation. | Phase 6 |
| D3 | Client strategy | Keep and harden the two first-party SDKs (what `main` built) | Drop them for OFREP plus a relay (the October draft) | **A**: already built, already fail-static for Go; OFREP stays a later add-on. | Phase 5 |

## 7. Local prerequisites

Present: Go 1.27.3, Docker 29.8.2, Helm 4.3.1, kubectl 1.33.9. Missing: `kind` (needed for the phase 3 and 4 checks; `brew install kind`).
