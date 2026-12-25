---
title: Command line
description: The subcommands of the bullship binary, their arguments, exit codes and the environment variables they read.
---

# Command line

The `bullship` binary is the server and its operator commands. In the container image the binary is `/bullship`. The image has no shell.

```text
bullship [version | healthcheck [url] | backup <file | -> | restore <file | -> | refs <options> | export <options> | diff <options> | apply <options>]
```

| Command | What it does | Reads | Exit code |
|---|---|---|---|
| `bullship` | Runs the server until `SIGTERM` or interrupt. | all [configuration](configuration.md) variables | 0 after a clean shutdown, 1 on an error |
| `bullship version` | Prints the build version. | nothing | 0 |
| `bullship healthcheck [url]` | Sends `GET` to `/readyz` or to `url`. | `BULLSHIP_ADDR` when no URL is given | 0 on status 200, else 1 |
| `bullship backup <file \| ->` | Writes a copy of the database to a file or stdout. | `BULLSHIP_DB` | 0, 1 on failure, 2 on wrong arguments |
| `bullship restore <file \| ->` | Checks a backup and stages it for the next server start. | `BULLSHIP_DB` | 0, 1 on failure, 2 on wrong arguments |
| `bullship refs` | Searches code for flag keys and uploads [code references](../guides/code-references.md). | `BULLSHIP_API_KEY` | 0, 1 on failure, 2 on wrong arguments |
| `bullship export` | Prints the flags and segments of a project as a [flag file](../guides/flags-as-code.md). | `BULLSHIP_API_KEY` | 0, 1 on failure, 2 on wrong arguments |
| `bullship diff` | Compares a flag file with the server and changes nothing. | `BULLSHIP_API_KEY` | 0 without differences, 1 on failure, 2 on wrong arguments, 3 with differences |
| `bullship apply` | Writes the differences to the server. | `BULLSHIP_API_KEY` | 0 when the server matches the file, 1 on failure, 2 on wrong arguments, 3 when a change request waits for approval |

An unknown command prints the usage line and exits with code 2.

## bullship healthcheck

`bullship healthcheck` waits at most 3 seconds. Without an argument it builds the URL from `BULLSHIP_ADDR` (default `:8080`) and uses `127.0.0.1` when the address has no host. The image and the chart test use this command.

```bash
kubectl exec bullship-0 -c bullship -- /bullship healthcheck
```

## bullship backup and bullship restore

Both commands work while the server runs. `-` means stdout for `backup` and stdin for `restore`. A restore takes effect when the server starts again. The full procedures are in [backup and restore](../operations/backup-restore.md).

```bash
kubectl exec bullship-0 -c bullship -- /bullship backup - > bullship.db
kubectl exec -i bullship-0 -c bullship -- /bullship restore - < bullship.db
```

## bullship refs

```text
bullship refs --repo <name> --url <server> [--dir <path>] [--branch <name>] [--commit <id>] [--dry-run]
```

| Flag | Default | Meaning |
|---|---|---|
| `--repo` | required | Name under which the server stores the scan |
| `--url` | required | Server URL, `http` or `https`, without user, query or fragment |
| `--dir` | `.` | Directory to search |
| `--branch` | empty | Branch name to show |
| `--commit` | empty | Commit id to show |
| `--dry-run` | off | Prints the upload as JSON and sends nothing |

The API key comes from `BULLSHIP_API_KEY`. `--dry-run` also needs it, because the command reads the flag keys from the server. A redirect to another origin is refused. A summary goes to stderr. When the limits leave places out, the summary says so.

## bullship export, diff and apply

```text
bullship export --url <server> --project <key>
bullship diff --url <server> --file <path | ->
bullship apply --url <server> --file <path | ->
```

| Flag | Default | Meaning |
|---|---|---|
| `--url` | required | Server URL, `http` or `https`, without user, query or fragment |
| `--project` | required for `export` | Project to print |
| `--file` | required for `diff` and `apply` | Flag file, `-` for stdin |

The API key comes from `BULLSHIP_API_KEY`. A redirect to another origin is refused. The result goes to stdout. Errors and the list of objects that the file does not name go to stderr.

## bullship version

The version is the value stamped at build time. Without a stamp it is the Go module version, or `(devel)`.
