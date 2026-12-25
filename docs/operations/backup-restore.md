---
title: Backup and restore
description: How to back up and restore a Bullship server, run a restore drill and replicate the database continuously with Litestream.
---

# Backup and restore

Bullship keeps its data in one SQLite file. The commands on this page use the Helm release name `bullship`, so the pod is `bullship-0` and the volume claim is `data-bullship-0`. With another release name, change both. Add `-n <namespace>` to each command.

The backup, restore and restore drill steps are repeated by `hack/chart-e2e.sh` on a kind cluster.

## What to keep safe

| What | Where | How to keep it |
|---|---|---|
| Flags, environments, projects, users, API keys made in the UI or API, pipelines, audit events | `/data/bullship.db` on the volume | `bullship backup`, or Litestream |
| The admin token | the Secret in `auth.existingSecret` | your secret store |
| Static API keys | the Secrets in `staticKeys` | your secret store |

The database keeps only a hash of each API key. A backup does not contain API key tokens. It does hold the URL and the signing secret of each [webhook](../guides/webhooks.md) in readable form, because the server needs them to send. Treat a backup, and a Litestream replica, as sensitive data: it holds those secrets, key and password hashes, pipeline definitions with their parameters, and run logs.

## Back up the database

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > bullship-$(date +%F).db
```

With Docker:

```bash
docker exec bullship /bullship backup - > bullship-$(date +%F).db
```

- The server keeps running. Clients see no change.
- The file is a complete SQLite database made with `VACUUM INTO`, not a copy of a file that is being written. It starts with `SQLite format 3`.
- Do not use `-t` with `kubectl exec` or `docker exec`. A terminal changes the bytes.
- The command makes the copy next to the database first, so the volume needs free space equal to the size of the database. The server deletes a copy left by a killed backup at its next start.
- To back up on a schedule, run the command from a CI job or a cron job outside the cluster, or use Litestream.

## Restore a backup

Take a backup first. It is your way back if you restore the wrong file.

```bash
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < bullship-2026-12-01.db
kubectl delete pod bullship-0
```

With Docker:

```bash
docker exec -i bullship /bullship restore - < bullship-2026-12-01.db
docker restart bullship
```

1. `bullship restore` checks the file: a SQLite database, no damage, the Bullship tables, and a schema version that this binary knows. If a check fails, nothing changes.
2. The file waits on the volume as `bullship.db.restore`. The running server does not read it.
3. The next server start replaces the database with the file before it opens it. The old database stays on the volume as `bullship.db.before-restore` until the next restore.

Changes made between the `restore` command and the restart are lost.

After a restore, webhooks continue from the position in the backup, so receivers can get some events again.

A restore brings back the database as it was: API keys made in the UI return, and a key revoked after the backup works again. Revoke it again. The same is true for signal tokens and webhook secrets that you rotated after the backup: rotate them again. Static keys come from Secrets, so a restore does not change them.

To go back to the database that a restore replaced, run `bullship restore /data/bullship.db.before-restore` and restart.

## Restore drill

Run this once before you need it. It deletes the volume, so use a test install.

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > drill.db
helm uninstall bullship --wait
kubectl delete pvc data-bullship-0
helm install bullship oci://ghcr.io/redcapedev/charts/bullship --version 0.3.0 -f values.yaml --wait
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < drill.db
kubectl delete pod bullship-0
```

After the install and before the restore, the server has no flags. After the last command, the flags and API keys are back.

## Continuous backup with Litestream

[Litestream](https://litestream.io) runs next to the server and copies each change to S3, or a store that speaks S3, about once a second. When the volume is lost, the pod gets the data back from the replica before the server starts.

Tested with Litestream 0.5.19 in a namespace that enforces Pod Security "restricted", with `rclone serve s3` as the store: replicate, restart, delete the volume and install again, `bullship restore` with Litestream running, and restore to a point in time.

### Create the Litestream credentials and configuration

```bash
kubectl create secret generic litestream \
  --from-literal=LITESTREAM_ACCESS_KEY_ID=YOUR_ACCESS_KEY_ID \
  --from-literal=LITESTREAM_SECRET_ACCESS_KEY=YOUR_SECRET_ACCESS_KEY
kubectl create configmap litestream --from-file=litestream.yml
```

The file `litestream.yml`. Keep `endpoint` and `force-path-style` only for an S3-compatible store that is not AWS:

```yaml
dbs:
  - path: /data/bullship.db
    replica:
      type: s3
      bucket: bullship
      path: bullship.db
      region: us-east-1
      endpoint: http://s3.s3.svc.cluster.local:8080
      force-path-style: true
```

### Set the Bullship values for Litestream

The init container copies the database back when the volume has none and the replica has one. On a normal restart the database exists, so it does nothing. The sidecar copies each change while the server runs. The egress rules let Litestream call DNS and the store; for AWS S3, allow port 443 to the S3 addresses instead.

```yaml
networkPolicy:
  enabled: true
  extraEgress:
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: kube-system
      ports:
        - port: 53
          protocol: UDP
        - port: 53
          protocol: TCP
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: s3
      ports:
        - port: 8080
extraVolumes:
  - name: litestream
    configMap:
      name: litestream
initContainers:
  - name: litestream-restore
    image: litestream/litestream:0.5.19
    args: [restore, -if-db-not-exists, -if-replica-exists, -config, /etc/litestream/litestream.yml, /data/bullship.db]
    envFrom:
      - secretRef:
          name: litestream
    securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop: [ALL]
    volumeMounts:
      - name: data
        mountPath: /data
      - name: litestream
        mountPath: /etc/litestream
        readOnly: true
sidecars:
  - name: litestream
    image: litestream/litestream:0.5.19
    args: [replicate, -config, /etc/litestream/litestream.yml]
    envFrom:
      - secretRef:
          name: litestream
    securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop: [ALL]
    resources:
      requests:
        cpu: 10m
        memory: 32Mi
      limits:
        memory: 128Mi
    volumeMounts:
      - name: data
        mountPath: /data
      - name: litestream
        mountPath: /etc/litestream
        readOnly: true
```

### Limits of Litestream replication

- If the node fails, changes from the last second or so can be lost.
- Litestream does not replace backups. It copies a mistake, such as a deleted flag, as fast as it copies good data.
- `bullship backup` and `bullship restore` work with Litestream running. After a restore, Litestream sends the restored data to the replica.

### Restore to a point in time with Litestream

To go back to before a mistake:

```bash
kubectl exec bullship-0 -c litestream -- litestream restore -config /etc/litestream/litestream.yml \
  -timestamp 2026-12-05T12:00:00Z -o /data/pit.db /data/bullship.db
kubectl exec bullship-0 -c bullship -- /bullship restore /data/pit.db
kubectl exec bullship-0 -c litestream -- rm /data/pit.db
kubectl delete pod bullship-0
```

`litestream ltx -config /etc/litestream/litestream.yml /data/bullship.db` in the same container lists the transactions and their times. How far back you can go, and how exactly, depends on the retention and compaction settings of Litestream.
