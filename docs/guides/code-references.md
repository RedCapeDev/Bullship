---
title: Code references
description: How to find where your code names each flag with bullship refs, upload the result from CI and read it in the UI and the API.
---

# Code references

`bullship refs` finds the places where your code names a flag. It reads the flag keys from the server, searches a directory and uploads paths and line numbers. It never uploads source text. The detail view of a flag and the [stale flag list](insights.md#stale-flags) show the places.

## Run a scan

The command and its flags are in the [command line reference](../reference/cli.md#bullship-refs).

```sh
export BULLSHIP_API_KEY="$SERVICE_ACCOUNT_KEY"
bullship refs --repo web-app --dir . --url "$BULLSHIP_URL" --branch main --commit "$(git rev-parse HEAD)"
```

In GitHub Actions, run the image on each push to `main`. Replace `VERSION` with your server version.

```yaml
- uses: actions/checkout@v4
- run: |
    docker run --rm -e BULLSHIP_API_KEY -v "$PWD:/src:ro" ghcr.io/redcapedev/bullship:VERSION \
      refs --repo web-app --dir /src --url https://flags.example.com \
      --branch "$GITHUB_REF_NAME" --commit "$GITHUB_SHA"
  env:
    BULLSHIP_API_KEY: ${{ secrets.BULLSHIP_API_KEY }}
```

## Permissions of the key

Use a [service account](access-control.md#service-accounts) key or an admin key.

- The key needs `flag.update` in every project whose flags it can see. Otherwise the upload gets 403 and nothing is stored. A service account with the `editor` role covers `open` projects. It also sees every `protected` project, so give it a project role in each of them, and in each `private` project that it should scan.
- A scan replaces the references of the repository only for flags that the key can change. References of other flags stay.

## What a scan finds

- A key counts only as a whole word. The characters next to it are not letters, digits, `_`, `-` or `.`.
- A key that your code builds from parts is not found.
- A line with the same key twice counts once.
- The scan skips symbolic links, the directories `.git`, `node_modules`, `vendor` and `dist`, binary files, files over 1 MiB and paths that the server would refuse.

## Read code references

In the UI, the detail view of a flag lists repository, branch, commit, scan time and each `path:line`. The Insights page shows the number of places of each stale flag.

```sh
curl "$BULLSHIP_URL/api/flags/new-checkout/code-references" -H "Authorization: Bearer $TOKEN"
```

```json
{"flag":"new-checkout","covered":true,"places":1,"repos":[{"repo":"web-app","branch":"main","commit":"3f9c2e1","scanned_at":"2026-12-24T20:00:00Z","places":[{"path":"src/checkout.ts","line":2}]}]}
```

`covered` says that a scan searched for this flag. A covered flag with 0 places is not named in the scanned code.

```sh
curl "$BULLSHIP_URL/api/code-references" -H "Authorization: Bearer $TOKEN"
```

```json
[{"repo":"web-app","branch":"main","commit":"3f9c2e1","scanned_at":"2026-12-24T20:00:00Z","places":1}]
```

Remove a repository that you no longer scan:

```sh
curl -X DELETE "$BULLSHIP_URL/api/code-references/web-app" -H "Authorization: Bearer $TOKEN"
```

The call removes the references of the flags that the caller can change, and the repository when none are left.

![Detail view of the flag new-checkout with two places in the repository web-app](../assets/screenshots/code-references.png)

## Code references API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/code-references` | Signed in user or admin key | List repositories, with places of visible flags |
| `GET /api/flags/{key}/code-references` | See the project | Places of one flag |
| `PUT /api/code-references/{repo}` | `flag.update` | Upload a scan |
| `DELETE /api/code-references/{repo}` | `flag.update` | Remove a repository |

The body of the `PUT` is `{"branch","commit","flags":{"key":[{"path","line"}]}}`. A flag with an empty list was searched and not found. The answer is `{"repo","flags","places","skipped"}`, where `skipped` counts keys that the caller cannot see.

## Code references limits

| Limit | Value |
|---|---|
| Places per flag | 100 |
| Places per upload | 20,000 |
| Flags per upload | 20,000 |
| Repositories | 100 |
| Upload body | 8 MiB |
| Path | 500 bytes, relative, without `..` |
| Repository name | `^[a-z0-9._-]{1,64}$`, not `.` or `..` |
| Branch and commit | 200 bytes each |

The [audit log](audit.md) records `code_references.put` and `code_references.deleted`. Deleting a flag deletes its references.
