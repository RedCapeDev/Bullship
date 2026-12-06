# Pipelines module: design

Status: proposed, 2026-12-06. Branch `feat/pipelines`.

## 1. Intent

Bullship becomes a platform with modules. Flags is the first module. Pipelines is the second.

Pipelines replaces the YAML "spaghetti" of tools such as Azure DevOps Pipelines. The pain the user named: templates inside templates, and nobody knows what runs. A pipeline in Bullship is a graph of blocks on a canvas (Svelte Flow). The graph is the source of truth, so what you see is what runs.

The module covers CI and CD: build, test, deploy to Kubernetes, and promotion of a version between environments, as in Kargo. Blocks can start a subflow and change a flag.

## 2. Goals

1. **Visible execution.** Before a run, `plan` shows the full expanded graph: subflows inlined, parameters resolved, skipped blocks with the reason.
2. **Building blocks.** A palette of predefined blocks for the common DevOps work (section 6).
3. **Subflows.** A block runs another pipeline, pinned to a version. A new subflow version never changes a caller silently.
4. **Promotion.** Environments are the existing Bullship environments. A `promote` block records which version is live in which environment. The UI shows a board: environments as columns, the live version in each, and the diff between two environments.
5. **Flags inside pipelines.** A block sets a flag state. A gate block waits for a flag condition.
6. **Free what others sell.** Research (2026-12-06) found these paid-only or missing in OSS tools: promotion windows and freezes, approval gates, automated rollback, audit log, diff before promote, DORA data. Pipelines ships them free.
7. **Audit tables.** Every change to a pipeline and every run is a row in the database, with actor, time and diff.

## 3. Non-goals (this delivery)

- Runners outside Kubernetes (Windows, macOS, VMs). Decision: steps run as Kubernetes Jobs.
- Git as the source of truth. Decision: the database is the source of truth. Git is a one-way export.
- Two-way Git sync and pull-request review.
- RBAC beyond the existing admin key. Planned in B5.
- Multi-cluster. One cluster: the one Bullship runs in.
- Secrets management. Steps reference existing Kubernetes Secrets by name.

## 4. Anti-goals

The design fails, even if it works, when:
- something runs that the plan did not show,
- a subflow changes under a caller without the caller seeing a diff,
- a condition hides in text the canvas does not show,
- Bullship needs an external database, queue or agent to run a pipeline.

## 5. Decisions

| # | Decision | Made by |
|---|---|---|
| D1 | Store pipelines in SQLite, like flags. | user |
| D2 | Audit as database tables. | user |
| D3 | Optional Git export, one way (DB to Git). | user |
| D4 | A container step is a Kubernetes Job. | user |
| D5 | Talk to the Kubernetes API with `net/http` and the in-cluster service account. No `client-go`. | builder call: ADR 1 and 21, minimal dependencies |
| D6 | Environments of the flags module are the promotion stages. | builder call: one concept, not two |
| D7 | A pipeline version is immutable. Saving creates version N+1. A run and a subflow block name a version. | builder call: goal 3 |
| D8 | Conditions are a fixed small language on the edge: `param op value`, `op` in `==`, `!=`. Shown on the canvas. | builder call: anti-goal 3 |
| D9 | One engine goroutine per run. Step state is in SQLite. After a restart the engine resumes runs and re-attaches to Jobs by name. | builder call: one replica (ADR 16) |
| D10 | Admin key only for every pipeline route. | builder call: RBAC is B5 |
| D11 | The `observe` middleware also writes each admin change to table `events`. | builder call: D2 for the whole app, not only pipelines |
| D12 | Svelte Flow `@xyflow/svelte` is the only new npm runtime dependency. | user (Svelte Flow) |

## 6. Blocks

In-process blocks run inside the Bullship process. Container blocks create a Job.

| Type | Kind | Parameters | Does |
|---|---|---|---|
| `start` | in-process | `params` (name, default) | Entry. Exactly one per pipeline. |
| `approval` | in-process | `message` | Waits until an admin approves or rejects the step in the UI or API. |
| `wait` | in-process | `seconds` | Waits. |
| `window` | in-process | `days` (e.g. `mon-fri`), `from`, `to` (HH:MM, UTC), `mode` `wait`\|`fail` | Promotion window. Outside the window it waits for the next opening or fails. |
| `flag` | in-process | `env`, `flag`, `enabled`, optional `default` | Sets a flag state in an environment. |
| `flag_gate` | in-process | `env`, `flag`, `enabled`, `timeout` | Waits until the flag has that `enabled` value. |
| `http` | in-process | `method`, `url`, `body`, `expect` (status) | Webhook, Slack incoming webhook, any HTTP call. |
| `metric_gate` | in-process | `url` (Prometheus), `query`, `op` (`<`,`>`), `value`, `for` (s), `interval` (s) | Verification: the query result must hold the condition for `for` seconds. |
| `subflow` | in-process | `pipeline`, `version`, `params` | Runs another pipeline as a child run. Pinned version. |
| `promote` | in-process | `env`, `version` | Records `version` as live in `env` for this pipeline. |
| `rollback` | in-process | `env` | Starts the last successful run that promoted the previous version to `env`, with its parameters. |
| `container` | Job | `image`, `command`, `args`, `env`, `namespace`, `secret_env` (Secret name), `timeout` | Any step. Logs come from the pod. |
| `helm` | Job (template) | `release`, `chart`, `version`, `namespace`, `values` | `helm upgrade --install --wait`. |
| `kubectl` | Job (template) | `manifest` (YAML), `namespace` | `kubectl apply -f -`. |
| `rollout_status` | Job (template) | `kind`, `name`, `namespace`, `timeout` | `kubectl rollout status`. |
| `build` | Job (template) | `context` (git URL), `dockerfile`, `image`, `secret` (registry) | Builds and pushes an image with BuildKit rootless. |
| `script` | Job (template) | `image`, `script` | `sh -c` with the script. |

Templates are container blocks with a fixed image and command. The plan shows the final image, command and arguments.

Parameter values may use `${param.NAME}`, `${run.id}`, `${steps.NODE.output.KEY}`. A container step writes outputs as log lines `::output key=value`. Nothing else expands. Exception: the `script` text of a `script` block is never expanded. The run params reach the script as env `BS_PARAM_<NAME>` (name in upper case, other characters become `_`).

## 7. Data model (migration 3)

```
pipelines(id TEXT PK, project TEXT, name TEXT, version INTEGER, created_at, updated_at)
pipeline_versions(pipeline_id, version, graph TEXT JSON, author TEXT, created_at, PK(pipeline_id, version))
runs(id TEXT PK, pipeline_id, version, parent_run_id, parent_node, params JSON, status, actor, created_at, started_at, finished_at, error)
run_steps(run_id, node_id, status, job_name, output JSON, log TEXT, started_at, finished_at, error, PK(run_id,node_id))
releases(pipeline_id, env, version TEXT, run_id, at, PK(pipeline_id, env, at))
events(id INTEGER PK, at, actor_id, actor_name, type, target, data JSON)
```

Statuses: run `pending|running|waiting|succeeded|failed|cancelled`; step adds `skipped`.

Graph JSON: `{nodes:[{id,type,label,params,position}], edges:[{id,source,target,on:"success"|"failure"|"always",when?:{param,op,value}}]}`. Save rejects: no or several `start`, cycles, unknown type, missing required parameter, edge to unknown node, subflow cycles across pipelines.

## 8. Engine

- A node runs when every incoming edge is resolved and at least one incoming edge is "taken". An edge is taken when its source finished with a status that matches `on` and its `when` holds. A node with no taken incoming edge is `skipped`, with the reason.
- A run succeeds when no step failed without a taken `failure` edge.
- Cancel stops waits, deletes running Jobs, and marks the run `cancelled`.
- Job name: `bs-<run id short>-<node id>`, labels `app.kubernetes.io/managed-by=bullship`, `bullship.dev/run=<id>`. `ttlSecondsAfterFinished` 3600. `backoffLimit` 0. Pod security: non-root, no privilege escalation, drop all capabilities, `RuntimeDefault` seccomp. The `build` template needs BuildKit rootless and documents its extra needs.
- Plan (`POST /api/pipelines/{id}/plan`) runs the same resolution with all steps assumed `succeeded`. It returns nodes with resolved parameters and `will_run` / `skipped: reason`, subflows expanded inline with ids `parent/child`.

## 9. API (admin key)

```
GET    /api/pipelines                       list
POST   /api/pipelines                       create {project,name,graph}
GET    /api/pipelines/{id}                  latest + version list
GET    /api/pipelines/{id}/versions/{v}
PUT    /api/pipelines/{id}                  save graph -> new version
DELETE /api/pipelines/{id}                  refused while a run is active or a pipeline calls it
POST   /api/pipelines/{id}/plan             {version?, params}
POST   /api/pipelines/{id}/runs             {version?, params}
GET    /api/runs?pipeline=                  list
GET    /api/runs/{id}                       run + steps
GET    /api/runs/{id}/stream                SSE: run snapshot after each change
POST   /api/runs/{id}/cancel
POST   /api/runs/{id}/steps/{node}/approve  {approve: bool, comment}
GET    /api/runs/{id}/steps/{node}/log
GET    /api/releases                        board: pipeline x env -> live version
GET    /api/events?type=&target=&limit=     audit
GET    /api/pipelines/export                YAML bundle of all latest versions (Git export input)
```

## 10. UI

- Menu section "Pipelines": Pipelines, Runs, Releases, Audit.
- Editor: palette on the left (grouped: Flow, Kubernetes, Build, Flags, Gates, Notify), canvas in the middle, parameter panel on the right. Each node shows its type, label and its key parameters. An edge shows `on` and `when` as text.
- "Preview" calls `plan` and paints the canvas: will run, skipped (with reason). Subflows expand in place.
- Run view: the same canvas, nodes coloured by status, live over SSE. Click a node: log, outputs, approve or reject.
- Releases: environments as columns, pipelines as rows, the live version and when it went live. Select two environments to compare versions.

## 11. Git export (D3)

`GET /api/pipelines/export` returns one YAML document per pipeline. Optional chart value `pipelines.gitExport` adds a CronJob that downloads the bundle with an API key and pushes it to a repo with a token from a Secret. Bullship itself never runs git.

## 12. Kubernetes and the chart

- Values: `pipelines.enabled` (default false), `pipelines.namespaces` (list). When enabled, the chart creates a Role and RoleBinding in each listed namespace: Jobs (create, get, list, watch, delete), pods and pods/log (get, list). No cluster-scoped objects. Deploy steps run under their own service account, value `pipelines.stepServiceAccount`, with the rights they use.
- The server reads the in-cluster token and CA from `/var/run/secrets/kubernetes.io/serviceaccount`. Outside a cluster, `BULLSHIP_KUBE_API` and `BULLSHIP_KUBE_TOKEN_FILE` point to an API server. Without either, container blocks fail with a clear error, and in-process blocks still work.
- The chart sets `automountServiceAccountToken: false` today. It becomes true only when `pipelines.enabled`.

## 13. Left to the builder

File layout inside `internal/pipeline`, node visuals, palette icons, polling intervals, exact error texts.

## 14. Risks

- Demand for a visual editor is the least proven need in the research. Mitigation: the API and `plan` work without the UI.
- One replica: runs stop while the pod restarts. They resume after the start (D9).
- The `build` block needs a BuildKit setup that many clusters restrict. It is documented, not hidden.
