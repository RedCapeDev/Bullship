---
title: Getting started
description: How to install Bullship with Helm or Docker, create a flag, make an API key and evaluate the flag with curl.
---

# Getting started

Bullship is a self-hosted feature flag server. It is one Go binary with a web UI and one SQLite file. The published version of the image and the Helm chart is `0.6.0`.

Do one of the two installs, then follow the steps from [sign in](#sign-in).

## Install Bullship with Helm

The Helm chart needs Kubernetes 1.25 or later. The chart does not create the admin token. Make a Secret for it first:

```bash
kubectl create secret generic bullship-admin --from-literal=admin-token=$(openssl rand -hex 32)
helm install bullship oci://ghcr.io/redcapedev/charts/bullship --version 0.6.0 --set auth.existingSecret=bullship-admin
```

Forward the Service to your machine and read the admin token:

```bash
kubectl port-forward svc/bullship 8080:80
```

```bash
kubectl get secret bullship-admin -o jsonpath='{.data.admin-token}' | base64 -d
```

The [Helm chart reference](reference/helm-chart.md) lists every value.

## Run Bullship with Docker

```bash
openssl rand -hex 32 > admin-token
docker run -d --name bullship -p 127.0.0.1:8080:8080 -v bullship-data:/data \
  -v "$PWD/admin-token:/run/secrets/admin-token:ro" \
  -e BULLSHIP_ADMIN_TOKEN_FILE=/run/secrets/admin-token \
  ghcr.io/redcapedev/bullship:0.6.0
```

The server reads its settings from [environment variables](reference/configuration.md). The data is in the `bullship-data` volume.

## Sign in

Open `http://localhost:8080`, choose **Admin token** and paste the token. For email and password accounts, see [access control](guides/access-control.md).

Set the URL and token for the curl commands below. With Docker:

```bash
export BULLSHIP_URL=http://localhost:8080
export TOKEN=$(cat admin-token)
```

With Helm:

```bash
export BULLSHIP_URL=http://localhost:8080
export TOKEN=$(kubectl get secret bullship-admin -o jsonpath='{.data.admin-token}' | base64 -d)
```

A new Bullship database has one environment, `production`, and one project, `default`.

## Create a flag

```bash
curl -X PUT "$BULLSHIP_URL/api/flags/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"description":"New checkout page"}'
```

```json
{"key":"new-checkout","description":"New checkout page","project":"default"}
```

A new flag is off in every environment. In the UI, use **New flag** on the Flags page.

![Creating the flag new-checkout on the Flags page and turning it on in production](assets/screenshots/first-flag.gif)

## Enable the flag in an environment

```bash
curl -X PUT "$BULLSHIP_URL/api/environments/production/flags/new-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"enabled":true,"default":true}'
```

```json
{"enabled":true,"default":true,"rules":[],"version":1}
```

The request replaces the whole flag state. `default` is the value an enabled flag returns when no rule matches. See [flags](guides/flags.md).

## Make an API key

An application reads flags with a server key or a client key. A server key is secret. A client key is public and is for browsers. Both belong to one environment.

```bash
curl -X POST "$BULLSHIP_URL/api/api-keys" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"quickstart","type":"server","env":"production"}'
```

```json
{"key":{"id":"9e2d4d7c66987a0f","name":"quickstart","type":"server","env":"production","projects":["*"],"prefix":"bs_server_xlr5","created_at":"2026-12-24T19:27:39.028813556Z","last_used_at":null,"revoked_at":null,"static":false,"service_account_id":0},"token":"bs_server_xlr5koul2ot562dmmnn4y3pibq"}
```

The response shows the token once. Copy it:

```bash
export BULLSHIP_API_KEY=bs_server_xlr5koul2ot562dmmnn4y3pibq
```

## Evaluate the flag with curl

The request body is the evaluation context.

```bash
curl -X POST "$BULLSHIP_URL/api/environments/production/evaluate/new-checkout" \
  -H "Authorization: Bearer $BULLSHIP_API_KEY" \
  -d '{"userId":"42"}'
```

```json
{"key":"new-checkout","value":true,"reason":"default"}
```

## Next steps

- [Concepts](concepts.md): the terms Bullship uses.
- [Flags](guides/flags.md): rules, rollouts, variants and segments.
- [SDKs](sdks/index.md): read flags from your application.
- [Security](operations/security.md): harden the deployment before production use.
- [Backup and restore](operations/backup-restore.md).
