---
title: OpenFeature (OFREP)
description: How to read Bullship flags with OpenFeature OFREP providers, with routes, authentication, reasons, variants, errors, ETag and CORS.
---

# OpenFeature (OFREP)

The Bullship server implements the OpenFeature Remote Evaluation Protocol (OFREP). An OFREP provider of OpenFeature can read flags without a Bullship SDK. Give the provider the server address as its base URL, without a path. The provider adds `/ofrep/v1/evaluate/flags` itself.

## OFREP routes

| Route | Purpose |
|---|---|
| `POST /ofrep/v1/evaluate/flags/{key}` | Evaluate one flag |
| `POST /ofrep/v1/evaluate/flags` | Evaluate all flags that the key can read |

## OFREP authentication

Send a server key or a client key as `Authorization: Bearer <key>` or as `X-API-Key: <key>`. The key decides the environment and the projects. An admin key, a service account key and a signed-in user get 403. Use a client key in a browser. See [API keys](../guides/access-control.md#api-keys).

## OFREP request and context

The body is `{"context": {...}}`, and `context` must be an object. It is the evaluation [context](../reference/evaluation.md#context-attributes). When the context has no `userId` and `targetingKey` is a non-empty string, the server also uses it as `userId`, the default unit of [rollouts](../reference/evaluation.md#rollouts).

```sh
curl -X POST "$BULLSHIP_URL/ofrep/v1/evaluate/flags/new-checkout" \
  -H "Authorization: Bearer $SERVER_KEY" \
  -H "Content-Type: application/json" \
  -d '{"context":{"targetingKey":"user-1"}}'
```

```json
{"key":"new-checkout","value":true,"reason":"SPLIT","variant":"rule-1"}
```

A request for all flags answers `{"flags":[...]}`, sorted by key, with the same objects.

```sh
curl -i -X POST "$BULLSHIP_URL/ofrep/v1/evaluate/flags" \
  -H "X-API-Key: $SERVER_KEY" \
  -H "Content-Type: application/json" \
  -d '{"context":{"targetingKey":"user-1"}}'
```

## OFREP reasons and variants

| Flag result | `reason` | `variant` |
|---|---|---|
| The flag is off | `DISABLED` | `default` |
| No rule matched | `STATIC` | `default` |
| A rule without rollout and variants matched | `TARGETING_MATCH` | `rule-N` |
| A rule with a rollout matched | `SPLIT` | `rule-N` |
| A rule with variants matched | `SPLIT` | `rule-N-variant-M` |

`N` and `M` start at 0. When the value of a flag is `null`, the answer has no `value`, so the application uses its own default.

## OFREP errors

| Status | Body | When |
|---|---|---|
| 400 | `errorCode` `PARSE_ERROR` | The body is not a JSON object, or is over 1 MiB |
| 400 | `errorCode` `INVALID_CONTEXT` | `context` is missing or not an object |
| 401 | `errorDetails` | Missing or invalid key |
| 403 | `errorDetails` | Not a server or client key |
| 404 | `errorCode` `FLAG_NOT_FOUND` | Unknown flag, or a flag of a project that the key cannot read |

Each error body is JSON with `errorDetails`. The single-flag route also returns `key` on 400 and 404.

## OFREP ETag

The answer for all flags has an `ETag`, a hash of the body. Send it back in `If-None-Match`. When nothing changed for this context, the server answers 304 with no body. A provider can poll this way.

## OFREP and CORS

For a browser application, add its origin to `BULLSHIP_CORS_ORIGINS`. On these routes the preflight also allows `If-None-Match` and `X-API-Key`, and the response exposes `ETag`. See [CORS](../reference/api.md#cors).

## What OFREP does not do

- There is no stream. A provider sees a change when it asks again.
- OFREP requests record no [experiment](../guides/experiments.md) exposures.
- Evaluations count in [insights](../guides/insights.md), also when the answer is 304.
