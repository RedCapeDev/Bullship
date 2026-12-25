---
title: Access control
description: "Users, sign-in, sessions, OIDC, service accounts, API keys, roles, groups and project access in Bullship."
---

# Access control

## Kinds of callers

| Caller | Credential | What limits it |
|---|---|---|
| User | Session cookie | Root role and project roles |
| Service account | Admin key that belongs to the service account | Root role and project roles |
| Admin key without a service account, and the admin token | Bearer token | Nothing. It can do everything a management route allows |
| Server key | Bearer token | One environment and a list of projects. SDK routes only |
| Client key | Bearer token, or `?key=` on stream routes | One environment and a list of projects. Evaluate, flag stream and [OFREP](../sdks/openfeature.md) routes only |
| Signal endpoint | Endpoint token | One signal endpoint. See [signals](signals.md) |

A "management caller" in these docs is a user or a caller with an admin key.

Some lists need no permission: every management caller can read users, service accounts, roles, groups, settings and environments.

## Authentication order

Bullship authenticates a request in this order.

1. `Authorization: Bearer <token>`. When this header is present, Bullship ignores the cookie.
2. If there is no Bearer header and the path ends in `/stream`, the `key` query parameter.
3. If there is no token from step 1 or 2, the `bullship_session` cookie.
4. Otherwise the request gets 401 `unauthorized: missing token`.

[OFREP routes](../sdks/openfeature.md#ofrep-authentication) also accept the key in `X-API-Key`.

A token is compared with the admin token first, then with the hashes of the API keys. `?key=` accepts only client keys, because a URL appears in proxy logs. Any other token in `?key=` gets 401.

## Admin token

The admin token comes from `BULLSHIP_ADMIN_TOKEN_FILE` or `BULLSHIP_ADMIN_TOKEN`. It needs 16 characters or more. The server does not generate it and does not log it. Generate one:

```bash
openssl rand -hex 32
```

The server does not start when no admin token is set and the database has no active admin key. See [configuration](../reference/configuration.md).

## First admin user

A new database has no users. There are two ways to create the first admin user.

**From the environment.** Set `BULLSHIP_ADMIN_EMAIL` and `BULLSHIP_ADMIN_PASSWORD` (both or neither). When the database has no users at start, the server creates an admin user with the name `Administrator`.

**With the setup token.** When the database has no users and those variables are not set, the server logs a one-time setup token at each start (message `first-admin setup URL`, field `setup_token`). Anyone who can read the log then can create the first admin.

```bash
curl -X POST "$BULLSHIP_URL/api/auth/setup" \
  -H "X-Bullship-Setup-Token: $SETUP_TOKEN" \
  -d '{"email":"admin@example.com","name":"Admin","password":"correct horse"}'
```

```json
{"id":1,"email":"admin@example.com","name":"Admin","root_role":"admin","disabled":false,"created_at":"2026-12-24T19:27:37.658Z"}
```

Setup returns 401 `unauthorized: setup unavailable` when the token is wrong or a user already exists. Send a password: a user without one cannot sign in with a password.

## Password sign-in and sessions

```bash
curl -c cookies.txt -X POST "$BULLSHIP_URL/api/auth/login" \
  -d '{"email":"admin@example.com","password":"correct horse"}'
```

The response is the user object and a session cookie. A wrong email, a wrong password, a disabled user and a user without a password all get 401 `unauthorized: invalid email or password`.

After 10 attempts for one email from one client address within 15 minutes, further attempts get 429 with a `Retry-After` header until the 15 minutes end, also with the right password. A successful sign-in resets the count, and so does a server restart. IPv6 addresses count per /64 network. More than 4 sign-ins at the same time from one address also get 429. The limit covers password sign-in and [changing your own password](#change-your-own-password), which share one count. Set [`BULLSHIP_TRUSTED_PROXIES`](../reference/configuration.md), or all users share the address of the proxy and one of them can block an email for the others.

| Session property | Value |
|---|---|
| Cookie name | `bullship_session` |
| Lifetime | 12 hours from sign-in. Requests do not extend it |
| Attributes | `HttpOnly`, `SameSite=Lax`, `Path=/`. `Secure` when `X-Forwarded-Proto` is `https` |
| Storage | SQLite keeps a hash of the token. Sessions survive a restart |
| Ends early | Sign-out, a new password, or the user is disabled or deleted |

### Change your own password

In the UI, select your name below the menu. Over the API, with the session cookie:

```bash
curl -b cookies.txt -c cookies.txt -X POST "$BULLSHIP_URL/api/auth/password" \
  -d '{"current_password":"correct horse","new_password":"another horse"}'
```

All sessions of the user end, and the answer sets a cookie for a new one. A new password has 8 to 72 bytes. A wrong current password returns 403, counts as a sign-in attempt and is in the sign-in history. A user without a password gets 400, and a caller with a key gets 403.

### Show the caller

`GET /api/auth/me` returns the caller of any credential:

```json
{"id":"1","name":"Admin","type":"admin","root_role":"admin","projects":null,"at":"2026-12-24T19:27:37.794948069Z"}
```

`POST /api/auth/logout` ends the session and clears the cookie.

### Origin check for cookie requests

For a `POST`, `PUT`, `PATCH` or `DELETE` request with a session cookie, Bullship checks that the request comes from its own origin. It uses the `Sec-Fetch-Site` header. If the browser does not send it, the host in `Origin` must be equal to the `Host` header. Any other origin gets 403 `forbidden: cross-origin cookie request`. Requests with a Bearer token are not checked.

A proxy that ends TLS needs the settings in [signed-in users behind a TLS proxy](../operations/security.md#signed-in-users-behind-a-tls-proxy).

## OIDC sign-in

OIDC is on when all of these are set. See [configuration](../reference/configuration.md).

| Variable | Meaning |
|---|---|
| `BULLSHIP_OIDC_ISSUER` | Issuer URL, used for discovery |
| `BULLSHIP_OIDC_CLIENT_ID` | Client ID |
| `BULLSHIP_OIDC_CLIENT_SECRET` | Client secret |
| `BULLSHIP_OIDC_REDIRECT_URL` | Absolute URL of `/api/auth/oidc/callback` on Bullship |
| `BULLSHIP_OIDC_GROUPS_CLAIM` | ID token claim with group names. Default `groups` |

The sign-in page of the UI then shows "Sign in with single sign-on", which opens `$BULLSHIP_URL/api/auth/oidc/start`. Without OIDC settings the route returns 400 `invalid: OIDC is not configured`.

- Bullship uses the authorization code flow with PKCE (S256), `state` and `nonce`. The cookies that hold them live for 10 minutes.
- Bullship requests the scopes `openid`, `profile` and `email`.
- The ID token must have an `email` claim and `email_verified` set to `true`. Otherwise the callback returns 400.
- Bullship finds the user by email. A new user gets the root role in the `default_root_role` setting (default `viewer`) and no password.
- A disabled user gets 401.
- On success the callback sets the session cookie and redirects to `/`.

### Group synchronization

At each OIDC sign-in, Bullship updates the membership of every group that has a non-empty `oidc_claim_value`. The user is a member if the groups claim contains exactly that value, and is removed if it does not, also when the claim is missing. The claim can be a string or an array of strings, and must be in the ID token. Membership of groups without a claim value changes only through the API.

## API keys

| Type | Environment | Projects | Use |
|---|---|---|---|
| `admin` | None | All, or what the [service account](#service-accounts) can see | Management API and SDK routes |
| `server` | One, required | A list, default `["*"]` | Evaluate, stream, config, metrics, experiment events |
| `client` | One, required | A list, default `["*"]` | Evaluate, flag stream and OFREP. Public, safe for a browser |

| Token | Format |
|---|---|
| API key | `bs_admin_`, `bs_server_` or `bs_client_` and 26 characters from `a-z2-7` |
| Signal endpoint token | `bs_sig_` and 64 hexadecimal characters |
| Admin token and static keys | Your own value, 16 characters or more |

Bullship shows a key token once, in the create response, and stores only its SHA-256 hash. `prefix` in the key record is the type prefix and the first 4 characters.

A server or client key works only in its environment. A request for another environment gets 403. To tell people apart in the [audit log](audit.md), give each person their own admin key.

Static keys come from `BULLSHIP_KEYS`. They are server or client keys and cannot be revoked through the API. See [static API keys](../operations/static-api-keys.md).

```bash
curl -X POST "$BULLSHIP_URL/api/api-keys" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"checkout","type":"server","env":"production","projects":["default"]}'
```

```json
{"key":{"id":"9a38b98d41ad5b8f","name":"checkout","type":"server","env":"production","projects":["default"],"prefix":"bs_server_537b","created_at":"2026-12-24T19:27:38.107434109Z","last_used_at":null,"revoked_at":null,"static":false,"service_account_id":0},"token":"bs_server_537bgek5l5rgprrqvoj6u5luuq"}
```

Body fields:

| Field | Type | Required | Rule |
|---|---|---|---|
| `name` | string | yes | 1 to 100 characters |
| `type` | string | yes | `admin`, `server` or `client` |
| `env` | string | server and client | An existing environment. Must be empty for `admin` |
| `projects` | array of strings | no | Project keys or `*`. Default `["*"]`. Ignored for `admin` |

- `DELETE /api/api-keys/{id}` revokes a key and returns `{"ok":true}`. It returns 404 for an unknown id and 400 for a static key. A revocation ends all open streams, and clients reconnect.
- Deleting an environment revokes the keys bound to it.
- `last_used_at` is written to the database every 60 seconds.
- Only an admin can create a key of type `admin` or a key for the project `*`. Other callers with `apikey.manage` list projects that they can see. See [giving rights to others](#giving-rights-to-others).

## Service accounts

A service account is a non-human identity with a root role. It signs in with admin keys that belong to it, and it can be assigned project roles. [Signal action sets](signals.md) run as a service account. Use one for an [MCP client](mcp.md) or for [`bullship refs`](code-references.md).

In the UI, open **Service accounts**. The page creates and deletes accounts, and **Manage** changes the name, root role and project access and creates and revokes keys. To see and revoke keys you also need `apikey.manage`. To change project access you need `project.manage` on the project.

```bash
curl -X POST "$BULLSHIP_URL/api/service-accounts" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"alert-bot","root_role":"editor"}'
```

```json
{"id":1,"name":"alert-bot","root_role":"editor","created_at":"2026-12-24T19:27:37.848Z"}
```

`name` is 1 to 64 characters and unique without regard to case (409). `root_role` must be an existing root role.

```bash
curl -X POST "$BULLSHIP_URL/api/service-accounts/1/keys" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"alert-bot-key"}'
```

On the evaluate, config and stream routes, a service account gets only the flags of projects it can see, see [project visibility](#project-visibility). An account with the `admin` root role gets all flags. An open stream follows changes to project visibility and access. For applications, use a server key.

The response has the same shape as `POST /api/api-keys`.

`PUT /api/service-accounts/{id}` changes `name` or `root_role`, whichever you send, with the same rules as on create. Its keys stay valid and get the new role at once. A request with `root_role` ends all open streams, and clients reconnect.

Deleting a service account revokes its keys, removes its project assignments and ends all open streams. Clients with a valid key reconnect.

## Users

In the UI, open **Users**. The page creates and deletes users, and **Manage** changes the name, root role and password and disables or enables a user. Assign project roles on the **Projects** page.

```bash
curl -X POST "$BULLSHIP_URL/api/users" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"email":"dev@example.com","name":"Dev","password":"correct horse","root_role":"viewer"}'
```

| Field | Create | Update (`PUT /api/users/{id}`) | Rule |
|---|---|---|---|
| `email` | required | not changeable | Stored in lower case. Unique (409) |
| `name` | optional | optional | |
| `password` | optional | optional | 8 to 72 bytes. Without it, only OIDC sign-in works |
| `root_role` | required | optional | An existing root role |
| `disabled` | no | optional | Boolean |

An update changes only the fields you send. Disabling, demoting or deleting the last enabled admin returns 409. An unknown id returns 404. A new password and disabling a user end all sessions of that user. Deleting a user removes their sessions, group memberships and project assignments. Deleting a user, or sending `password`, `disabled` or `root_role`, ends all open streams. Clients with a valid key reconnect.

`GET /api/admin/login-history?limit=50` returns sign-in attempts, newest first. The default limit is 50. Each entry has `id`, `at`, `email`, `user_id`, `method` (`password` or `oidc`), `ok`, `reason`, `ip` and `user_agent`. Attempts that got 429 are not listed.

## Permissions and built-in roles

| Permission | Allows | Scope | `admin` | `editor` | `viewer` |
|---|---|---|---|---|---|
| `flag.create` | Create a flag, or move a flag into a project | project | yes | yes | no |
| `flag.update` | Change a flag definition | project | yes | yes | no |
| `flag.delete` | Delete a flag | project | yes | yes | no |
| `state.write` | Change flag state, create and apply change requests, control release plans and experiments | project, environment | yes | yes | no |
| `segment.manage` | Create, change and delete segments | project or global | yes | yes | no |
| `project.manage` | Create, change and delete projects, project access, change request settings | project | yes | no | no |
| `changerequest.approve` | Approve, reject and cancel change requests | project, environment | yes | no | no |
| `env.manage` | Create, rename and delete environments | global only | yes | no | no |
| `apikey.manage` | List, create and revoke API keys | global only | yes | no | no |
| `user.manage` | Users, service accounts, roles, groups, settings, sign-in history | global only | yes | no | no |
| `audit.read` | Read and export the [audit log](audit.md) | global only | yes | no | no |

Some routes need the `admin` root role itself, not a permission: release template writes, [query safeguards](release-templates.md#prometheus-query-safeguards), [webhooks](webhooks.md), [signal](signals.md) management, [pipelines](pipelines.md) and [monitoring](monitoring.md). An admin key without a service account also passes.

## Roles

A role is a root role or a project role. A user or service account has exactly one root role. Project roles are assigned per project. Built-in roles (`admin`, `editor`, `viewer`) cannot be changed or deleted (409).

```bash
curl -X PUT "$BULLSHIP_URL/api/roles/release-manager" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"Release manager","type":"project","grants":[{"perm":"state.write","envs":["production"]},{"perm":"changerequest.approve"}]}'
```

```json
{"key":"release-manager","name":"Release manager","type":"project","grants":[{"perm":"state.write","envs":["production"]},{"perm":"changerequest.approve"}]}
```

| Field | Type | Required | Rule |
|---|---|---|---|
| `name` | string | yes | Not empty |
| `type` | string | yes | `root` or `project` |
| `grants` | array | no | `{"perm": "...", "envs": ["..."]}` |

- A project role cannot grant `env.manage`, `apikey.manage`, `user.manage` or `audit.read` (400).
- Only `state.write` and `changerequest.approve` take `envs`. A grant with `envs` applies only to those environments. A grant without `envs` applies to all.
- Changing the type, or deleting a role, returns 409 while a user, service account or assignment uses it, or while it is the default root role.

## Giving rights to others

A caller can give only rights that the caller has in the same place: a root role on the whole server, a project role in that project, and an environment-scoped grant in those environments. This holds for users and service accounts. The admin token, an admin key without a service account and the `admin` root role have no limit.

| Action | What the caller needs besides the permission of the route |
|---|---|
| Create a user or service account, change a `root_role`, set `default_root_role` | Every grant of that root role. For `admin`, the `admin` root role |
| Set a password, enable a disabled user, create a key for a service account | Every right of that account: its root role, its project roles, and those of its groups |
| Create or change a role | Every grant that the change adds. For a role in use, also in each project where it is assigned |
| Add a member to a group, or set its `oidc_claim_value` | Every project role of the group |
| Add an assignment to a project | Every grant of the assigned role in that project |
| Change a `protected` or `private` project to `open` | In that project, every project grant of each root role except `admin` |
| Move a flag to another project | `flag.delete` and `state.write` for every environment in the old project |
| Create a flag again in another project after it was deleted | `state.write` for every environment in the project it was deleted from, if that project still exists |
| Create an API key | See [API keys](#api-keys) |

Otherwise the request returns 403, and nothing changes.

The rules for flags exist because the members of the new project can change and delete the flag. An environment-scoped `state.write` is not enough, because roles in the new project can cover other environments.

Taking rights away needs only the permission of the route: disable or delete a user, delete a service account, revoke a key, remove a grant, a member or an assignment. Existing accounts, keys, roles and assignments keep their rights.

## Groups

A group is a set of users that you can assign a project role. `PUT /api/groups/{key}` creates or replaces a group, including its member list.

```bash
curl -X PUT "$BULLSHIP_URL/api/groups/engineering" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"Engineering","oidc_claim_value":"eng","members":[2]}'
```

`name` is required. `members` holds user ids; an unknown id returns 400. Deleting a group removes its project assignments.

## Project visibility

| Visibility | Who sees the project | Where write permissions come from |
|---|---|---|
| `open` (default) | All management callers | Root role and project roles |
| `protected` | All management callers | The `admin` root role, or project roles |
| `private` | Admins and members | The `admin` root role, or project roles |

- A member is a user, service account or group member with any role assigned on the project.
- In `protected` and `private` projects, the grants of other root roles, including `editor`, do not apply.
- A private project that you cannot see returns 404, not 403. Lists leave it out.
- Admin keys without a service account see every project.
- Server and client keys are limited by their `projects` list, not by visibility.
- Set visibility with `PUT /api/projects/{project}`. See [flags](flags.md).

## Project access

`PUT /api/projects/{project}/access` replaces all assignments of a project. It needs `project.manage` on the project.

```bash
curl -X PUT "$BULLSHIP_URL/api/projects/payments/access" \
  -H "Authorization: Bearer $TOKEN" \
  -d '[{"principal_type":"group","principal_id":"engineering","role":"release-manager"}]'
```

```json
[{"project":"payments","principal_type":"group","principal_id":"engineering","role":"release-manager"}]
```

| Field | Type | Required | Rule |
|---|---|---|---|
| `principal_type` | string | yes | `user`, `group` or `service_account` |
| `principal_id` | string | yes | User or service account id as a string, or group key |
| `role` | string | yes | A project role |

An unknown principal, a root role or a duplicate returns 400. An unknown project returns 404.

![Access of the project payments with a role for the engineering group](../assets/screenshots/project-access.png)

## HTTP API

"Management" means any management caller, without a specific permission.

| Method and path | Permission | Purpose |
|---|---|---|
| `POST /api/auth/setup` | Setup token | Create the first admin user |
| `POST /api/auth/login` | None | Sign in with email and password |
| `POST /api/auth/logout` | None | End the session |
| `POST /api/auth/password` | A signed-in user | Change your own password |
| `GET /api/auth/me` | Any credential | Show the caller |
| `GET /api/auth/methods` | None | Show if OIDC sign-in is on: `{"oidc":true}` |
| `GET /api/auth/oidc/start` | None | Start OIDC sign-in |
| `GET /api/auth/oidc/callback` | None | Finish OIDC sign-in |
| `GET /api/users` | Management | List users |
| `POST /api/users` | `user.manage` | Create a user |
| `PUT /api/users/{id}` | `user.manage` | Update a user |
| `DELETE /api/users/{id}` | `user.manage` | Delete a user |
| `GET /api/admin/login-history` | `user.manage` | Sign-in attempts |
| `GET /api/service-accounts` | Management | List service accounts |
| `POST /api/service-accounts` | `user.manage` | Create a service account |
| `PUT /api/service-accounts/{id}` | `user.manage` | Update a service account |
| `DELETE /api/service-accounts/{id}` | `user.manage` | Delete a service account |
| `POST /api/service-accounts/{id}/keys` | `user.manage` | Create a key for a service account |
| `GET /api/api-keys` | `apikey.manage` | List keys, including revoked and static keys |
| `POST /api/api-keys` | `apikey.manage` | Create a key |
| `DELETE /api/api-keys/{id}` | `apikey.manage` | Revoke a key |
| `GET /api/roles` | Management | List roles |
| `PUT /api/roles/{key}` | `user.manage` | Create or replace a role |
| `DELETE /api/roles/{key}` | `user.manage` | Delete a role |
| `GET /api/groups` | Management | List groups |
| `PUT /api/groups/{key}` | `user.manage` | Create or replace a group |
| `DELETE /api/groups/{key}` | `user.manage` | Delete a group |
| `GET /api/projects/{project}/access` | Management, project visible | List assignments |
| `PUT /api/projects/{project}/access` | `project.manage` | Replace assignments |
| `GET /api/settings` | Management | Read runtime settings |
| `PUT /api/settings/{key}` | `user.manage` | Change a setting |

`GET /api/settings` returns the three settings. The `PUT` body is the bare JSON value, and the response repeats it.

| Setting | Default | Allowed | Page |
|---|---|---|---|
| `default_root_role` | `"viewer"` | An existing root role | OIDC sign-in, above |
| `audit_retention_days` | `365` | 0 to 36500 | [Audit](audit.md) |
| `stale_after_days` | `30` | 1 to 400 | [Insights](insights.md) |

```bash
curl -X PUT "$BULLSHIP_URL/api/settings/default_root_role" \
  -H "Authorization: Bearer $TOKEN" -d '"viewer"'
```

An unknown setting returns 404.
