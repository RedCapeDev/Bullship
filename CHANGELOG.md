# Changelog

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
