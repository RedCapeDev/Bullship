---
title: MCP server
description: How to connect Claude Code and other MCP clients to Bullship, with the tools, permissions and protocol versions of /mcp.
---

# MCP server

Bullship is a Model Context Protocol (MCP) server at `/mcp`, with the Streamable HTTP transport. An agent can list, read, create, change and delete flags, explain a value, create change requests and read stale flags, code references and experiment results.

## Connect Claude Code

Make a [service account](access-control.md#service-accounts) and a key for it. Its role decides what the agent can do. A `viewer` can only read.

```sh
curl -X POST "$BULLSHIP_URL/api/service-accounts" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"agent","root_role":"viewer"}'
```

Use the `id` from the answer and keep the `token` of the second answer.

```sh
curl -X POST "$BULLSHIP_URL/api/service-accounts/1/keys" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"agent-key"}'
```

```sh
claude mcp add --transport http bullship https://flags.example.com/mcp \
  --header "Authorization: Bearer $BULLSHIP_API_KEY"
```

## MCP authentication

`/mcp` takes a Bearer token only: the admin token, an admin key or a service account key. A server key, a client key and a signed-in user get 403. A request without a key gets 401. A request with an `Origin` header of another site gets 403.

## MCP tools

| Tool | Arguments | What the key needs |
|---|---|---|
| `list_flags` | `project`, `search` (both optional) | See the project |
| `get_flag` | `key` | See the project |
| `create_flag` | `key`, `description`, `project`, `owner`, `purpose`, `remove_by` | `flag.create` |
| `set_flag_state` | `env`, `key`, `enabled`, `default`, `rules` | `state.write` |
| `delete_flag` | `key` | `flag.delete` |
| `explain_flag` | `env`, `key`, `context` | See the project |
| `list_stale_flags` | none | Any admin key |
| `get_code_references` | `key` | See the project |
| `list_environments` | none | Any admin key |
| `create_change_request` | `project`, `env`, `title`, `changes`, `state` | `state.write` |
| `list_experiments` | none | Any admin key, visible projects only |
| `get_experiment_results` | `key` | See the project |

- `set_flag_state` replaces the whole [flag state](flags.md#replace-a-flag-state). A rule that the call leaves out is removed.
- `create_change_request` makes a `draft` unless `state` is `in_review`. No tool submits, approves or applies a request.
- `explain_flag` is the [explain call](../reference/evaluation.md#explain-a-value) and does not count as an evaluation.
- A result is at most 256 KiB. A larger one is an error that says how to narrow the request.

## MCP permissions

Each tool is a request to the HTTP API with the caller's key. So roles, project visibility, [change requests](change-requests.md), [experiment locks](experiments.md#locks-on-a-running-experiment), limits and the [audit log](audit.md) work as in the UI. In a protected environment `set_flag_state` fails, and the agent has to create a change request. See [access control](access-control.md#permissions-and-built-in-roles).

Flag names, descriptions and values that a tool returns are text that users wrote. Review what an agent does with a key that can change flags.

## MCP protocol versions

| Version | How a client uses it |
|---|---|
| `2026-07-28` | Stateless. Each request carries its version and capabilities in `_meta` and the headers `MCP-Protocol-Version` and `Mcp-Method`, and for `tools/call` `Mcp-Name`. `server/discover` lists the server |
| `2025-11-25`, `2025-06-18` | `initialize` first, then `ping`, `tools/list` and `tools/call` with the `MCP-Protocol-Version` header. A client that asks for another version gets `2025-11-25` |

The server keeps no session and sends no event stream. It accepts one JSON-RPC message for each `POST`, at most 1 MiB, and no batches. Other methods than `POST` get 405.

A plain request looks like this:

```sh
curl -X POST "$BULLSHIP_URL/mcp" \
  -H "Authorization: Bearer $BULLSHIP_API_KEY" \
  -H "Content-Type: application/json" \
  -H "MCP-Protocol-Version: 2025-11-25" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_environments"}}'
```

```json
{"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"[{\"key\":\"production\",\"name\":\"production\"}]","type":"text"}],"isError":false}}
```

In the [server log](../operations/observability.md#logs), the request behind each tool call has `via=mcp`.
