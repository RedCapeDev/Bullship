---
title: Pipelines
description: How deployment pipelines work in Bullship, with every block type and param, graph rules, run states, triggers, export and HTTP API.
---

# Pipelines

A pipeline is a graph of blocks that builds, tests and deploys software. You edit it on a canvas in the UI or send it as JSON. A run executes one saved version of a pipeline. Some blocks run inside the Bullship server, and container blocks run as Kubernetes Jobs.

## Permissions

Every pipeline, run and release route needs admin access: the admin token, an admin key without a service account, or a user or service account with the root role `admin`. All other callers get 403.

## Pipeline graph rules

A pipeline graph has `nodes` and `edges`. The server validates the graph when you create or save a pipeline and returns 400 when a rule fails.

| Node field | Type | Meaning |
|---|---|---|
| `id` | string, 1 to 64 of `a-z`, `0-9`, `.`, `_`, `-` | Unique in the graph. |
| `type` | string | A block type from this page. |
| `label` | string | Text on the canvas. |
| `params` | object | Block params. |
| `position` | `{"x": number, "y": number}` | Canvas position. |

| Edge field | Type | Meaning |
|---|---|---|
| `id` | string, required | Unique among edges. |
| `source`, `target` | node id, required | Must exist. |
| `on` | `success` (default), `failure` or `always` | Which source result takes the edge. |
| `when` | `{"param": string, "op": "==" or "!=", "value": string}`, optional | Condition on a run param. A param that does not exist compares as an empty string. |

- A graph has exactly one `start` block. The `start` block has no incoming edge.
- A graph has no cycle.
- Each required param of a block is present and not empty.
- A `subflow` block names an existing pipeline version, and subflows do not call themselves, directly or through other pipelines.

### When a block runs

A block waits until the sources of all its incoming edges have finished. It runs when at least one incoming edge is taken. An edge is taken when the source status matches `on` and `when` holds. `success` matches `succeeded`, `failure` matches `failed`, and `always` matches `succeeded`, `failed` and `cancelled`. An edge from a skipped block is never taken. A block with no taken edge, or with no incoming edge other than `start`, is skipped and records the reason. Blocks that are ready run in parallel.

## Param expansion

String params of a block, including strings inside lists and maps, can use these references:

| Reference | Value |
|---|---|
| `${param.NAME}` | A run param. |
| `${run.id}` | The id of the run. |
| `${steps.NODE.output.KEY}` | An output of a finished block. `NODE` and `KEY` use `A-Z`, `a-z`, `0-9`, `_`, `-`. |

Any other `${...}` text fails the step with `unknown variable`. There is no escape, so shell variables such as `${HOME}` cannot appear in expanded params. The `script` param of a `script` block is the exception: it is never expanded.

A node whose id contains `.` cannot be referenced in `steps`.

## Block types

| Type | Group | Runs in | Required params |
|---|---|---|---|
| `start` | Flow | server | none |
| `approval` | Flow | server | none |
| `wait` | Flow | server | `seconds` |
| `subflow` | Flow | server | `pipeline`, `version` |
| `window` | Gates | server | `days`, `from`, `to` |
| `metric_gate` | Gates | server | `url`, `query`, `op`, `value` |
| `flag` | Flags | server | `env`, `flag`, `enabled` |
| `flag_gate` | Flags | server | `env`, `flag`, `enabled` |
| `http` | Notify | server | `url` |
| `promote` | Release | server | `env`, `version` |
| `rollback` | Release | server | `env` |
| `container` | Kubernetes | Job | `image` |
| `helm` | Kubernetes | Job | `release`, `chart`, `namespace` |
| `kubectl` | Kubernetes | Job | `manifest` |
| `rollout_status` | Kubernetes | Job | `kind`, `name` |
| `build` | Build | Job | `context`, `image` |
| `script` | Build | Job | `script` |

### start

The entry block. It declares the run params.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `params` | list of `{"name": string, "default": string}` | no | empty | Run params. A param without a string `default` needs a value at run time. |

Run param values are strings. A run or plan returns 400 for a missing value or an unknown param name.

### approval

Waits until an admin approves or rejects the step. There is no timeout. A rejection fails the step with `rejected:` and the comment.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `message` | string | no | empty | Text shown on the canvas. |

### wait

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `seconds` | number | yes | none | Time to wait, counted from the start of the step. |

### subflow

Runs another pipeline as a child run, pinned to a version. A new version of the called pipeline does not change the caller. The step succeeds when the child run succeeds. Its output `run` is the child run id.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `pipeline` | string | yes | none | Pipeline id. |
| `version` | positive integer (JSON number) | yes | none | Pipeline version. |
| `params` | object | no | empty | Run params of the child. |

### window

Holds or fails a run outside a weekly time window. All times are UTC.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `days` | string | yes | none | `sun` to `sat`, ranges such as `mon-fri`, a comma list, or `*`. |
| `from` | `HH:MM` | yes | none | Opening time. |
| `to` | `HH:MM` | yes | none | Closing time. A `to` that is not after `from` means the next day, so equal times give 24 hours. |
| `mode` | `wait` or `fail` | no | `wait` | Outside the window, wait for the next opening or fail the step. |

### metric_gate

Queries Prometheus and fails the step as soon as the condition is false.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `url` | string | yes | none | Prometheus base URL. The block calls `/api/v1/query`. |
| `query` | string | yes | none | PromQL. The result is a scalar, or a vector whose first sample counts. |
| `op` | `<` or `>` | yes | none | The sample must be below or above `value`. |
| `value` | number | yes | none | Threshold. |
| `for` | seconds, 0 to 86400 | no | `0` | How long the condition must hold. `0` means one successful query. |
| `interval` | seconds, above 0 to 86400 | no | `2` | Time between queries. Values under 2 become 2. |

An empty vector, a query error or a status other than 200 fails the step. The block does not retry. Each sample is written to the step log.

### flag

Sets the flag state of a flag in an environment. It keeps the rules.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `env` | string | yes | none | Environment key. |
| `flag` | string | yes | none | Flag key. |
| `enabled` | boolean, or `"true"` or `"false"` | yes | none | New enabled value. |
| `default` | any JSON value | no | unchanged | New default value. The UI field sends a string. |

The step fails with `change request required` where the environment requires a [change request](change-requests.md). It records the event `flag.set_by_pipeline`.

### flag_gate

Waits until a flag state has the given `enabled` value. It checks every 2 seconds.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `env` | string | yes | none | Environment key. |
| `flag` | string | yes | none | Flag key. |
| `enabled` | boolean, or `"true"` or `"false"` | yes | none | Value to wait for. |
| `timeout` | seconds | no | no timeout | The step fails with `timeout` after this time. |

### http

Sends one HTTP request, for example to a webhook.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `url` | string | yes | none | Request URL. |
| `method` | string | no | `GET` (the UI preselects `POST`) | HTTP method. |
| `body` | string | no | empty | Sent with `Content-Type: application/json` when not empty. |
| `expect` | status code | no | any 2xx | Required status code. |

The request times out after 30 seconds and is not retried. You cannot set headers. The output `status` is the status code. The step log holds the method, the status and the first 4096 bytes of the response.

### promote

Records a version as live in an environment for this pipeline. It deploys nothing by itself. The releases show on the Releases page and as markers on the [Monitoring page](monitoring.md).

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `env` | string | yes | none | An existing environment. |
| `version` | string | yes | none | Version label. |

### rollback

Finds the newest release of this pipeline in `env` whose version differs from the current one and whose run succeeded. It starts that pipeline version again with the same run params, as a child run. It fails with `nothing to roll back to` when there is none.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `env` | string | yes | none | Environment key. |

## Container blocks

Container blocks create one Kubernetes Job each. All accept these params:

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `namespace` | DNS label | no, yes for `helm` | `BULLSHIP_STEP_NAMESPACE` | Namespace of the Job. The server needs rights there. |
| `timeout` | seconds, or a duration such as `10m`, at least 1s | no | 1800 seconds | Job deadline. |

### container

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `image` | string | yes | none | Container image. |
| `command` | string or list of strings | no | image entrypoint | Command. |
| `args` | string or list of strings | no | image default | Arguments. |
| `env` | object with scalar values | no | empty | Environment variables. |
| `secret_env` | string | no | none | Secret in the same namespace. All its keys become environment variables. |

### helm

Runs `helm upgrade --install --wait` with the image `alpine/helm:3.19.0`.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `release` | string, not starting with `-` | yes | none | Release name. |
| `chart` | string, not starting with `-` | yes | none | Chart reference. |
| `namespace` | DNS label | yes | none | Release namespace. |
| `version` | string | no | latest | Chart version. |
| `values` | YAML string | no | none | Values file content. |

### kubectl

Runs `kubectl apply -f -` with the image `alpine/kubectl:1.34.2`.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `manifest` | YAML string | yes | none | Manifest to apply. |

### rollout_status

Runs `kubectl rollout status` with the image `alpine/kubectl:1.34.2`. With `timeout`, kubectl gets `--timeout` and the Job deadline is 60 seconds longer.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `kind` | string, not starting with `-` | yes | none | For example `deployment`. |
| `name` | string, not starting with `-` | yes | none | Resource name. |

### build

Builds and pushes an image with rootless BuildKit (`moby/buildkit:v0.25.0-rootless`).

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `context` | string | yes | none | Build context, for example a Git URL. |
| `image` | string without commas or spaces | yes | none | Image to push. |
| `dockerfile` | string | no | `Dockerfile` | Dockerfile name. |
| `secret` | string | no | none | Registry Secret with the key `.dockerconfigjson`. |

### script

Runs the text with `sh -c`.

| Param | Type | Required | Default | Meaning |
|---|---|---|---|---|
| `script` | string | yes | none | Shell script. Never expanded. |
| `image` | string | no | `alpine:3.22` | Container image. |

Each run param reaches the script as the variable `BS_PARAM_` plus the name in upper case, with other characters replaced by `_`. Two params that map to the same variable fail the step.

```bash
echo "deploying $BS_PARAM_TAG"
```

### Job settings

Every Job runs as user and group 65532, with `runAsNonRoot`, the `RuntimeDefault` seccomp profile, no privilege escalation and all capabilities dropped. `HOME` is `/tmp`. An image that needs root does not run. A Job has no retries (`backoffLimit: 0`), is removed 3600 seconds after it ends, and has the labels `app.kubernetes.io/managed-by=bullship` and `bullship.dev/run`. Its name starts with `bs-`, the first 8 characters of the run id and the node id.

### Step logs and outputs

The server reads the pod log when the Job ends, not while it runs. A step log keeps the last 1,048,576 characters. A log line of the form `::output KEY=value` sets an output of the step.

The newest 100 runs of each pipeline keep their logs. Bullship removes the logs of older finished runs once a day and at start. The runs themselves stay. The removed space is used again for new data, but the database file does not get smaller.

```bash
echo "::output digest=sha256:abc123"
```

The server polls a Job every 2 seconds. It fails the step and deletes the Job after more than 5 Kubernetes API errors in a row. The step also fails when the Job no longer exists.

![Finished pipeline run on a canvas, with the log of the test step](../assets/screenshots/pipeline.png)

## What pipelines need from Kubernetes

Container blocks need a Kubernetes API. In the Helm chart, set `pipelines.enabled` and `pipelines.namespaces`; see [pipeline values](../reference/helm-chart.md#pipeline-values). Outside a cluster, set [`BULLSHIP_KUBE_API` and `BULLSHIP_KUBE_TOKEN_FILE`](../reference/configuration.md#pipelines-and-monitoring). Without either, container blocks fail with `kubernetes not configured`, and server blocks still work. Deploy rights belong to the step service account, not to Bullship.

## Outbound address rules

The `http` and `metric_gate` blocks refuse to connect to link-local addresses (which include `169.254.169.254`), unspecified addresses, multicast addresses, `fd00:ec2::254` and `100.100.100.200`. The check runs on the resolved address of every connection, so it also covers redirects. Loopback and private addresses are allowed, because Prometheus and webhooks live there. With `HTTP_PROXY` or `HTTPS_PROXY` set, the check applies to the proxy address, not to the target behind it.

## Plan preview

A plan shows what a run would do, without running anything. In the UI, use **Preview**. The plan assumes that every block succeeds, so blocks behind `failure` edges show as skipped. It expands params, lists the blocks of subflows with ids such as `deploy/build`, and shows the image, command, arguments, environment, namespace and service account of each container block. References to step outputs stay unexpanded.

## Run triggers

A run starts in one of three ways: an API or UI request, a `subflow` block, or a `rollback` block. Pipelines have no schedule and no webhook trigger.

## Run and step states

| State | Run | Step | Meaning |
|---|---|---|---|
| `pending` | yes | no | Created, not yet started. |
| `running` | yes | yes | Work is in progress. |
| `waiting` | yes | yes | Held by `approval`, `wait` or a closed `window`. A run is `waiting` when no step is running and one is waiting. |
| `succeeded` | yes | yes | Finished without error. |
| `failed` | yes | yes | Finished with an error. |
| `skipped` | no | yes | No incoming edge was taken. |
| `cancelled` | yes | yes | Stopped by a cancel request. |

A run fails when a step failed and no `failure` or `always` edge from it was taken. The run `error` names the step.

![Starting a pipeline run, approving it and watching the last steps succeed](../assets/screenshots/pipeline-run.gif)

## Cancel a run

A cancel request sets the run to `cancelled` at once, stops waits, deletes the Jobs of running steps and cancels child runs. Blocks that have not started do not run. A cancel of a finished run returns 409.

## Restarts and unfinished runs

When the server restarts, it resumes unfinished runs. A container step attaches to its Job again; if the Job is gone, the step fails. A server block that was not finished runs again from its start: an `http` block sends its request again, and a `metric_gate` block measures `for` again. A `wait` block and a `flag_gate` timeout count from the first start of the step.

## Versions

Saving a pipeline creates the next version. Old versions do not change. A run records the version it uses. Two saves do not conflict: the last one becomes the latest version. You cannot rename a pipeline or move it to another project through the API.

## Export pipelines to Git

`GET /api/pipelines/export` returns the latest version of every pipeline as YAML, one document per pipeline, with `id`, `project`, `name`, `version` and `graph`. No route imports this file. The Helm value `pipelines.gitExport` adds a CronJob that downloads the export with an admin key, writes `pipelines.yaml` into the configured directory and pushes a commit when the file changed. The export is one way: the database is the source of truth.

## HTTP API

See [API conventions](../reference/api.md) for authentication, errors and body limits.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/pipelines` | admin | List pipelines, without graphs. |
| `POST /api/pipelines` | admin | Create a pipeline. |
| `GET /api/pipelines/export` | admin | Export all pipelines as YAML. |
| `GET /api/pipelines/{id}` | admin | Latest version, graph and version list. |
| `GET /api/pipelines/{id}/versions/{v}` | admin | Graph of one version. |
| `PUT /api/pipelines/{id}` | admin | Save a new version. |
| `DELETE /api/pipelines/{id}` | admin | Delete a pipeline. |
| `POST /api/pipelines/{id}/plan` | admin | Preview a run. |
| `POST /api/pipelines/{id}/runs` | admin | Start a run. |
| `GET /api/runs` | admin | List runs, newest first. Query `pipeline`, `limit` (default 50, maximum 500). |
| `GET /api/runs/{id}` | admin | One run with its steps, without logs. |
| `GET /api/runs/{id}/stream` | admin | Server-sent events for one run. |
| `POST /api/runs/{id}/cancel` | admin | Cancel a run. |
| `POST /api/runs/{id}/steps/{node}/approve` | admin | Approve or reject a waiting `approval` step. |
| `GET /api/runs/{id}/steps/{node}/log` | admin | Log of one step. |
| `GET /api/releases` | admin | Environments, and the latest release of each pipeline in each environment. |

Pipeline, run and release changes are recorded as [audit events](audit.md).

### Create a pipeline

`POST /api/pipelines`

| Field | Type | Required | Rules |
|---|---|---|---|
| `project` | string | yes | A valid key. The server does not check that the project exists. |
| `name` | string | yes | Not blank. |
| `graph` | object | yes | [Graph rules](#pipeline-graph-rules). |

```bash
curl -X POST "$BULLSHIP_URL/api/pipelines" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"project":"default","name":"deploy-shop","graph":{
    "nodes":[
      {"id":"start","type":"start","params":{"params":[{"name":"tag"},{"name":"env","default":"staging"}]}},
      {"id":"approve","type":"approval"},
      {"id":"record","type":"promote","params":{"env":"production","version":"${param.tag}"}}
    ],
    "edges":[
      {"id":"e1","source":"start","target":"approve","when":{"param":"env","op":"==","value":"production"}},
      {"id":"e2","source":"approve","target":"record"}
    ]}}'
```

The response is the pipeline:

```json
{"id":"o7pmnim7nzz5ikq3a3qt6doy3q","project":"default","name":"deploy-shop","version":1,"graph":{"nodes":[{"id":"start","type":"start","label":"","params":{"params":[{"name":"tag"},{"default":"staging","name":"env"}]},"position":{"x":0,"y":0}},{"id":"approve","type":"approval","label":"","params":null,"position":{"x":0,"y":0}},{"id":"record","type":"promote","label":"","params":{"env":"production","version":"${param.tag}"},"position":{"x":0,"y":0}}],"edges":[{"id":"e1","source":"start","target":"approve","on":"","when":{"param":"env","op":"==","value":"production"}},{"id":"e2","source":"approve","target":"record","on":""}]},"created_at":"2026-12-24T19:27:39.071Z","updated_at":"2026-12-24T19:27:39.071Z","versions":[{"version":1,"author":"BULLSHIP_ADMIN_TOKEN","created_at":"2026-12-24T19:27:39.071Z"}]}
```

Returns 400 when the graph or a field is invalid.

### Save and delete a pipeline

`PUT /api/pipelines/{id}` takes `{"graph": {...}}` and returns the pipeline with the new version. It returns 404 for an unknown id and 400 for an invalid graph. A save that races another save can return 409.

`DELETE /api/pipelines/{id}` returns `{}`. It returns 409 while a run is active, or while the latest version of another pipeline calls this one.

```bash
curl -X PUT "$BULLSHIP_URL/api/pipelines/o7pmnim7nzz5ikq3a3qt6doy3q" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"graph":{"nodes":[{"id":"start","type":"start"}],"edges":[]}}'
```

### Preview and start a run

`POST /api/pipelines/{id}/plan` and `POST /api/pipelines/{id}/runs` take the same body.

| Field | Type | Required | Default | Rules |
|---|---|---|---|---|
| `version` | integer | no | latest | Pipeline version. |
| `params` | object of strings | no | empty | Run params declared by `start`. |

Both return 400 for bad params and 404 for an unknown pipeline or version.

```bash
curl -X POST "$BULLSHIP_URL/api/pipelines/o7pmnim7nzz5ikq3a3qt6doy3q/plan" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"version":1,"params":{"tag":"1.4.0"}}'
```

```json
{"nodes":[
  {"id":"start","type":"start","label":"","params":{"params":[{"name":"tag"},{"default":"staging","name":"env"}]},"will_run":true,"reason":"","error":"","parent":""},
  {"id":"approve","type":"approval","label":"","params":null,"will_run":false,"reason":"edge e1: env == \"production\" is false (env = \"staging\")","error":"","parent":""},
  {"id":"record","type":"promote","label":"","params":{"env":"production","version":"${param.tag}"},"will_run":false,"reason":"no taken edge: approve skipped","error":"","parent":""}
]}
```

A container block in a plan has a `job` object with `image`, `command`, `args`, `env`, `namespace` and `service_account`.

```bash
curl -X POST "$BULLSHIP_URL/api/pipelines/o7pmnim7nzz5ikq3a3qt6doy3q/runs" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"version":1,"params":{"tag":"1.4.0","env":"production"}}'
```

```json
{"id":"ru3dtqzdotswmohcypcmvt7kuy","pipeline_id":"o7pmnim7nzz5ikq3a3qt6doy3q","version":1,"parent_run_id":"","parent_node":"","params":{"env":"production","tag":"1.4.0"},"status":"pending","actor":"BULLSHIP_ADMIN_TOKEN","created_at":"2026-12-24T19:27:39.128Z","started_at":null,"finished_at":null,"error":""}
```

### Approve, cancel and read a run

The approve body has `approve` (boolean; a missing value rejects) and `comment` (string). The route returns `{}`, 404 for an unknown run and 409 when the step does not wait for approval.

```bash
curl -X POST "$BULLSHIP_URL/api/runs/ru3dtqzdotswmohcypcmvt7kuy/steps/approve/approve" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"approve":true,"comment":"checked"}'
```

```bash
curl -X POST "$BULLSHIP_URL/api/runs/ru3dtqzdotswmohcypcmvt7kuy/cancel" \
  -H "Authorization: Bearer $TOKEN"
```

`GET /api/runs/{id}` returns the run with `steps`. Each step has `run_id`, `node_id`, `status`, `job_name`, `output`, `started_at`, `finished_at` and `error`. The log route returns `{"log":"..."}` and 404 for a step that has no record.

```bash
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/runs/ru3dtqzdotswmohcypcmvt7kuy"
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/runs/ru3dtqzdotswmohcypcmvt7kuy/steps/approve/log"
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/releases"
```

```json
{"envs":[{"key":"production","name":"production","production":true}],"releases":[{"pipeline_id":"o7pmnim7nzz5ikq3a3qt6doy3q","env":"production","version":"1.4.0","run_id":"ru3dtqzdotswmohcypcmvt7kuy","at":"2026-12-24T19:27:40.169Z"}]}
```

### Stream a run

`GET /api/runs/{id}/stream` sends an `event: run` message with the run JSON after each change, and a `: ping` comment every 25 seconds. The stream ends when the run finishes. It counts against the [stream cap](../reference/configuration.md#core-environment-variables) and returns 503 with `Retry-After` when the cap is reached.

```bash
curl -N -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/runs/ru3dtqzdotswmohcypcmvt7kuy/stream"
```
