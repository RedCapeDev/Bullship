---
title: Concepts
description: The terms Bullship uses for flags, targeting, access, releases and pipelines, and how they relate.
---

# Concepts

## How the objects relate

- A project holds flags. A flag belongs to one project.
- A flag has one flag state in each environment: `enabled`, `default` and an ordered list of `rules`.
- A rule has conditions, segments, an optional rollout, and one value or a list of variants.
- A server key or client key reads flags of one environment.

The same flag can be off in `production` and on for everyone in `staging`, because each environment has its own flag state.

## Flags and targeting

| Term | Meaning |
|---|---|
| Flag | A named, remotely controlled value. The value is any JSON: boolean, string, number, array or object. |
| Environment | An isolated set of flag states, for example `production`. At least one always exists. |
| Project | A named group of flags with a visibility. The project `default` always exists. |
| Flag state | `enabled`, `default` and `rules` of one flag in one environment. Without a stored state, a flag is disabled with the default `false`. |
| Rule | Conditions and segments that must all match, and the value or variants to serve. The first matching rule wins. |
| Condition | A test of one context attribute with an operator, for example `country eq "PL"`. |
| Context | A JSON object that describes the caller, for example user id, country and plan. |
| Segment | A named list of conditions that rules share. |
| Rollout | The share of units a rule applies to, in percent. |
| Variant | One of several weighted values that a rule serves. |
| Unit | The value of the stickiness attribute, for example one user id. The same unit always gets the same bucket. |
| Reason | Why a value was chosen: `disabled`, `default`, `rule:N` or `rule:N:variant:M`. |
| Kill switch | A flag used to turn a feature off at once. |

See [flags](guides/flags.md) and [flag evaluation](reference/evaluation.md).

## Callers and access

| Term | Meaning |
|---|---|
| Admin token | The credential from `BULLSHIP_ADMIN_TOKEN_FILE` or `BULLSHIP_ADMIN_TOKEN`. It can do everything. |
| Admin key | An API key for the management API. |
| Server key | A secret API key for a backend, bound to one environment and a list of projects. |
| Client key | A public API key for browsers and mobile applications, bound in the same way. |
| Static key | A server or client key that comes from a file or a Kubernetes Secret, not from the UI. |
| User | A person who signs in with a password or OIDC. |
| Service account | A non-human identity with a root role and its own admin keys. |
| Root role | The role of a user or service account for the whole server. |
| Project role | A role assigned to a user, group or service account in one project. |

See [access control](guides/access-control.md).

## Controlled change

| Term | Meaning |
|---|---|
| Change request | A reviewed set of flag state changes for one project and environment. |
| Protected environment | An environment where a project requires change requests. |
| Release template | A named, ordered list of milestones. |
| Milestone | The rules that one step of a release writes, with an optional timer. |
| Release plan | One run of a release template on one flag in one environment. |
| Safeguard | A signal endpoint with filters, or a Prometheus query with a threshold, that pauses or rolls back a release plan. |
| Experiment | A measured comparison of the variants of one rule. |
| Audit event | The record of one change, with the actor and the state before and after. |
| Webhook | An outbound URL that receives audit events. |

See [change requests](guides/change-requests.md), [release templates](guides/release-templates.md), [experiments](guides/experiments.md), the [audit log](guides/audit.md) and [webhooks](guides/webhooks.md).

## Links to the web UI

The address of the web UI names the open page and object, so a reload, a bookmark or a link in a chat opens the same place. The browser's Back and Forward buttons work as well.

| Address | Opens |
|---|---|
| `/#/flags/checkout` | The flag `checkout` |
| `/#/experiments/pay-button` | The experiment `pay-button` |
| `/#/change-requests/12` | Change request 12 |
| `/#/pipelines/ID`, `/#/runs/ID` | A pipeline or a run |

A link gives no access. The reader signs in first, also through OIDC, and sees only what their role allows. Filters, the selected environment of a flag and unsaved changes are not part of the address.

## Signals and insights

| Term | Meaning |
|---|---|
| Signal endpoint | An inbound URL with its own token that receives JSON from another system. |
| Action set | Filters on a signal and a list of flag actions, run as a service account with a cooldown. |
| Action run | The recorded result of one execution of an action set. |
| Connected client | An application instance seen in the last 24 hours. |
| Stale flag | A flag that nobody evaluated, or that only returned its default, for `stale_after_days`, or whose removal date has passed. |
| Code reference | A file and line in your code that names a flag, found by `bullship refs`. |

See [signals](guides/signals.md), [insights](guides/insights.md) and [code references](guides/code-references.md).

## Pipeline terms

| Term | Meaning |
|---|---|
| Pipeline | A versioned graph of blocks. |
| Block | One node of a pipeline, for example `approval`, `helm` or `flag`. |
| Run | One execution of a pipeline version. |
| Step | One block inside a run. |
| Pipeline release | The record of a version promoted to an environment by a `promote` block. It is not a release plan. |

See [pipelines](guides/pipelines.md).
