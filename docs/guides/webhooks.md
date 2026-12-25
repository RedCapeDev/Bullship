---
title: Webhooks
description: How to send Bullship audit events to other systems, with filters, payload, signature check, retries, Slack format and limits.
---

# Webhooks

A webhook sends [audit events](audit.md) to an HTTP or HTTPS URL, as JSON or as a Slack message. Only a caller with the `admin` root role, or an admin key without a service account, can read or change webhooks.

A webhook is not a [signal endpoint](signals.md). A signal endpoint receives requests, a webhook sends them.

## Set up a webhook

In the web UI, use the Webhooks page. Over the API:

```sh
curl -X PUT "$BULLSHIP_URL/api/webhooks/audit-feed" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"url":"http://localhost:9000/bullship","events":["state.updated","flag.deleted"],"projects":["default"]}'
```

The first answer holds `secret`, which starts with `bs_whsec_`. It is shown only once. `POST /api/webhooks/{key}/rotate`, or "Rotate" on the Webhooks page, replaces it and returns the new secret once. The old secret stops working at once. Deliveries that the receiver refuses until it has the new secret are [tried again](#delivery-and-retries). The webhook keeps its filters and its position, and its failure state is cleared. The URL is treated as a secret too: the API returns only its host.

| Field | Default | Meaning |
|---|---|---|
| `url` | required for a new webhook; later, keeps the stored URL when left out | `http` or `https`, at most 2000 bytes, without user name or password |
| `format` | `json` | `json` or `slack` |
| `events` | `[]`, all | Event types to send |
| `projects` | `[]`, all | Projects to send, at most 100 |
| `enabled` | `true` for a new webhook; later, keeps the value | |

A `PUT` on an existing webhook replaces `format`, `events` and `projects`. It also clears the failure state.

A new webhook sends only events that happen after it was created.

![Editing a webhook with its project and event types](../assets/screenshots/webhook.png)

## Webhook filters

An event is sent when it passes both filters. `GET /api/webhook-events` lists the types that `events` accepts: the [audit event types](audit.md#event-types) without `webhook.*`. With `projects` set, events that belong to no project are not sent. This includes user, API key, pipeline and `action.run` events.

## Send a test event

```sh
curl -X POST "$BULLSHIP_URL/api/webhooks/audit-feed/test" -H "Authorization: Bearer $TOKEN"
```

The server sends one event of type `webhook.test` with `id` 0, also when the webhook is disabled. The answer is `{"ok":true}`, or `{"ok":false,"error":"..."}`.

## Payload

```json
{"webhook":"audit-feed","events":[
  {"id":42,"at":"2026-12-24T20:00:00.000Z","type":"state.updated","project":"default","env":"production","flag":"new-checkout","target":"default/production/new-checkout",
   "actor":{"type":"api_key","id":"env-token","name":"BULLSHIP_ADMIN_TOKEN"},
   "before":{"enabled":false,"default":false,"rules":[],"version":0},
   "data":{"enabled":true,"default":false,"rules":[],"version":1}}
]}
```

The fields have the meaning of the [audit event fields](audit.md#audit-event-fields).

### What is never sent

- IP addresses and user agents.
- An actor id, actor name or target that contains `@`, so e-mail addresses there are sent empty.
- `before` and `data` of any type outside flag, state, environment, project, segment, change request, release template, release and experiment events, except for the two types below. So pipeline definitions and params are never sent. The pipeline events `release.promoted` and `flag.set_by_pipeline` do carry `data`, such as the environment and the run id.
- `webhook.*` events.

Two more types carry `data`, so that a receiver can tell a failure:

| Type | `data` |
|---|---|
| `action.run` | `status` (`ok` or `failed`), `set`, `signal` and `results`. Each result names the project, environment and flag, and the error |
| `run.finished` | `status` of the [pipeline](pipelines.md) run |

`before` and `data` hold stored objects, including targeting values and descriptions. Those can contain user data.

## Check the signature

Every request has these headers, also in Slack format.

| Header | Value |
|---|---|
| `X-Bullship-Timestamp` | Unix time in seconds when the request was made |
| `X-Bullship-Signature` | `sha256=` and the hex HMAC-SHA256 of the timestamp, a dot and the body |
| `X-Bullship-Delivery` | Random id, new for each request |
| `User-Agent` | `Bullship-Webhooks` |

The key of the HMAC is the whole secret, with the `bs_whsec_` prefix. Verify the signature over the raw body, before you parse it.

```python
import hashlib
import hmac
import os
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = os.environ["WEBHOOK_SECRET"].encode()


class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        signed = self.headers["X-Bullship-Timestamp"].encode() + b"." + body
        want = "sha256=" + hmac.new(SECRET, signed, hashlib.sha256).hexdigest()
        ok = hmac.compare_digest(want, self.headers.get("X-Bullship-Signature", ""))
        if ok:
            print(body.decode(), flush=True)
        self.send_response(204 if ok else 401)
        self.end_headers()


HTTPServer(("127.0.0.1", 9000), Receiver).serve_forever()
```

To limit replays, also refuse a timestamp that is more than a few minutes old.

## Delivery and retries

- Delivery is at least once and in the order of the event ids. A restart or a change of the webhook can send events again, so skip the `id`s that you already handled.
- A request holds at most 50 events. Their `before` and `data` add up to at most 1 MiB, except when one event alone is larger.
- A webhook has one request in flight. At most 4 webhooks are sent at the same time.
- A request has 10 seconds. A 2xx answer is success. Redirects are not followed, so a 3xx answer is a failure.
- A failed request is sent again after 5 seconds. The wait doubles up to 15 minutes, with a little random extra. A `Retry-After` header can make it longer, up to 15 minutes.
- A webhook that has failed for 24 hours, at least 4 times in a row, is disabled. The [audit log](audit.md) records `webhook.disabled`.
- When you enable it again, it continues where it stopped.
- A webhook that is more than 10,000 events behind skips the oldest ones and counts them in `skipped`.
- Events that the [audit retention](audit.md#retention) removed are not sent.

The webhook object shows `last_delivery_at`, `last_error`, `failing_since`, `next_attempt_at` and `skipped`.

## Slack format

Set `format` to `slack` and use an incoming webhook URL of Slack. The body is `{"text": "..."}` with one line for each event: time in UTC, type, target, `status` for `action.run` and `run.finished`, and actor name. A line is cut at 200 characters. A message has at most 20 lines and then says how many events more there were. Slack messages hold no `before` or `data`.

## Addresses that a webhook can reach

The server refuses link-local addresses (which include `169.254.169.254`), unspecified and multicast addresses, `fd00:ec2::254` and `100.100.100.200`. Loopback and private addresses are allowed. With `HTTPS_PROXY` or `HTTP_PROXY` set, the server checks its own lookup of the host name, but the proxy resolves the name again. See [network rules](../operations/security.md#network-rules).

## Webhook API

| Method and path | Purpose |
|---|---|
| `GET /api/webhooks` | List webhooks |
| `GET /api/webhook-events` | List event types for `events` |
| `PUT /api/webhooks/{key}` | Create or change a webhook |
| `POST /api/webhooks/{key}/rotate` | Replace the signing secret |
| `DELETE /api/webhooks/{key}` | Delete a webhook |
| `POST /api/webhooks/{key}/test` | Send a test event |

There can be at most 20 webhooks. A key matches `^[a-z0-9._-]{1,64}$`. An invalid field returns 400, the 21st webhook 409 and an unknown key 404. The database holds URLs and secrets in readable form, see [backup and restore](../operations/backup-restore.md#what-to-keep-safe).
