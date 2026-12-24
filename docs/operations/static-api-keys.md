---
title: Static API keys
description: How to give applications API keys from Kubernetes Secrets or files, without creating them in the UI, and how to rotate them.
---

# Static API keys

A static API key is a server key or client key that the Bullship server reads from a file at start. An application chart and Bullship can share one Secret, so a new install needs no step in the UI. Static keys are not stored in the database. A static key cannot be an admin key.

## Add a static key with the Helm chart

```bash
kubectl create secret generic shop-flags --from-literal=token=$(openssl rand -hex 32)
```

Bullship values. An empty `projects` list means all projects:

```yaml
staticKeys:
  - name: shop
    type: server
    env: production
    projects: []
    secret:
      name: shop-flags
      key: token
```

Application manifest:

```yaml
env:
  - name: BULLSHIP_API_KEY
    valueFrom:
      secretKeyRef:
        name: shop-flags
        key: token
```

The value fields are listed in the [Helm chart](../reference/helm-chart.md#admin-token-and-api-key-values) reference.

## Add a static key without the chart

Set `BULLSHIP_KEYS` to one line per key. See the [line format](../reference/configuration.md#api-keys-from-files).

```bash
BULLSHIP_KEYS='shop server production /run/secrets/shop-token'
```

## Token rules

- The token has 16 characters or more and is not the admin token.
- Two static keys cannot share a name or a token.
- Make the Secret with `--from-literal` or `printf`, not from a file that ends with a newline. The server ignores the newline, but an application that reads the same Secret sends it, and its requests fail.

## Errors at start

A wrong static key stops the server. The log names the line number, counted from 1, which is the position in `staticKeys`. While the server does not start, `kubectl exec` cannot run `bullship backup`. Back up before you change `staticKeys`, and use `helm rollback` to return.

If the environment of a static key does not exist, the server logs a warning and starts. The key works when someone creates the environment.

## Revoke and rotate static keys

The UI shows a static key with a "Static" badge and no Revoke button. A revoke request through the API returns 400. To revoke a static key, remove it from `staticKeys` and upgrade. Deleting an environment does not revoke a static key.

The server reads tokens at start. After you change a Secret, restart the server:

```bash
kubectl rollout restart statefulset/bullship
```

To rotate a token with no failed requests:

1. Add a second static key with a new name and a new Secret, and upgrade.
2. Move the application to the new Secret.
3. Remove the old static key and upgrade.
