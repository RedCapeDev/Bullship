# Changelog

## 0.6.0

Bullship 0.6.0 gives the web UI a new look with a night mode, and adds pictures to the documentation.

### New

- **Night mode:** a switch next to the logo and on the sign-in page changes between the day and the night colours. The browser remembers the choice. Before you use the switch, the UI follows the setting of your system.
- **Pictures in the documentation:** 13 pages show the matching screen of the web UI as a screenshot or a short animation.

### Changed

- **New look of the web UI:** forms, tables and buttons share one set of sizes, colours and states. Orange marks the main action and what is on, blue marks the field in focus.

### Before you update

Make a backup and update as described in `docs/operations/upgrade.md`. The API, the SDK protocol and the database schema are the same as in 0.5.0. The server is down for a short time while it restarts. SDKs keep the last flags. If you update from an older version than 0.5.0, also read "Before you update" of the versions in between.

**To go back to 0.5.0:** `helm rollback bullship` is enough.

Install and verify: see README.md and SECURITY.md.

## 0.5.0

Bullship 0.5.0 lets you schedule a flag change without an approval, shows what an open change request would change, gives every page and object in the UI its own link, and tells you when work in the background fails.

**The first start removes old pipeline logs.** Bullship now keeps the step logs of the newest 100 runs of each pipeline. See "Changes that can affect you".

### New

- **Schedule a change:** plan new rules for a flag for a set time, also in an environment without approval.
- **Differences in change requests:** a reviewer sees the old and the new value of each changed field, and a warning when the flag has changed since the request was written.
- **Links:** the address in the browser names the open page and flag, experiment, change request, pipeline or run. A reload stays there, Back and Forward work, and you can send a link to a colleague.
- **Change your own password:** select your name below the menu. This ends all your other sessions.
- **Check action sets:** the Signals page marks an action set that would fail now and says why. You can also test the filters with a payload without changing a flag.
- **Failures in the background:** the metric `bullship_background_runs_total` counts scheduled changes, webhook deliveries, action sets and cleanup tasks by result.
- **Webhooks:** the events `action.run` and `run.finished` now have `data`, so the receiver can see whether the run failed.
- **Python SDK:** with `cache_file` a process can start with the last flag values while the server is down.

### Fixed

- API keys that belong to a service account or an environment are revoked in the same write that deletes it.
- The TypeScript SDK in Node now sends its version and instance, so Insights lists it as a client.

### Changes that can affect you

- **Pipeline logs:** at the first start and then daily, the server removes the step logs of finished runs beyond the newest 100 of each pipeline. The runs, their steps, outputs and errors stay. Make a backup first if you need the old logs. Action sets keep their newest 100 runs, and the audit log has the older ones.
- **API, change requests:** `scheduled_at` in a new request for an environment that requires approval now gives status 400. 0.4.0 ignored it.
- **API, keys:** creating a key for an environment that does not exist gives 403 or 404 to a caller without the right to create it. 0.4.0 gave 400.
- **API, action sets:** a disabled action set can be saved without a valid service account.
- **Audit log:** deleting an environment or a service account also writes an `apikey.revoked` event for each of its keys.

### Before you update

Make a backup and update as described in `docs/operations/upgrade.md`. The database schema is the same as in 0.4.0. The server is down for a short time while it restarts. SDKs keep the last flags. If you update from an older version than 0.4.0, also read "Before you update" of the versions in between.

**To go back to 0.4.0:** `helm rollback bullship` is enough. Removed logs come back only from the backup.

Install and verify: see README.md and SECURITY.md.

## 0.4.0

Bullship 0.4.0 adds pages to manage users and edit segments, shows who owns a flag and when it should go, and lets you replace signal tokens and webhook secrets in place.

**Back up before you update. The update changes the database, and 0.3.0 cannot open it afterwards.** See "Before you update".

### New

- **Users page:** create users, change their role, disable them and set a new password in the UI. Before, this needed the API.
- **Flag owner, purpose and removal date:** say whom to ask about a flag, what it is for and when it should be removed. Insights uses the date to find flags that are due.
- **Production mark:** mark any environment as production. The UI asks before a flag is switched there and shows the differences before rules are saved. The API does not enforce the mark: use change requests for that.
- **Edit segments:** change a segment in the UI, see which flags use it and compare the conditions before you save. API clients can send `If-Match`, so that they do not overwrite the change of another person.
- **Rotate credentials:** replace the token of a signal endpoint or the signing secret of a webhook without creating it again. The old signal token can stay valid for up to seven days.
- **Checked conditions:** the API refuses a new condition that can never match, for example one with an unknown operator or a value of the wrong type, and names the rule.

### Changes that can affect you

- **Conditions that can never match** now give status 400 when an API client or script saves them. 0.3.0 stored them without an error. Conditions that are already stored stay, and you can still turn such a flag off. Restoring an old state or copying a state that holds one needs a correction first. The requirements are in `docs/reference/evaluation.md`, "Validation on save".
- The environment with the key `production` gets the production mark in the update. You can remove it on the Environments page.
- The SDKs behave as in 0.3.0. Only their version number changes, so you do not have to update your applications.

### Before you update

Make a backup and update as described in `docs/operations/upgrade.md`. The server is down for a short time while it restarts. SDKs keep the last flags. If you update from 0.1.0 or 0.1.1, also read "Before you update" of 0.2.0.

**To go back to 0.3.0:** `helm rollback bullship` alone is not enough, because 0.3.0 refuses the changed database. Restore the backup first, as described in "Roll back" in `docs/operations/upgrade.md`. Changes made after the update are lost.

Install and verify: see README.md and SECURITY.md.

## 0.3.0

Bullship 0.3.0 adds flags as code, a way back to an earlier flag state and A/B test events in all SDKs, and closes several gaps in sign-in and access checks.

**Set `BULLSHIP_TRUSTED_PROXIES` before you update if users sign in with a password through a proxy.** With Helm, use `extraEnv`. Without it, all users share the new sign-in limit. See "Changes that can affect you".

### New

- **Flags as code:** `bullship export`, `diff` and `apply` keep the flags and segments of a project in a JSON file in Git. `apply` opens a change request where approval is required, and deletes no flags or segments.
- **Restore and copy:** load an earlier version of a flag state, or the state of another environment, into the editor, compare it with the live state and save it.
- **No lost edits:** the UI refuses to save a flag state that somebody else changed in the meantime. API clients can do the same with `If-Match`, and with `expected_version` in a change request.
- **Single sign-on:** the sign-in page links to OIDC sign-in when it is configured.
- **Experiments in all SDKs:** Python, Java, .NET, Rust, PHP and Ruby can now report A/B test events, with the option `experiments`.
- **SDKs:** all eight pass the same contract tests. All wait as long as `Retry-After` asks, up to their longest reconnect wait, and all except TypeScript show their name and version in Insights. Rust has options. All SDKs now have version 0.3.0.

### Security

- A new password now ends all sessions of the user. In 0.2.0 and older they stayed valid for up to 12 hours. Disabling a user now deletes the sessions. Before, they could work again after a restart if the user was enabled again.
- Password sign-in is limited to 10 attempts in 15 minutes per email and client address. The answer time no longer shows which emails have an account.
- Deleting a flag, and changing or deleting a segment, now check the project again when the write happens. In 0.2.0 and older, a move to another project at the same moment could avoid the check.
- New errors of a change request no longer name the private project that a flag moved to. Version 0.2.0 is affected. Requests that failed before the update keep the old text.
- The TypeScript SDK no longer follows redirects, which could send the evaluation context to another address.

### Fixes

- With many streams the server uses less memory. With 1000 flags and 1000 config streams, 0.2.0 needed more than the 256 MiB limit of the chart.
- Saving rules in an environment that requires change requests now works in the UI. In 0.2.0 it failed.
- The rule editor has a readable layout, and adding variants to a rule no longer makes the save fail.
- The UI refuses rule, variant and default values that are not valid JSON. Before, it kept the old value and reported success.
- Run, flag and release changes of a pipeline are stored together with their audit events. An approval is recorded before the run continues.
- The Go SDK no longer counts evaluations twice when `Close` meets a running report.

### Changes that can affect you

- **Sign-in behind a proxy:** without `BULLSHIP_TRUSTED_PROXIES` all users have the address of the proxy. Ten attempts with one email then block that email for everyone, and only 4 sign-ins can run at once. Tokens and OIDC are not limited.
- `bullship apply` needs a server of version 0.3.0 or newer. An older server ignores the checks against moving a flag from another project and overwriting a newer edit.
- The TypeScript SDK needs the final server address. A URL that redirects no longer works, also when the redirect stays on the same host.
- The .NET SDK now calls `onError`, and the Java SDK logs a warning, for every failed status that they retry. You can see more reports.
- A password change now closes all open streams of the server for a moment. SDKs reconnect and keep their values.

### Before you update

Make a backup and update as described in `docs/operations/upgrade.md`. The server is down for a short time while it restarts. SDKs keep the last flags. If you update from 0.1.0 or 0.1.1, also read "Before you update" of 0.2.0: that update changes the database and deletes entries older than 365 days.

**To go back to 0.2.0:** run `helm rollback bullship`. The database schema is the same, so changes made after the update stay. With Docker, start the 0.2.0 image on the same volume.

Install and verify: see README.md and SECURITY.md.

## 0.2.0

Bullship 0.2.0 adds approvals, staged releases, A/B tests, usage insights, webhooks and an MCP server, and fixes several access problems.

**Back up before you update. The update changes the database, and 0.1.0 and 0.1.1 cannot open it afterwards. The first start also deletes audit and sign-in entries older than 365 days.** See "Before you update".

### New

- **Change requests:** require approval for flag changes in chosen environments, and schedule approved changes.
- **Release templates:** roll a flag out in steps, by hand or on a timer. A signal or a Prometheus query can pause the release or roll it back.
- **Experiments:** run an A/B test on a flag rule, read the results in the UI and ship a variant. The Go SDK, and the TypeScript SDK on a server, send the data.
- **Insights:** evaluation counts, connected clients and stale flags.
- **Signals:** an alert can turn a flag on or off.
- **Webhooks:** send audit events to other systems as signed JSON or as Slack messages.
- **Code references:** `bullship refs` finds flag keys in your code and shows the places in the UI.
- **MCP server:** AI agents can work with flags at `/mcp`, with the rights of their key.
- **OpenFeature:** evaluation over OFREP at `/ofrep/v1`.
- **Rules and Playground:** version and regex operators, and an explanation of why a flag has its value.
- **Audit log:** more filters, values before a change, NDJSON export, a timeline per flag and a retention setting.
- **Service accounts in the UI:** create and delete service accounts, change their role and project access, and issue and revoke their keys.
- **SDKs:** Go and TypeScript can start from the last stored flags while the server is down. The six other SDKs reconnect more reliably. All SDKs now have version 0.2.0.

### Security

- A user or service account with a custom role that has `user.manage`, `apikey.manage` or `project.manage` could give more rights than it holds. Versions 0.1.0 and 0.1.1 are affected. The built-in `editor` and `viewer` roles do not have these permissions. Until you update, give them only to full administrators.
- The right to write a flag state is now always checked in the project that the flag is in when the write happens. Moving a flag to another project, or creating a deleted flag again in another project, no longer gives rights that the caller did not have. Versions 0.1.0 and 0.1.1 are affected. Update if you use roles other than `admin`.
- The usage of a global segment no longer names flags of private projects.
- Deleting a user or service account, disabling a user or changing a root role now ends open streams.
- Session cookies are `Secure` behind a proxy that sends `X-Forwarded-Proto: https`.
- The Java SDK uses `jackson-databind` 2.21.10, which fixes known vulnerabilities.

### Changes that can affect you

- **New addresses:** the GitHub organization is now `RedCapeDev`. The image is `ghcr.io/redcapedev/bullship` and the chart is `oci://ghcr.io/redcapedev/charts/bullship`. The old `ghcr.io/bullship-industries` addresses no longer work, also for 0.1.0 and 0.1.1. If you set `image.repository`, change it.
- **Go SDK:** the import path is now `github.com/redcapedev/bullship/sdk/go`. Change it in your code and `go.mod` when you update the SDK.
- Callers who are not admins now get 403 when they give rights that they do not hold. Only an admin can create an API key for all projects. Opening a protected or private project needs the project grants of every root role except `admin`. Admins and admin keys work as before, and existing accounts and keys do not change.
- Moving a flag to another project now also needs `flag.delete` and `state.write` for every environment in the old project. A write to a flag that is created, moved or deleted at the same moment returns 409.
- If you update from 0.1.0: pipelines, runs, the release overview and monitoring need the `admin` root role, also for service accounts, and a service account key reads only the flags of projects it can see. This came with 0.1.1.
- Applications built with an older Go SDK treat the new version and regex operators as not matched. Update these applications before you use the operators.
- Update the server before the Go SDK. With an older server the new Go SDK evaluates flags, but it reports an error for the missing metrics route.

### Before you update

1. Make a backup and keep it outside the volume:
   ```
   kubectl exec bullship-0 -c bullship -- /bullship backup - > before-upgrade.db
   ```
   With Docker: `docker exec bullship /bullship backup - > before-upgrade.db`
2. If you must keep audit or sign-in entries older than 365 days, keep this backup. You can change `audit_retention_days` only after the update, and the first start has then already deleted them.
3. Update as described in `docs/operations/upgrade.md`. The server is down for a short time while it restarts. SDKs keep the last flags.

**To go back:** while 0.2.0 runs, stage the backup with `bullship restore`, then start the old version. Use the new image address for it, because the 0.1.0 and 0.1.1 charts point to the old one. Changes made after the update are lost. The steps are in `docs/operations/upgrade.md`.

Install and verify: see README.md and SECURITY.md.

## 0.1.1

See [the release](https://github.com/RedCapeDev/Bullship/releases/tag/v0.1.1).

## 0.1.0

See [the release](https://github.com/RedCapeDev/Bullship/releases/tag/v0.1.0).
