---
title: Upgrade and roll back
description: How to upgrade a Bullship server and how to roll back after the new version changed the database schema.
---

# Upgrade and roll back

The commands use the Helm release name `bullship`. Add `-n <namespace>` to each command.

## Upgrade Bullship

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > before-upgrade.db
helm upgrade bullship oci://ghcr.io/redcapedev/charts/bullship --version NEW_VERSION -f values.yaml --wait
```

- A new version can change the database schema when it starts. It runs all pending migration steps in order, in one transaction, so an upgrade from any older version works.
- There is one pod, so the server is down while it restarts. Applications that use an SDK keep the last flags they received.
- Pipeline runs that are active continue after the restart. See [runs and restarts](../guides/pipelines.md#restarts-and-unfinished-runs).
- The server deletes audit and login events older than `audit_retention_days` (default 365) at start and then daily. The first start after an upgrade from `0.1.0` or `0.1.1` already removes older events. Back up first if you need them. See [audit](../guides/audit.md).
- From `0.5.0` on, the server keeps the step logs of the newest 100 runs of each pipeline. The first start after an upgrade from an older version removes the older logs. See [step logs](../guides/pipelines.md#step-logs-and-outputs).

Do not change `nameOverride`, `fullnameOverride` or the `persistence` values in an upgrade. See the [Helm chart](../reference/helm-chart.md).

With Docker, back up, then start a container with the new image tag on the same volume.

## Roll back

If the new version does not start, run:

```bash
helm rollback bullship
```

A schema change that fails is not written, so the old version starts on the same data.

If the new version started and changed the schema, the old version refuses to start with `database schema version N is newer than this binary (M)`. Stage the backup while the new version still runs, then roll back:

```bash
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < before-upgrade.db
helm rollback bullship
```

The old version applies the backup when it starts. Changes made after the upgrade are lost. The old version must have `bullship restore`, which every release from `0.1.0` has. With an older one, delete the volume, install the old version and restore into it as in the [restore drill](backup-restore.md#restore-drill).

The restore step has an automated test in `hack/chart-e2e.sh`. A roll back across a schema change does not. Keep the backup until you trust the new version.

### Roll back to 0.1.0 or 0.1.1

The charts `0.1.0` and `0.1.1` pull the image from `ghcr.io/bullship-industries`, which no longer exists. `helm rollback` then works only on a node that still has the image. Use the new address instead of `helm rollback`:

```bash
helm upgrade bullship oci://ghcr.io/redcapedev/charts/bullship --version 0.1.1 -f values.yaml \
  --set image.repository=ghcr.io/redcapedev/bullship --wait
```
