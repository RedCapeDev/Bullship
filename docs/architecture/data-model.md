---
title: Data model
description: What Bullship keeps in memory, the SQLite tables of each feature and how schema migrations work.
---

# Data model

## SQLite settings

| Setting | Value |
|---|---|
| Driver | `modernc.org/sqlite`, without CGO |
| Journal | WAL |
| `synchronous` | `FULL`: an acknowledged write survives a power loss |
| `busy_timeout` | 5000 ms |
| Connections | 1 |

Nested values such as rules, conditions and milestones are JSON text columns. API keys, sessions and signal endpoint tokens are stored as hashes, never in plain text. Webhook URLs and signing secrets are stored as they are, because the server needs them to send.

## Data held in memory

The server holds flags, environments, flag states, projects, segments, API key hashes, users, roles and groups in memory. Each environment has an immutable `eval.Config` snapshot. A write builds a new snapshot and swaps it in. The config `version` is a counter in memory and starts again after a restart.

Connected clients exist in memory only. Evaluation counters are in memory and reach SQLite every minute.

## Tables by feature

| Feature | Tables |
|---|---|
| Flags | `flags`, `flag_env`, `flag_env_versions`, `deleted_flags`, `environments`, `projects`, `segments` |
| API keys | `api_keys` |
| Identity | `users`, `sessions`, `service_accounts`, `login_events` |
| Roles and access | `roles`, `groups`, `group_members`, `assignments` |
| Runtime settings | `settings` |
| Audit | `events` |
| Scheduler | `jobs` |
| Change requests | `cr_settings`, `change_requests` |
| Insights | `eval_counts` (hourly), `eval_counts_daily` |
| Signals | `signal_endpoints`, `signals`, `action_sets`, `action_runs` |
| Release plans | `release_templates`, `release_plans` |
| Experiments | `experiments`, `experiment_units`, `experiment_values`, `experiment_totals`, `experiment_pending`, `experiment_batches`, `experiment_purges` |
| Pipelines | `pipelines`, `pipeline_versions`, `runs`, `run_steps`, `releases` |
| Code references | `code_repos`, `code_repo_flags`, `code_refs` |
| Webhooks | `webhooks` |

### Flag tables

| Table | Key | Holds |
|---|---|---|
| `flags` | `key` | `description`, `project`, `owner`, `purpose`, `remove_by`, `created_at` |
| `flag_env` | `flag_key`, `env_key` | `enabled`, `def` (the default), `rules`, `version` |
| `flag_env_versions` | `flag_key`, `env_key` | The last version of a removed flag state, so that versions never repeat |
| `deleted_flags` | `flag_key` | The project of a deleted flag, for change request protection |

The columns `enabled`, `def` and `rules` of `flags` are not used. Only the first migration reads them.

### Code reference tables

| Table | Key | Holds |
|---|---|---|
| `code_repos` | `name` | `branch`, `commit_id` and `scanned_at` of the last scan |
| `code_repo_flags` | `repo`, `flag` | The flags that a scan searched for, with branch, commit and time, so a flag with no places counts as covered |
| `code_refs` | `repo`, `flag`, `path`, `line` | Places of a flag key. No source text |

They are read from SQLite, not held in memory.

### Webhooks table

`webhooks` holds the URL, signing secret, filters and delivery state of each webhook. `cursor` is the id of the last event that was handled, and `revision` changes on each save, so that a delivery in flight does not overwrite newer settings.

### Events table

`events` holds audit events of domain changes and pipeline events. It is also the queue of [webhooks](../guides/webhooks.md). A domain change and its event commit in one transaction. The [audit log](../guides/audit.md) documents the fields and types.

## Schema migrations

Migrations are the ordered list `migrations` in `internal/database/migrate.go`. `PRAGMA user_version` counts the steps that ran.

- At start, the server runs all pending steps in one transaction. A failed step leaves the database unchanged, and the server does not start.
- A database with a higher `user_version` than the binary knows is refused.
- A step on `develop` or `main` is never edited or moved. A schema change is a new step at the end.
- Step 17 creates the code reference tables and step 18 creates `webhooks`.
- Step 19 adds `owner`, `purpose` and `remove_by` to `flags`.
- Step 20 adds `production` to `environments` and sets it for the key `production`.
- Step 21 adds `old_token_hash` and `old_token_until` to `signal_endpoints`.

A new database gets the environment `production`, the project `default` and the root roles `admin`, `editor` and `viewer`.

## Data that survives and data that does not

| Event | Lost |
|---|---|
| Restart with SIGTERM | The connected clients list and the last results of query safeguards |
| Crash | The connected clients list, the last results of query safeguards and up to 60 seconds of evaluation counts |
| [Restore](../operations/backup-restore.md) | Everything written after the backup |
