---
title: Change requests
description: How to require approval for flag changes, review and apply a change request, and what the protection blocks.
---
# Change requests

A change request is a reviewed set of flag state changes for one project and one environment. When approval is required there, direct writes to flag states return 409 and changes go through a request. Where no approval is required, a request can [schedule a change](#schedule-without-approval).

## Require approval in an environment

The approval policy is set per project and environment. It has two fields:

| Field | Type | Default | Limits |
|---|---|---|---|
| `enabled` | boolean | `false` | |
| `required_approvals` | integer | `1` | 1 or more. Send it on every write of the policy |

Setting the policy needs `project.manage`. In the web UI, the Change requests page has a "Protected environments" table with one row for each project and environment.

## What protection blocks

When a project requires approval in an environment, a direct write or clear of a flag state of that project there returns 409. A change request performs these two operations.

Deleting a flag returns 409 when the flag is enabled there, or has a `default` other than `false` there. First disable the flag and set its `default` to `false` with a change request.

These indirect changes are blocked as well:

- Moving a flag out of a project that requires approval in any environment.
- Moving a flag that has a state in an environment into a project that requires approval there.
- Changing the conditions of a segment that a flag uses there.
- Creating a deleted flag key in another project, when its old project requires approval in any environment.

An environment with an enabled policy cannot be deleted. An environment or project with open requests cannot be deleted. A request is open in the states `draft`, `in_review`, `approved` and `scheduled`.

Some paths write a protected state without a request: a [release rollback](release-templates.md#roll-back-and-stop) and [signal actions](signals.md).

## States of a change request

| State | Meaning | Possible actions |
|---|---|---|
| `draft` | Written, not sent for review | edit, submit, cancel |
| `in_review` | Waiting for approvals | edit, approve, reject, cancel |
| `approved` | Has the required approvals | edit, apply, schedule, reject, cancel |
| `scheduled` | Waits for its apply time | reject, cancel |
| `applied` | The changes are live | none |
| `rejected` | A reviewer rejected it | none |
| `cancelled` | Withdrawn | none |
| `conflict` | A flag state or segment changed after the request was written | none |
| `failed` | The apply did not succeed | none |

An edit of an `approved` request returns it to `in_review`. Every edit removes all approvals.

## Who can do what

| Action | Who |
|---|---|
| create | Principal with `state.write` in the project and environment |
| edit, submit | The author |
| approve | A signed in user with `changerequest.approve`, who is not the author and has not approved this request |
| reject | Principal with `changerequest.approve` |
| cancel | The author, or a principal with `changerequest.approve`. For a request that was [scheduled without approval](#schedule-without-approval) also a principal with `state.write` |
| apply, schedule | Principal with `state.write` |

API keys and service accounts cannot approve. A request created with a key or service account has `author_id` 0. Any key or service account with `state.write` there counts as its author. Any user with the permission can approve it, including a person who created it with a key.

Of the built-in roles only `admin` has `changerequest.approve`. See [access control](access-control.md) for custom roles.

## Review and revisions

To ask for a review, open the request in the web UI and send its [address](../concepts.md#links-to-the-web-ui).

Each request has a `revision`, a hash of the title, the changes and the segments the changes use. An approval must send the `revision` that the reviewer read. If the request was edited since, the approval returns 409.

For an open request the web UI shows the differences between the live flag state and the requested state. It warns when a flag state changed after the request was written, because an apply then ends in `conflict`. A finished request shows the requested state.

A request moves to `approved` when the number of distinct approvals reaches `required_approvals`. Raising `required_approvals` also applies to requests that are already approved: a manual apply returns 409 and a scheduled apply ends in `failed`. Edit the request to start a new review.

![Change request in review with the old and new value of each changed field](../assets/screenshots/change-request.png)

## Apply and schedule

An apply writes all changes in one transaction. Either all changes apply or none does.

The request stores the version of every flag state and a hash of every segment it uses, taken when it was written or last edited.

| Situation at apply time | Result |
|---|---|
| A flag state version moved, or a flag was deleted and created again | State `conflict`, response 409 |
| A segment used by the changes changed | State `conflict`, response 409 |
| A write is refused, for example a flag moved project or a running experiment locks the rules | State `failed`, response 409 |

Approve and schedule also return 409 when a used segment changed after the request was written.

A scheduled request applies at `scheduled_at` without further action. The outcome is in its `state` and `error` fields. A scheduled request cannot be edited. Cancel it and create a new one.

![Approving a change request and applying it to production](../assets/screenshots/approve-change.gif)

### Schedule without approval

In an environment that does not require approval, create the request with `scheduled_at`. It starts in the state `scheduled` and applies at that time. In the web UI, open a flag, change its state and choose "Schedule" beside "Save rules".

- If a flag state or a segment in the request changes before the time, or a flag is deleted and created again, nothing applies and the request ends in `conflict`. A scheduled change therefore does not turn a flag on again that somebody turned off in the meantime.
- If the environment requires approval by then, the request ends in `failed`.
- If the server is down at that time, the request applies when the server starts.

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/projects/{project}/environments/{env}/change-requests` | See the project | Read the approval policy |
| `PUT /api/projects/{project}/environments/{env}/change-requests` | `project.manage` | Set the approval policy |
| `GET /api/change-requests` | Signed in user or admin key | List requests of visible projects, newest first. Query `project`, `env`, `state` |
| `POST /api/change-requests` | `state.write` | Create a request |
| `GET /api/change-requests/{id}` | See the project | Read a request |
| `PUT /api/change-requests/{id}` | Author | Replace title and changes |
| `POST /api/change-requests/{id}/{action}` | See [who can do what](#who-can-do-what) | `submit`, `approve`, `reject`, `cancel`, `apply` or `schedule` |

Errors common to these endpoints:

| Status | When |
|---|---|
| 400 | Invalid id, body, change list or action name |
| 403 | The principal is not allowed to do the action |
| 404 | Unknown request, project or environment, or a project you cannot see |
| 409 | The action is not possible in the current state, or one of the cases above |

### Set the approval policy

```sh
curl -X PUT "$BULLSHIP_URL/api/projects/shop/environments/production/change-requests" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"enabled":true,"required_approvals":1}'
```

```json
{"project":"shop","env":"production","enabled":true,"required_approvals":1}
```

Returns 400 when `required_approvals` is missing or lower than 1.

### Create a change request

| Field | Type | Required | Default | Limits |
|---|---|---|---|---|
| `project` | string | Yes | | |
| `env` | string | Yes | | |
| `title` | string | Yes | | Not blank |
| `changes` | array | Yes | | 1 to 100, one per flag |
| `state` | `draft` or `in_review` | No | `draft` | `in_review` skips the submit step. Not allowed with `scheduled_at` |
| `scheduled_at` | RFC 3339 time | Only without approval | | In the future. See [schedule without approval](#schedule-without-approval) |

Each change:

| Field | Type | Required | Notes |
|---|---|---|---|
| `op` | `set_state` or `clear_state` | Yes | `clear_state` removes the stored state, so the flag is disabled with default `false` |
| `flag` | string | Yes | Must belong to `project` |
| `payload` | [flag state](flags.md#replace-a-flag-state) | For `set_state` only | Replaces the whole state |
| `expected_version` | integer | No | The version of the flag state that you read. The server returns 409 when the current version is another one |

Returns 409 when the environment does not require approval for the project and `scheduled_at` is missing. Returns 400 when it requires approval and `scheduled_at` is set: schedule such a request after the approval.

```sh
curl -X POST "$BULLSHIP_URL/api/change-requests" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"project":"shop","env":"production","title":"Enable new checkout","changes":[{"op":"set_state","flag":"new-checkout","payload":{"enabled":true,"default":false,"rules":[{"conditions":[],"rollout":{"percent":10},"value":true}]}}]}'
```

```json
{
  "id": 1,
  "project": "shop",
  "env": "production",
  "title": "Enable new checkout",
  "state": "draft",
  "author_id": 0,
  "changes": [
    {
      "op": "set_state",
      "flag": "new-checkout",
      "payload": {"enabled": true, "default": false, "rules": [{"conditions": [], "value": true, "rollout": {"percent": 10}}], "version": 0},
      "base_version": 3
    }
  ],
  "approvals": [],
  "created_at": "2026-12-24T19:27:41.758379674Z",
  "updated_at": "2026-12-24T19:27:41.758379674Z",
  "revision": "8dc6c85ecdb9ad697101a90d6ac9816c"
}
```

The server sets `base_version` to the version at the time of the write. Send `expected_version` to be sure that this is the state you read. It also works on an edit and is not stored. A request can also carry `scheduled_at` and `error`.

### Edit, submit and approve

`PUT /api/change-requests/{id}` takes `title` (required) and `changes` (required, same rules as on create). The project and environment do not change.

```sh
curl -X POST "$BULLSHIP_URL/api/change-requests/1/submit" -H "Authorization: Bearer $TOKEN"
```

Approve needs the body field `revision` (string, required) and a user session. Sign in, keep the cookie and approve:

```sh
curl -c cookies.txt -X POST "$BULLSHIP_URL/api/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"email":"reviewer@example.com","password":"reviewer-password-123"}'
```

```sh
curl -b cookies.txt -X POST "$BULLSHIP_URL/api/change-requests/1/approve" \
  -H "Content-Type: application/json" \
  -d '{"revision":"8dc6c85ecdb9ad697101a90d6ac9816c"}'
```

The response is the request with the new state and its approvals, for example `"approvals":[{"user_id":2,"at":"2026-12-24T19:27:57.340349732Z"}]`.

### Apply, schedule, reject and cancel

```sh
curl -X POST "$BULLSHIP_URL/api/change-requests/1/apply" -H "Authorization: Bearer $TOKEN"
```

A failed apply returns a plain text error such as `conflict: version moved: new-checkout (3 -> 6)` and stores the new state on the request.

`schedule` takes `scheduled_at` (RFC 3339 time, required, in the future):

```sh
curl -X POST "$BULLSHIP_URL/api/change-requests/1/schedule" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"scheduled_at":"2027-01-05T09:00:00Z"}'
```

`reject` and `cancel` take no body.

## Audit events of change requests

The [audit log](audit.md) records `cr.settings`, `cr.created`, `cr.updated`, `cr.submitted`, `cr.approved`, `cr.scheduled`, `cr.applied`, `cr.rejected`, `cr.cancelled`, `cr.conflict` and `cr.failed`.
