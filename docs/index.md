---
title: Bullship documentation
description: What Bullship is, how its parts fit together and which page answers which question.
---

# Bullship documentation

Bullship is a self-hosted feature flag server. It is one Go binary with an embedded web UI and one SQLite file. The server keeps all flags in memory, evaluates them without disk access and pushes each change to connected SDKs over server-sent events. It also runs deployment pipelines as Kubernetes Jobs.

This documentation describes the code in the same commit. A released version can have fewer features than `develop`.

## Start here

| Question | Page |
|---|---|
| How do I install Bullship and evaluate a first flag? | [Getting started](getting-started.md) |
| What do the terms mean? | [Concepts](concepts.md) |
| How does my application read flags? | [SDKs](sdks/index.md) |
| How do I run Bullship in production? | [Harden a deployment](operations/security.md) |

## Guides

| Page | Covers |
|---|---|
| [Flags, environments, projects and segments](guides/flags.md) | Flag state, targeting objects and their HTTP API |
| [Change requests](guides/change-requests.md) | Approval, review, scheduled apply |
| [Release templates and release plans](guides/release-templates.md) | Rollout in milestones, timers, safeguards, rollback |
| [Experiments](guides/experiments.md) | A/B tests on a flag rule, events, results |
| [Insights](guides/insights.md) | Evaluation counts, connected clients, stale flags |
| [Signals](guides/signals.md) | Alerts that switch flags |
| [Access control](guides/access-control.md) | Users, OIDC, service accounts, roles, API keys |
| [Audit log](guides/audit.md) | Events, filters, export, retention |
| [Webhooks](guides/webhooks.md) | Audit events sent to other systems |
| [Code references](guides/code-references.md) | Where your code names each flag |
| [Flags as code](guides/flags-as-code.md) | Flags in Git with `bullship export`, `diff` and `apply` |
| [MCP server](guides/mcp.md) | Flags for AI agents |
| [Pipelines](guides/pipelines.md) | Blocks, runs, Kubernetes Jobs, Git export |
| [Monitoring](guides/monitoring.md) | Pod table and Prometheus charts |

## SDKs

| Page | Covers |
|---|---|
| [SDKs](sdks/index.md) | Choice of SDK, outages, readiness, safe defaults |
| [Go SDK](sdks/go.md) | Local evaluation in your process |
| [TypeScript SDK](sdks/typescript.md) | Browser and Node, evaluated flags for one context |
| [Remote clients](sdks/remote-clients.md) | Python, Java, .NET, Rust, PHP and Ruby |
| [OpenFeature](sdks/openfeature.md) | OFREP providers without a Bullship SDK |
| [Wire protocol](sdks/protocol.md) | What a new client must implement |

## Reference

| Page | Covers |
|---|---|
| [HTTP API](reference/api.md) | Authentication, errors, limits and the index of all routes |
| [Flag evaluation](reference/evaluation.md) | Operators, rollouts, variants, bucketing, reasons |
| [Configuration](reference/configuration.md) | Environment variables and runtime settings |
| [Command line](reference/cli.md) | Subcommands of the `bullship` binary |
| [Helm chart](reference/helm-chart.md) | Every chart value |

## Operations

| Page | Covers |
|---|---|
| [Backup and restore](operations/backup-restore.md) | `bullship backup`, `bullship restore`, Litestream |
| [Upgrade and roll back](operations/upgrade.md) | Schema changes and the way back |
| [Static API keys](operations/static-api-keys.md) | API keys from Kubernetes Secrets |
| [Harden a deployment](operations/security.md) | TLS, network rules, keys, pipeline rights |
| [Observability](operations/observability.md) | Probes, metrics, logs |

## Architecture

| Page | Covers |
|---|---|
| [Architecture](architecture/index.md) | Packages, startup, write path, streams |
| [Data model](architecture/data-model.md) | SQLite tables, memory, migrations |
| [Design decisions](architecture/decisions.md) | What was decided and why |
| [Known limits](architecture/limits.md) | Limits, their effect and the way around them |

## Use this documentation with a language model

`llms.txt` in this directory lists every page with a one-line summary. Every page is plain Markdown, has a `title` and a `description` in its front matter, and can be read on its own.
