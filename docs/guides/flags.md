---
title: Flags, environments, projects and segments
description: How to create and target flags, manage environments, projects and segments, call their HTTP API and test a context.
---
# Flags, environments, projects and segments

This page covers the objects that hold flag configuration and their HTTP API. [Flag evaluation](../reference/evaluation.md) covers how a value is chosen. [API conventions](../reference/api.md) cover authentication, errors and limits.

## Flags and flag states

A flag has two parts:

| Part | Scope | Fields |
|---|---|---|
| Flag | All environments | `key`, `description`, `project`, `owner`, `purpose`, `remove_by` |
| Flag state | One flag in one environment | `enabled`, `default`, `rules`, `version` |

A flag value can be any JSON: boolean, string, number, array or object.

A new flag is disabled with the default `false` in every environment. `version` counts the writes of a flag state and starts at 0 for a state that was never written.

`owner`, `purpose` and `remove_by` say who to ask about a flag, why it exists and when it should be gone. They do not change its value and SDKs do not receive them. The [stale flag list](insights.md#stale-flags) uses them. In the UI, set them when you create a flag, or open the flag and choose **Edit details**.

Keys of flags, environments, projects and segments match `^[a-z0-9._-]{1,64}$`.

![Flag new-checkout in production with a rule for beta testers in Poland](../assets/screenshots/flag-rules.png)

## Environments

An environment holds its own state for every flag. A new database has the environment `production`. At least one environment always exists. A new environment starts with every flag disabled.

An environment can have a production mark. In a marked environment the Flags page asks before a toggle, and shows the differences before it saves rules. Release actions do not ask. `production` has the mark in a new database and after an update from a version without marks. Several environments can have it. The mark prevents mistakes in the UI only. It does not limit the API or who may change a flag. For that, use [access control](access-control.md) and [change requests](change-requests.md).

Deleting an environment also deletes its flag states, ends its [release plans](release-templates.md), removes its stopped and draft [experiments](experiments.md) and revokes the API keys bound to it. Static keys are not revoked. Deleting an environment returns 409 when:

- It is the last environment.
- A project requires [change requests](change-requests.md) in it, or it has open change requests.
- An experiment is running in it.

## Projects

A project groups flags. Every flag belongs to one project. The project `default` always exists and cannot be deleted. A project can be deleted only when it has no flags, no segments and no open change requests.

A project has a `visibility` of `open` (default), `protected` or `private`. [Access control](access-control.md) explains what each level allows. A principal who is not a member does not see a private project or its flags.

## Segments

A segment is a named list of [conditions](../reference/evaluation.md#condition-operators) that rules share. A segment with an empty `project` is global, and rules in every project can use it. A segment with a `project` can be used only by flags of that project.

A segment edit changes every rule that uses the segment, at once. The API refuses these changes with 409:

- Deleting a segment that a rule uses.
- Changing the conditions of a segment used by a flag in an environment that [requires change requests](change-requests.md#what-protection-blocks). Create a new segment and switch the rule to it.
- Changing the conditions of a segment used by a flag that has a [running experiment](experiments.md#locks-on-a-running-experiment).
- Changing the project of a segment while a flag outside the new project uses it.

## Manage flags in the web UI

| Page | Actions |
|---|---|
| Flags | Create and delete flags, toggle a flag per environment, edit `default` and rules, [go back to an earlier version](#restore-or-copy-a-flag-state), copy a state between environments, view the timeline, start a release |
| Experiments | Run [experiments](experiments.md#experiments-in-the-web-ui) |
| Segments | Create, edit and delete segments |
| Projects | Manage projects |
| Environments | Manage environments |
| Playground | [Explain a value](#test-a-context-in-the-playground) for a context |

The page writes a flag state only when nobody changed it since you opened it. If someone did, you load the current state and make your change again. Turning a flag off always works on the newest state.

In an environment with a [production mark](#environments), a toggle asks for confirmation and "Save rules" shows the differences first. When the environment requires approval, the Flags page offers to create a change request instead.

"Schedule" applies the state in the editor later instead of now. See [schedule without approval](change-requests.md#schedule-without-approval).

Before the Segments page saves changed conditions, it lists the flags and environments that use the segment and shows the differences. For a global segment the list leaves out flags of projects that you cannot see. The page does not overwrite a segment that someone changed or deleted since you opened it.

The editors of rules and segments offer all [condition operators](../reference/evaluation.md#condition-operators). Version and regex operators take the value as plain text.

In the rule editor, a new rule has the value `false`. The first variant takes over that value, and the rule has no value of its own while it has variants. When you remove the last variant, the rule takes the value of that variant. The weights must add up to 1000.

![Opening the flag new-checkout, raising its rollout from 25 to 50 percent, checking the difference and saving it in production](../assets/screenshots/rollout.gif)

### Restore or copy a flag state

Open a flag on the Flags page and choose an environment. "View versions" lists the earlier versions of the state there. "Copy from…" takes the current state of another environment. Both load the state into the editor and show the difference to the live state. Nothing changes until you save, and the save follows the same rules as any other edit: it needs `state.write`, and a protected environment asks for a change request.

- A state names its [segments](#segments) by key. The conditions of a segment are not restored or copied. When a segment no longer exists, the save returns 400.
- A state from an earlier release can hold a [condition that can never match](../reference/evaluation.md#validation-on-save). Correct it in the editor, otherwise the save returns 400.
- The versions come from the audit log, so its [retention](audit.md) limits how far back you can go.

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/flags` | Signed in user or admin key | List flags with their state in every environment. Query `project` filters |
| `PUT /api/flags/{key}` | `flag.create` or `flag.update` | Create or update a flag |
| `DELETE /api/flags/{key}` | `flag.delete` | Delete a flag and its states |
| `PUT /api/environments/{env}/flags/{key}` | `state.write` | Replace a flag state |
| `GET /api/environments/{env}/flags/{key}/history` | See the project | [List earlier versions of a flag state](#list-earlier-versions-of-a-flag-state) |
| `GET /api/environments` | Signed in user or admin key | List environments |
| `PUT /api/environments/{env}` | `env.manage` | [Create or change an environment](#create-or-change-an-environment) |
| `DELETE /api/environments/{env}` | `env.manage` | Delete an environment |
| `GET /api/projects` | Signed in user or admin key | List the projects you can see |
| `PUT /api/projects/{project}` | `project.manage` | Create or update a project |
| `DELETE /api/projects/{project}` | `project.manage` | Delete an empty project |
| `GET /api/segments` | Signed in user or admin key | List global segments and segments of visible projects |
| `PUT /api/segments/{key}` | `segment.manage` | Create or replace a segment |
| `DELETE /api/segments/{key}` | `segment.manage` | Delete an unused segment |
| `GET /api/segments/{key}/usage` | Signed in user or admin key | List the rules that use a segment |
| `POST /api/environments/{env}/evaluate/{key}` | Server, client or admin key | Evaluate one flag |
| `POST /api/environments/{env}/evaluate` | Server, client or admin key | Evaluate all flags |
| `POST /api/environments/{env}/explain/{key}` | Signed in user or admin key | [Explain a value](../reference/evaluation.md#explain-a-value) |

A flag state has no single-item `GET`. Read it from `GET /api/flags`.

Every `PUT` here replaces the object. An omitted field takes its default, except where the tables say otherwise. Unknown JSON fields are ignored.

### Create or update a flag

| Field | Type | Required | Default | Notes |
|---|---|---|---|---|
| `description` | string | No | empty | |
| `project` | string | No | `default` | Must exist |
| `owner` | string | No | Stays as it is | At most 200 bytes, without control characters or spaces around it |
| `purpose` | string | No | Stays as it is | `release`, `experiment`, `operational` or `permission` |
| `remove_by` | string | No | Stays as it is | A date like `2027-01-31`. A past date is allowed |
| `move` | boolean | No | `true` | `false` returns 409 when the flag is in another project |

Send `project` and `description` on every update. A `PUT` without `project` moves the flag to `default`, and one without `description` clears the description. `owner`, `purpose` and `remove_by` change only when you send them, and `""` clears them. Everyone who can read [webhooks](webhooks.md) or the audit log for the flag sees them too.

[Moving a flag](access-control.md#giving-rights-to-others) needs `flag.update`, `flag.delete` and `state.write` for every environment in the old project, and `flag.create` in the new one. Creating a flag again in another project after it was deleted needs `state.write` for every environment in the project it was deleted from, and `flag.create` in the new one.

Returns 404 when the project does not exist, or when the flag is in a project that you cannot see. Returns 409 when a move is blocked by [change request protection](change-requests.md#what-protection-blocks) or a running experiment, when the key was deleted from a project that you cannot see, or when another request creates, moves or deletes the flag at the same time. Returns 400 when a rule of the flag uses a segment that the new project cannot use.

```sh
curl -X PUT "$BULLSHIP_URL/api/flags/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"description":"New checkout page","project":"shop","owner":"Team Checkout","purpose":"release","remove_by":"2027-01-31"}'
```

```json
{"key":"new-checkout","description":"New checkout page","project":"shop","owner":"Team Checkout","purpose":"release","remove_by":"2027-01-31"}
```

### List flags

```sh
curl "$BULLSHIP_URL/api/flags?project=shop" -H "Authorization: Bearer $TOKEN"
```

```json
[
  {
    "key": "new-checkout",
    "description": "New checkout page",
    "project": "shop",
    "owner": "Team Checkout",
    "purpose": "release",
    "remove_by": "2027-01-31",
    "environments": {
      "production": {"enabled": false, "default": false, "rules": [], "version": 0}
    }
  }
]
```

Returns 404 when the `project` query names a project that does not exist or that you cannot see.

### Create or change an environment

| Field | Type | Required | Default | Notes |
|---|---|---|---|---|
| `name` | string | No | Stays as it is, the key for a new environment | |
| `production` | boolean | No | Stays as it is, `false` for a new environment | The [production mark](#environments) |

The response is the environment, for example `{"key":"live","name":"Live","production":true}`.

### Delete a flag

```sh
curl -X DELETE "$BULLSHIP_URL/api/flags/new-checkout" -H "Authorization: Bearer $TOKEN"
```

The response is `{"ok":true}`. Returns 404 for an unknown flag. Returns 409 when an experiment is running on the flag, or when the flag is enabled or has a default other than `false` in an environment that requires change requests. Deleting a flag ends its release plans, deletes its experiments and deletes its evaluation counts.

### Replace a flag state

| Field | Type | Required | Default | Notes |
|---|---|---|---|---|
| `enabled` | boolean | No | `false` | |
| `default` | any JSON | No | `false` | |
| `rules` | array | No | `[]` | See [rule fields](../reference/evaluation.md#rule-fields) |

The server ignores a `version` in the body. To write only when nobody changed the state since you read it, send the version that you read in the `If-Match` header, in double quotes. Without the header the last write wins.

```sh
curl -X PUT "$BULLSHIP_URL/api/environments/production/flags/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'If-Match: "3"' \
  -d '{"enabled":true,"default":false}'
```

When the current version is another one, the server writes nothing and returns 412, for example `precondition failed: new-checkout in production has version 4, not 3`. Any other form of the header, also `*`, returns 400.

Returns 400 for an empty or `null` body, an invalid rollout or variant list, an invalid [version or regex value](../reference/evaluation.md#validation-on-save), or an unknown segment. Returns 404 for an unknown flag or environment. Returns 409 when the environment requires change requests, when a running experiment locks the rules, or when another request creates, moves or deletes the flag at the same time.

```sh
curl -X PUT "$BULLSHIP_URL/api/environments/production/flags/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"segments":["beta-testers"],"value":true},{"conditions":[],"rollout":{"percent":25,"stickiness":"userId"},"value":true}]}'
```

```json
{
  "enabled": true,
  "default": false,
  "rules": [
    {"conditions": [{"attr": "country", "op": "eq", "value": "PL"}], "segments": ["beta-testers"], "value": true},
    {"conditions": [], "value": true, "rollout": {"percent": 25, "stickiness": "userId"}}
  ],
  "version": 1
}
```

### List earlier versions of a flag state

Returns the writes of one flag state, newest first, 20 per page. For the next page, send the last `id` as `cursor`.

```sh
curl "$BULLSHIP_URL/api/environments/production/flags/new-checkout/history" -H "Authorization: Bearer $TOKEN"
```

```json
[
  {
    "id": 42,
    "at": "2026-12-24T19:27:41.758Z",
    "actor_name": "Admin",
    "state": {"enabled": true, "default": false, "rules": [], "version": 2}
  }
]
```

`state` is `null` when the state was removed. The list needs no `audit.read`. It holds only writes made while the flag was in its current project. Returns 404 for an unknown flag or environment, or a flag that you cannot see.

### Manage environments

| Field | Type | Required | Default |
|---|---|---|---|
| `name` | string | No | the key |

```sh
curl -X PUT "$BULLSHIP_URL/api/environments/staging" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Staging"}'
```

```json
{"key":"staging","name":"Staging"}
```

`DELETE /api/environments/{env}` returns `{"ok":true}`, 404 for an unknown environment, and 409 in the cases listed under [environments](#environments).

### Manage projects

| Field | Type | Required | Default |
|---|---|---|---|
| `name` | string | No | the key |
| `description` | string | No | empty |
| `visibility` | `open`, `protected` or `private` | No | the current value, or `open` for a new project |

```sh
curl -X PUT "$BULLSHIP_URL/api/projects/shop" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Shop","description":"Web shop","visibility":"open"}'
```

```json
{"key":"shop","name":"Shop","description":"Web shop","visibility":"open"}
```

`DELETE /api/projects/{project}` returns `{"ok":true}`, 404 for an unknown project, and 409 for `default`, a project with flags or segments, or one with open change requests. Deleting a project also deletes its closed change requests and its release plans. Audit events stay.

### Manage segments

| Field | Type | Required | Default | Notes |
|---|---|---|---|---|
| `name` | string | No | empty | |
| `description` | string | No | empty | |
| `project` | string | No | empty (global) | Must exist |
| `move` | boolean | No | `true` | `false` returns 409 when the segment exists with another `project` |
| `conditions` | array | Yes | | At least one. Each needs a non-empty `attr`, a known `op` and a [valid value for it](../reference/evaluation.md#validation-on-save) |

Returns 400 for missing or invalid conditions or an unknown project, and 409 in the cases listed under [segments](#segments).

`GET /api/segments` and the `PUT` answer contain `revision`, a hash of the whole segment. The server ignores a `revision` in the body. To write only when nobody changed the segment since you read it, send the revision in the `If-Match` header, in double quotes. When the segment changed or no longer exists, the server writes nothing and returns 412. Any other form of the header returns 400. Without the header the last write wins.

```sh
curl -X PUT "$BULLSHIP_URL/api/segments/beta-testers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Beta testers","project":"shop","conditions":[{"attr":"plan","op":"in","value":["beta","internal"]}]}'
```

```json
{"key":"beta-testers","name":"Beta testers","description":"","project":"shop","conditions":[{"attr":"plan","op":"in","value":["beta","internal"]}],"revision":"68e4d13e074a12daec0021f88021213f"}
```

The usage endpoint lists each rule that uses a segment, without the flags of private projects that you cannot see. `rule` is the zero-based rule position.

```sh
curl "$BULLSHIP_URL/api/segments/beta-testers/usage" -H "Authorization: Bearer $TOKEN"
```

```json
[{"flag":"new-checkout","env":"production","rule":0}]
```

`DELETE /api/segments/{key}` returns `{"ok":true}`, 404 for an unknown segment and 409 when a rule uses it. When a flag of a private project blocks a change to a global segment, the message does not name the flag.

## Evaluate flags

The request body of an evaluate call is the context object itself. An empty body is an empty context. These endpoints accept a server or client key bound to the environment in the path, or an admin key. A key limited to some projects sees only their flags. A user session gets 403.

Evaluate one flag:

```sh
curl -X POST "$BULLSHIP_URL/api/environments/production/evaluate/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"userId":"user-42","country":"PL","plan":"beta"}'
```

```json
{"key":"new-checkout","value":true,"reason":"rule:0"}
```

Returns 404 for an unknown environment or flag. [Reason strings](../reference/evaluation.md#reason-strings) are listed in the evaluation reference.

Evaluate all flags. The response maps each flag key to its value and has no reasons:

```sh
curl -X POST "$BULLSHIP_URL/api/environments/production/evaluate" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"userId":"user-42"}'
```

```json
{"new-checkout":false}
```

## Test a context in the playground

The Playground page takes an environment, a flag and a context as a JSON object. It shows the value, the reason and, for each rule, which conditions and rollout matched. It uses the [explain endpoint](../reference/evaluation.md#explain-a-value), so it works with every kind of sign-in and records no evaluation.
