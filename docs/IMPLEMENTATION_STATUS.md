# Bullship implementation status

This file tracks the product roadmap in build order. Update it after each milestone reaches passing tests.

## Roadmap

| # | Milestone | Status | Scope |
|---|---|---|---|
| 1 | M3 Segments | implemented | Reusable targeting groups, segment editor, rule editor and playground |
| 2 | M5 Rollouts and variants | implemented | Percentage rollouts and A/B variants |
| 3 | B4 Identity and OIDC | implemented | Users, OIDC, service accounts and login history |
| 4 | B5 RBAC | implemented | Roles, groups, private projects and authorization |
| 5 | M4 and B6 Audit/timeline | implemented | Before-state audit, trusted request metadata, filters, cursor paging, NDJSON export, retention, shared scheduler, per-flag timeline and JSON diff |
| 6 | B7 Change requests | implemented | Per-project/environment approval policies, distinct-user approvals, protected writes, atomic apply with version checks, scheduled apply, audit events and UI |
| 7 | B8 Analytics | implemented | Hourly and daily evaluation counts, Go SDK metrics, connected clients, stale flags, Insights page and sparklines |
| 8 | B9 Signals and actions | implemented | Token-protected signal endpoints, stored payloads, action sets with filters, cooldown and service account permissions, audited runs, Signals page |
| 9 | B10 Release templates | implemented | Release templates, per-flag release plans with manual and timed steps, change requests in protected environments, signal safeguards, rollback, UI |
