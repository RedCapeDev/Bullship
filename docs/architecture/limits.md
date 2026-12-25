---
title: Known limits
description: The known limits of Bullship by feature, what each one means in practice and what to do about it.
---

# Known limits

Each row is a limit that the code has on purpose or for now. Add a row in the same change that adds a limit.

## Server and storage

| Limit | Effect | What to do |
|---|---|---|
| One pod, one writer | Nobody can change flags while the pod restarts. SDKs keep their flags | Gate readiness on the SDK, see [SDKs](../sdks/index.md). Use [Litestream](../operations/backup-restore.md) for continuous backup |
| All flags are in memory | Fits thousands of flags. More need more memory | Raise the memory limit |
| One goroutine and one channel per stream | Fits thousands of open streams | Raise `BULLSHIP_MAX_STREAMS` with the memory limit |
| Each change makes every open stream of the environment evaluate all its flags again | With 1000 streams and 2000 flags on 4 cores, a change reached every client in under 0.4 seconds, but 100 changes in a row took 23 seconds | Send bulk changes at a quiet time |
| One stream cap for all callers | One client key can use all streams. Pipeline run streams count too | Limit connections at the proxy |
| Only password sign-in has a rate limit, per email and client address | Signals and all other routes accept any rate. A flood of sign-ins from many addresses makes other password sign-ins wait. Tokens and OIDC are not affected | Set a rate limit at the proxy |
| The automatic Go memory limit reads cgroup v2 only | No limit is set on a cgroup v1 node | Set `GOMEMLIMIT` |
| The file lock needs a Unix system | There is no Windows build | Use the container image |
| Metrics are counters and gauges | No latency histograms | Measure latency at the proxy |
| The server speaks plain HTTP | Tokens are readable on an unencrypted path | End TLS at the proxy, see [harden a deployment](../operations/security.md) |

## SDKs and OpenFeature

| Limit | Effect | What to do |
|---|---|---|
| Only the Go and TypeScript SDKs can keep flags across restarts | A new process of another SDK has no flags while the server is down | Choose safe defaults, see [SDKs](../sdks/index.md) |
| The Go cache file is not bound to the API key | A process with another key for the same URL and environment reads it | Give each application its own file |
| OFREP has no stream and records no experiment exposures | Changes arrive at the next poll, and experiments miss these users | Use a Bullship SDK |

## Flag changes

| Limit | Effect | What to do |
|---|---|---|
| The version check of a flag state write is optional | An API client, the MCP server or a pipeline `flag` block that does not send a version overwrites a concurrent change. The web UI always sends it | Send [`If-Match`](../guides/flags.md#replace-a-flag-state), and `expected_version` in a change request |
| Conditions of a flag rule are not checked for a known `op` | A misspelled operator is stored and never matches | Test the flag in the Playground |
| There are no date operators | Date targeting needs a computed context attribute | Compute the attribute in the application |
| A `regex` value over 4096 bytes does not match | A long attribute is never targeted by a pattern | Send a shorter attribute |
| Older Go SDKs do not know the version and regex operators | They treat such conditions as not matched | Update the SDK before you use the operators |
| A `PUT` of a flag without `project` moves it to `default` | A partial update can move a flag | Always send `project` |

## Access and audit

| Limit | Effect | What to do |
|---|---|---|
| `audit.read` is global | Its holder sees events of private projects | Grant it only to people who may see everything |
| A caller with `user.manage` can create a second account with their own rights | With `state.write` and `changerequest.approve` they can approve their own change request from it | Do not put these three permissions together. The [audit log](../guides/audit.md) shows new users |
| The UI has no link to OIDC sign-in | Users must open `/api/auth/oidc/start` | Publish that address |

## Insights

| Limit | Effect |
|---|---|
| Counts are written every 60 seconds | A crash loses up to 60 seconds of counts |
| 200,000 distinct counters | Past the cap, new reasons are counted as `other` |
| The server cannot see which streamed flags a client reads | While streams are open, a flag that no code reads is not reported as `unused` |
| Connected clients: 10,000 clients, 1000 instances per client, 100,000 instances in total | Further clients are not listed |
| A changed default inside the window is not detected | A flag can be reported as `constant` although its default changed |

## Signals and action sets

| Limit | Effect |
|---|---|
| Actions run inside the signal request | A crash during the actions can lose the run record |
| A failed action is not retried and still starts the cooldown | The answer is 202, so the sender does not retry |
| Each request reads SQLite, also a rejected one | A flood of signals slows writes |
| Endpoint tokens cannot be rotated | Delete the action sets and the endpoint, then create them again |
| A key with a dot can have the same path as a nested value | Which one a filter sees is not defined |
| Action runs are deleted only with their action set | The table grows. The API returns the newest 100 |
| Deleting a service account, flag, environment or project does not check action sets | The next run fails and records why |

## Release plans

| Limit | Effect |
|---|---|
| A segment edit changes the live milestone at once | The plan only refuses to move forward |
| A rollback in a protected environment is refused when a segment of the restored state changed | A rollback safeguard then pauses the plan. Other environments do not check segments |
| A signal or query result during a pending change request is only remembered | The request can still be applied. The plan then pauses without a rollback |
| A safeguard that fails with an internal error is not retried | The error is in the server log |
| A timer that fails with an internal error is not started again | The plan stays `active`. Advance it by hand |
| Timed steps continue when the person who started the release loses the permission | Stop the release |
| Query safeguards are checked every 30 seconds, and results are kept in memory | A short spike between checks is missed, and `checks` is empty after a restart |
| The newest 20 plans per flag and environment are kept | The [audit log](../guides/audit.md) keeps the rest |
| The UI creates percentage milestones that serve `true`, and signal safeguards without filters | Use the API for other rules, filters and template edits |

## Webhooks

| Limit | Effect | What to do |
|---|---|---|
| URLs and signing secrets are stored readable | A database backup holds them | Protect backups and replicas |
| Delivery is at least once | A receiver can get an event again | Skip event ids that you already handled |
| A webhook more than 10,000 events behind skips the oldest | Those events are not sent | Watch `skipped`, and use the [audit export](../guides/audit.md#export-as-ndjson) |
| With `HTTPS_PROXY` the proxy resolves the name again | The server's address check can be passed by a proxy with other DNS, or by DNS rebinding | Restrict the proxy |
| The secret cannot be rotated | Rotation needs a new webhook | Delete it and create it again |

## Code references

| Limit | Effect |
|---|---|
| A key is found only as a whole word in the text | A key that the code builds from parts is not found |
| Each scan needs `flag.update` in every project whose flags the key sees | A narrow key cannot upload |
| 100 places per flag and 20,000 per scan | Further places are not stored |

## MCP

| Limit | Effect |
|---|---|
| No tool submits or approves a change request | A draft needs the API or the UI, or use `in_review` |
| Only admin and service account keys | A signed-in user cannot connect a client |

## Pipelines

| Limit | Effect | What to do |
|---|---|---|
| Step images are pinned by tag, not by digest | A changed tag changes the step | Use a `container` block with a digest |
| The `build` block uses rootless BuildKit under the `RuntimeDefault` seccomp profile | It can fail on clusters that enforce seccomp or AppArmor | Relax the policy for those Jobs outside Bullship |
| Step logs are a text column with 1,048,576 characters | The start of a longer log is lost | Send logs to a log store |
| A run stream reads the whole run again on each change | Many viewers of one run cost disk reads | |
| Server blocks run again after a restart | An `http` block can send its request twice | Make the receiver idempotent |
