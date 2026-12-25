---
title: Harden a deployment
description: The steps to run Bullship safely in production, including TLS, first admin, network rules, keys, audit and pipeline limits.
---

# Harden a deployment

The Bullship server is built to sit behind your own proxy. The steps on this page are the operator's job. To report a vulnerability, or to verify a release signature, see `SECURITY.md` in the repository root.

## TLS

The server speaks plain HTTP and sets no `Strict-Transport-Security` header. End TLS at the Ingress or the Gateway, and send no token over an unencrypted network path.

### Signed-in users behind a TLS proxy

Users signed in with a password or OIDC need two headers from the proxy:

- `Host` as the browser sent it. With another host, a browser that does not send `Sec-Fetch-Site` gets 403 `cross-origin cookie request` on `POST`, `PUT`, `PATCH` and `DELETE`.
- `X-Forwarded-Proto: https`. The server then sets the `Secure` attribute on its cookies. The proxy must overwrite a value that the client sent.

Requests with an admin token or an admin key in the `Authorization` header are not affected.

## First admin user

Make the first user right after the install, or set `BULLSHIP_ADMIN_EMAIL` and `BULLSHIP_ADMIN_PASSWORD` before the first start. While the server has no users, it writes a one-time setup token to its log at each start, and anyone who can read the log can create the first admin user.

## Sign-in attempts

The server limits [password sign-in attempts](../guides/access-control.md#password-sign-in-and-sessions) for each email and client address. It does not limit attempts with tokens, or attempts that spread over many emails or addresses. Generate the admin token with `openssl rand -hex 32`, never choose one, and set a rate limit on `/api/` at the proxy.

Set `BULLSHIP_TRUSTED_PROXIES` to the addresses of your proxy, so that audit and login events show the client address and the sign-in limit counts each client on its own.

## Network rules

Set `networkPolicy.enabled` and name the sources in `networkPolicy.ingressFrom` and `networkPolicy.metricsFrom`. The metrics port has no authentication. The chart Service is `ClusterIP`, and no Ingress or HTTPRoute of the chart sends traffic to the metrics port. See [network policy values](../reference/helm-chart.md#network-policy-values).

With the policy on, add a rule in `networkPolicy.extraEgress` for each [webhook](../guides/webhooks.md) receiver, and for DNS when no other rule opens it. A webhook can reach loopback and private addresses, see [the address rules](../guides/webhooks.md#addresses-that-a-webhook-can-reach).

## Admin credentials and API keys

- The admin token, and each admin key without a service account, can do everything, including making API keys and users. Roles limit users, groups and service accounts, not these keys.
- Users and service accounts can give others only [rights that they have](../guides/access-control.md#giving-rights-to-others).
- Make one admin key for each person, and use the admin token only to make the first key. Then each audit line names a person.
- [Pipelines](../guides/pipelines.md) can change flag states and run containers. Give the `admin` root role only to people and service accounts you trust with that.
- A client key is public. It reads the evaluated flags of its environment and can open streams up to `BULLSHIP_MAX_STREAMS`. Do not put a secret value in a flag that a client key can read.
- When you delete an environment, the server revokes the API keys bound to it. A static key stays until you remove it from `staticKeys`.

## Audit log lines

Each successful change through an admin route writes a log line with `"msg":"audit"`: the key id and name, the method, route, path, status and peer address. Keep these lines in your log store. The [audit events](../guides/audit.md) in the database have their own retention.

## Pipeline privileges

A person who can create and run a pipeline can run any container image in the step namespaces, with the step service account.

- A `container` block can load any Secret of its namespace with `secret_env` and print it to the run log.
- Do not list the namespace of Bullship itself in `pipelines.namespaces`. It holds the admin token Secret.
- Give `pipelines.stepServiceAccount` only the rights that the steps need.
- Params of `http` and `metric_gate` blocks are stored in plain text. They appear in audit events and the Git export. Do not put tokens in them, for example a webhook URL with a token. Use a proxy that reads the token from a Kubernetes Secret, or a `container` block with `secret_env`.
- The `http` and `metric_gate` blocks can reach loopback and private addresses. See [outbound address rules](../guides/pipelines.md#outbound-address-rules).

## Data at rest

The server creates a new database file with mode `0600` and keeps the mode of an existing file. The database stores hashes of API keys, not tokens. It stores webhook URLs and signing secrets in readable form. Protect the volume and the [backups](backup-restore.md) as sensitive data.

## Container security

The image is distroless, has no shell and runs as user 65532. The chart defaults pass the Pod Security Standard "restricted", with a read-only root filesystem and all capabilities dropped.
