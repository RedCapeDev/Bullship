---
title: Helm chart
description: Every value of the Bullship Helm chart with its type, default and effect, and the objects the chart creates.
---

# Helm chart

The Bullship Helm chart is `oci://ghcr.io/redcapedev/charts/bullship`, version `0.3.0`. It needs Kubernetes 1.25 or later. Its source is `charts/bullship/`. The file `values.schema.json` rejects unknown keys at the top level and in most objects.

```bash
helm install bullship oci://ghcr.io/redcapedev/charts/bullship \
  --version 0.3.0 --set auth.existingSecret=bullship-admin
```

## Objects the chart creates

| Object | When |
|---|---|
| StatefulSet with 1 replica and a PersistentVolumeClaim named `data-bullship-0` for release `bullship` | always |
| Service of type `ClusterIP` with ports `http` and `metrics` | always |
| ServiceAccount | `serviceAccount.create` |
| Role and RoleBinding for pipelines, in each step namespace | `pipelines.enabled` |
| Role and RoleBinding for monitoring, in each monitored namespace without a pipelines Role | monitored namespaces exist |
| CronJob for the Git export | `pipelines.enabled` and `pipelines.gitExport.enabled` |
| Ingress | `ingress.enabled` |
| HTTPRoute | `httpRoute.enabled` |
| NetworkPolicy | `networkPolicy.enabled` |
| ServiceMonitor | `serviceMonitor.enabled` |
| Test Pod that runs `bullship healthcheck` | `helm test` |

The chart creates no cluster-scoped objects. It has no replica count: Bullship runs as one pod, because SQLite has one writer and each process keeps its own copy of the flags in memory.

## Names and image values

Set `nameOverride` and `fullnameOverride` before the first install and do not change them. A new name gives a new, empty volume, and the server starts with no flags and no error. The old volume stays.

| Value | Type | Default | Effect |
|---|---|---|---|
| `nameOverride` | string | `""` | Replaces the chart name in resource names. |
| `fullnameOverride` | string | `""` | Replaces the full resource name. Names are cut to 52 characters. |
| `image.repository` | string | `ghcr.io/redcapedev/bullship` | Image repository. |
| `image.tag` | string | `""` | Image tag. Empty means the chart `appVersion`. |
| `image.digest` | string | `""` | `sha256:` and 64 hex digits. When set, the chart uses it and ignores the tag. |
| `image.pullPolicy` | `Always`, `IfNotPresent` or `Never` | `IfNotPresent` | Pull policy of the server, test and Git export containers. |
| `imagePullSecrets` | list | `[]` | Pull secrets of the server, test and Git export pods. |

## Admin token and API key values

| Value | Type | Default | Effect |
|---|---|---|---|
| `auth.existingSecret` | string | `""` | Required. Name of a Secret with the admin token, 16 characters or more. The chart never creates it. |
| `auth.secretKey` | string | `admin-token` | Key in that Secret. |
| `staticKeys` | list | `[]` | [Static API keys](../operations/static-api-keys.md) from Secrets. |
| `staticKeys[].name` | string | required | 1 to 64 characters: `a-z`, `0-9`, `.`, `_`, `-`. It cannot start with a dot. |
| `staticKeys[].type` | `server` or `client` | required | Key type. |
| `staticKeys[].env` | string | required | Environment key. |
| `staticKeys[].projects` | list of strings | all projects | Project keys, or `*`. |
| `staticKeys[].secret.name` | string | required | Secret that holds the token. |
| `staticKeys[].secret.key` | string | required | Key in that Secret. |

The server reads the admin token and static keys at start. Restart the pod after you change a Secret:

```bash
kubectl rollout restart statefulset/bullship
```

## Server setting values

| Value | Type | Default | Effect |
|---|---|---|---|
| `logLevel` | `debug`, `info`, `warn` or `error` | `info` | Sets `BULLSHIP_LOG_LEVEL`. |
| `corsOrigins` | list of strings | `[]` | Sets `BULLSHIP_CORS_ORIGINS`. |
| `streams.max` | integer, 0 or more | `1000` | Sets `BULLSHIP_MAX_STREAMS`. `0` means no cap. |

A stream costs about 40 KiB of memory, and about 190 KiB with the largest request the server accepts. A `/stream` client adds the size of its own flag values. Clients of `/config/stream` with the same projects share one copy of the config. A client key is public, so keep `streams.max` times 190 KiB under the memory limit.

## Persistence values

Kubernetes does not let the persistence values change after the first install. To grow the volume, resize the PersistentVolumeClaim by hand. `helm uninstall` keeps the claim.

| Value | Type | Default | Effect |
|---|---|---|---|
| `persistence.size` | string | `1Gi` | Size of the data volume. |
| `persistence.storageClass` | string | `""` | StorageClass. Empty means the cluster default. |
| `persistence.accessMode` | `ReadWriteOnce` or `ReadWriteOncePod` | `ReadWriteOnce` | Access mode of the claim. |

## Service, Ingress and HTTPRoute values

| Value | Type | Default | Effect |
|---|---|---|---|
| `service.port` | integer 1 to 65535 | `80` | Port for applications and the UI. |
| `service.metricsPort` | integer 1 to 65535 | `9090` | Port for Prometheus metrics, without authentication. |
| `service.annotations` | map of strings | `{}` | Annotations of the Service. |
| `ingress.enabled` | boolean | `false` | Creates an Ingress that sends `/` to the `http` port. Needs at least one host. |
| `ingress.className` | string | `""` | `ingressClassName`. |
| `ingress.annotations` | map of strings | `{}` | Annotations of the Ingress. |
| `ingress.hosts` | list of strings | `[]` | Host names. The UI must be at the root path of a host. |
| `ingress.tls` | list | `[]` | Ingress `tls` entries. |
| `httpRoute.enabled` | boolean | `false` | Creates a Gateway API HTTPRoute (`gateway.networking.k8s.io/v1`). Needs at least one parent. |
| `httpRoute.parentRefs` | list | `[]` | Gateways to attach to. |
| `httpRoute.hostnames` | list of strings | `[]` | Host names of the route. |

Behind a proxy that ends TLS, read [the limit for signed-in users](../operations/security.md#signed-in-users-behind-a-tls-proxy).

## Pipeline values

| Value | Type | Default | Effect |
|---|---|---|---|
| `pipelines.enabled` | boolean | `false` | Gives the server the rights to run [pipeline](../guides/pipelines.md) Jobs and mounts its service account token. |
| `pipelines.namespaces` | list of strings | `[]` | Namespaces where steps run. Required when pipelines are enabled. The first is the default. The namespaces must exist. |
| `pipelines.stepServiceAccount` | string | `""` | Service account of step pods. Empty means the default of each namespace. |
| `pipelines.gitExport.enabled` | boolean | `false` | Creates a CronJob that pushes all pipelines to Git. |
| `pipelines.gitExport.schedule` | string | `*/15 * * * *` | Cron schedule. |
| `pipelines.gitExport.repo` | string | `""` | HTTPS URL of the repository. Required with the export. |
| `pipelines.gitExport.branch` | string | `main` | Branch. It needs at least one commit. |
| `pipelines.gitExport.path` | string | `pipelines` | Directory that receives `pipelines.yaml`. |
| `pipelines.gitExport.existingSecret` | string | `""` | Required with the export. Secret with the keys `api-key` (an admin key) and `git-token`. |
| `pipelines.gitExport.image` | string | `alpine/git:2.49.1` | Image of the export job. |

The pipelines Role allows `create`, `get`, `list`, `watch` and `delete` on `jobs`, and `get` and `list` on `pods` and `pods/log`.

## Monitoring values

The monitored namespaces are `monitoring.namespaces`, or `pipelines.namespaces` when that list is empty. This also applies when `pipelines.enabled` is `false`.

| Value | Type | Default | Effect |
|---|---|---|---|
| `monitoring.prometheusURL` | string | `""` | Prometheus base URL, `http` or `https`, without query or fragment. Empty means no charts and no [query safeguards](../guides/release-templates.md#prometheus-query-safeguards). |
| `monitoring.prometheusPort` | integer 1 to 65535, or `""` | `""` | Prometheus pod port for the NetworkPolicy. Empty means the URL port, else 443 or 80. Set it when the Service port differs from the pod port. |
| `monitoring.namespaces` | list of strings | `[]` | Namespaces the [Monitoring page](../guides/monitoring.md) may show. The chart creates a Role with `get` and `list` on `pods` where the pipelines Role does not cover one. |

## Network policy values

| Value | Type | Default | Effect |
|---|---|---|---|
| `networkPolicy.enabled` | boolean | `false` | Creates a NetworkPolicy for ingress and egress. |
| `networkPolicy.ingressFrom` | list of peers | `[]` | Sources for the API and UI. Empty means everyone. The chart adds the test pod and the Git export pod. |
| `networkPolicy.metricsFrom` | list of peers | `[]` | Sources for the metrics port. Empty means nobody. |
| `networkPolicy.extraEgress` | list of egress rules | `[]` | More egress rules. |

With the policy on, egress is as follows.

| Condition | Allowed egress |
|---|---|
| Pipelines enabled, or monitored namespaces exist | TCP 443 and 6443, UDP and TCP 53, to any address |
| `monitoring.prometheusURL` set | The Prometheus port, and UDP and TCP 53, to any address |
| Neither | none, unless `extraEgress` adds rules |

The `http` and `metric_gate` pipeline blocks on other ports, [webhooks](../guides/webhooks.md), an OIDC issuer and sidecars need `extraEgress` rules.

## Pod and security values

The default security contexts pass the Pod Security Standard "restricted". On OpenShift, remove `runAsUser`, `runAsGroup` and `fsGroup`, because the platform assigns them.

| Value | Type | Default | Effect |
|---|---|---|---|
| `resources` | object | requests `cpu: 25m`, `memory: 64Mi`; limit `memory: 256Mi` | Resources of the server container. There is no CPU limit. |
| `serviceAccount.create` | boolean | `true` | Creates the ServiceAccount. |
| `serviceAccount.name` | string | `""` | Empty means the full resource name, or `default` when `create` is `false`. |
| `serviceAccount.annotations` | map of strings | `{}` | Annotations of the ServiceAccount. |
| `podSecurityContext` | object | `runAsNonRoot: true`, `runAsUser`, `runAsGroup` and `fsGroup` `65532`, `fsGroupChangePolicy: OnRootMismatch`, `seccompProfile.type: RuntimeDefault` | Security context of the server, test and Git export pods. |
| `securityContext` | object | `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]` | Security context of the server, test and Git export containers. |
| `podAnnotations` | map of strings | `{}` | Annotations of the server pod. |
| `podLabels` | map of strings | `{}` | Labels of the server pod. |
| `nodeSelector` | map of strings | `{}` | Node selector of the server and test pods. |
| `tolerations` | list | `[]` | Tolerations of the server and test pods. |
| `affinity` | object | `{}` | Affinity of the server pod. |
| `priorityClassName` | string | `""` | Priority class of the server pod. |
| `terminationGracePeriodSeconds` | integer, 11 or more | `30` | Shutdown time. The server needs at most 10 seconds. |

## Extension values

| Value | Type | Default | Effect |
|---|---|---|---|
| `extraEnv` | list | `[]` | More environment variables for the server, for example [OIDC settings](configuration.md#oidc-login). |
| `extraVolumes` | list | `[]` | More pod volumes. |
| `extraVolumeMounts` | list | `[]` | More mounts in the server container. |
| `sidecars` | list of containers | `[]` | More containers, used as written. |
| `initContainers` | list of containers | `[]` | Containers that run before the server starts. |
| `serviceMonitor.enabled` | boolean | `false` | Creates a Prometheus Operator ServiceMonitor. |
| `serviceMonitor.interval` | string | `30s` | Scrape interval. |
| `serviceMonitor.labels` | map of strings | `{}` | Labels your Prometheus selects ServiceMonitors by. |
| `global` | object | not set | Set by Helm when the chart is a subchart. |
| `enabled` | boolean | not set | For a parent chart that uses a dependency condition. |

In a namespace that enforces "restricted", each sidecar and init container needs `allowPrivilegeEscalation: false` and `capabilities.drop: [ALL]`.

## Probes

The startup and readiness probes call `/readyz`. The liveness probe calls `/livez`. See [probes](../operations/observability.md#probes).
