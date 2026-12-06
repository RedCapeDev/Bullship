# Operations

How to back up, restore, upgrade and give API keys to a Bullship server that runs
from the Helm chart. Unless a section says otherwise, each procedure here was run
on a kind cluster. `hack/chart-e2e.sh` repeats the backup, restore, static key
and upgrade steps.

The commands use the release name `bullship`, so the pod is `bullship-0` and the
volume is `data-bullship-0`. With another release name, change both. Add
`-n <namespace>` to each command.

## What to keep safe

| What | Where | How to keep it |
|---|---|---|
| Flags, environments, projects, API keys made in the UI | `/data/bullship.db` on the volume | `bullship backup`, or Litestream |
| The admin token | the Secret in `auth.existingSecret` | your secret store |
| Static API keys | the Secrets in `staticKeys` | your secret store |

The database keeps only a hash of each API key. A backup does not contain tokens.

## Back up

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > bullship-$(date +%F).db
```

- The server keeps running. Clients see no change.
- The file is a complete SQLite database (`VACUUM INTO`), not a copy of a file
  that is being written. It starts with `SQLite format 3`.
- Do not use `-t` with `kubectl exec`. A terminal changes the bytes.
- The copy is made on the volume first, so the volume needs free space equal to
  the size of the database. A copy left by a backup that was killed is deleted
  at the next start.
- To back up on a schedule, run this command from a CI job or a cron job outside
  the cluster, or use Litestream (below).

## Restore

Take a backup first: it is your way back if you restore the wrong file.

```bash
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < bullship-2026-12-01.db
kubectl delete pod bullship-0
```

1. `restore` checks the file: a SQLite database, no damage, the Bullship tables,
   and a schema that this version knows. If a check fails, nothing changes.
2. The file waits on the volume as `bullship.db.restore`. The running server does
   not see it.
3. The new pod replaces the database with the file before it opens it. The old
   database stays on the volume as `bullship.db.before-restore` until the next restore.

Changes made between the `restore` command and the restart are lost.

API keys made in the UI come back with the database. Static keys come from
Secrets, not from the database, so a restore does not change them.

### Restore drill

Do this once before you need it. It is what `hack/chart-e2e.sh` does.

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > drill.db
helm uninstall bullship --wait
kubectl delete pvc data-bullship-0
helm install bullship <chart> -f values.yaml --wait     # empty: no flags
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < drill.db
kubectl delete pod bullship-0                           # the flags and keys are back
```

## Upgrade

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > before-upgrade.db
helm upgrade bullship <chart> --version <new> -f values.yaml --wait
```

- The new version changes the database schema when it starts. Each step runs
  in order, in one transaction, so an upgrade from any older version works.
- There is one pod, so the server is down while it restarts. Applications that
  use an SDK keep the last flags they received.

### Roll back

Not yet run with two real releases: no release has a schema change yet. The
restore step is the one tested above.

If the new version does not start, run `helm rollback bullship`. A schema change
that fails is not written, so the old version starts on the same data.

If the new version started, it changed the schema. The old version then refuses
to start with `database schema version N is newer than this binary (M)`. Put the
backup back while the new version still runs, then roll back:

```bash
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < before-upgrade.db
helm rollback bullship
```

The old version applies the backup when it starts. Changes made after the
upgrade are lost. This needs an old version that has `bullship restore`, which
every release from 0.1.0 has. With an older one, delete the volume, install the
old version, and restore into it as in the restore drill.

## Static API keys

An application chart and Bullship can share one Secret, so a new install needs
no click in the UI.

```bash
kubectl create secret generic shop-flags --from-literal=token=$(openssl rand -hex 32)
```

Bullship values:

```yaml
staticKeys:
  - name: shop          # a-z, 0-9, '.', '_' and '-'
    type: server        # server or client
    env: production
    projects: []        # empty: all projects
    secret:
      name: shop-flags
      key: token
```

Application values or manifest:

```yaml
env:
  - name: BULLSHIP_API_KEY
    valueFrom:
      secretKeyRef:
        name: shop-flags
        key: token
```

- The token must have 16 characters or more and must not be the admin token.
- Make the Secret with `--from-literal` or `printf`, not from a file that ends
  with a newline. The server ignores the newline, but an application that reads
  the same Secret sends it, and its requests fail.
- If a key is wrong, the server does not start, and the log gives the line
  number (the position in `staticKeys`, from 1). While it does not start,
  `bullship backup` cannot run either: back up before you change `staticKeys`,
  and use `helm rollback` to get back.
- If the environment does not exist yet, the server logs a warning and starts.
  The key works when someone creates the environment.
- The UI shows static keys with a "Static" badge and no Revoke button. To revoke
  one, remove it from `staticKeys` and upgrade.
- The server reads tokens at start. After you change a Secret, restart it:
  `kubectl rollout restart statefulset/bullship`.
- To rotate a token with no failed requests: add a second key with a new name and
  a new Secret, upgrade, move the application to the new Secret, then remove the
  old key.

## Continuous backup with Litestream

[Litestream](https://litestream.io) runs next to the server and copies each change
to S3 (or a store that speaks S3) about once a second. When the volume is lost, the
pod gets the data back from the replica before the server starts.

Tested with Litestream 0.5.19 in a namespace that enforces Pod Security
"restricted", with `rclone serve s3` as the store: replicate, restart, delete the
volume and install again, `bullship restore` with Litestream running, and
restore to a point in time.

Credentials and configuration:

```bash
kubectl create secret generic litestream \
  --from-literal=LITESTREAM_ACCESS_KEY_ID=<id> \
  --from-literal=LITESTREAM_SECRET_ACCESS_KEY=<secret>
kubectl create configmap litestream --from-file=litestream.yml
```

`litestream.yml`:

```yaml
dbs:
  - path: /data/bullship.db
    replica:
      type: s3
      bucket: bullship
      path: bullship.db
      region: us-east-1
      # Only for an S3-compatible store that is not AWS:
      endpoint: http://s3.s3.svc.cluster.local:8080
      force-path-style: true
```

Bullship values:

```yaml
networkPolicy:
  enabled: true
  # The server calls nothing, so the chart denies all egress. Litestream calls
  # DNS and the store. For AWS S3, allow port 443 to the S3 addresses instead.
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
# Before the server starts: if the volume has no database and the replica has
# one, copy it back. On a normal restart the database exists, so this does nothing.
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
# While the server runs: copy each change to the replica.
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

What to know:

- If the node fails, changes from the last second or so can be lost.
- Litestream does not replace backups. It copies a mistake, such as a deleted
  flag, as fast as it copies good data. Go back to before the mistake with a
  restore to a point in time:

  ```bash
  kubectl exec bullship-0 -c litestream -- litestream restore -config /etc/litestream/litestream.yml \
    -timestamp 2026-12-05T12:00:00Z -o /data/pit.db /data/bullship.db
  kubectl exec bullship-0 -c bullship -- /bullship restore /data/pit.db
  kubectl exec bullship-0 -c litestream -- rm /data/pit.db
  kubectl delete pod bullship-0
  ```

  `litestream ltx -config /etc/litestream/litestream.yml /data/bullship.db` in the
  same container lists the transactions and their times. How far back you can go,
  and how exactly, depends on Litestream's retention and compaction settings.
- `bullship backup` and `bullship restore` work with Litestream running. After a
  restore, Litestream sends the restored data to the replica.
