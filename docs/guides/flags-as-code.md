---
title: Flags as code
description: How to keep the flags of a project in a JSON file in Git, review the differences and apply them from CI.
---

# Flags as code

A flag file holds the flags and segments of one project. `bullship export` prints it, `bullship diff` compares it with the server and `bullship apply` writes the differences. The commands and their exit codes are in the [command line reference](../reference/cli.md#bullship-export-diff-and-apply).

## Start with an existing project

```sh
export BULLSHIP_API_KEY="$SERVICE_ACCOUNT_KEY"
bullship export --url "$BULLSHIP_URL" --project shop > shop.json
bullship diff --url "$BULLSHIP_URL" --file shop.json
```

The second command prints `no differences`. Commit the file, change it in a branch and read the differences before you apply them:

```text
change flag new-checkout in staging
  - {"default":false,"enabled":false,"rules":[]}
  + {"default":false,"enabled":true,"rules":[]}
```

```sh
bullship apply --url "$BULLSHIP_URL" --file shop.json
```

## File format

```json
{
  "format": 1,
  "project": "shop",
  "segments": {
    "beta": {
      "name": "Beta",
      "description": "",
      "conditions": [{"attr": "plan", "op": "eq", "value": "beta"}]
    }
  },
  "flags": {
    "new-checkout": {
      "description": "New checkout page",
      "owner": "Team Checkout",
      "purpose": "release",
      "remove_by": "2027-01-31",
      "environments": {
        "production": {
          "enabled": true,
          "default": false,
          "rules": [{"conditions": [], "segments": ["beta"], "value": true}]
        }
      }
    }
  }
}
```

- Conditions, rules and values are the same as in [flag evaluation](../reference/evaluation.md).
- `enabled` and `default` are required in each environment. Without `rules` the flag has no rules.
- An unknown field, a key that appears twice and a new or changed [condition that can never match](../reference/evaluation.md#validation-on-save) are errors. Nothing is written then. A file from a newer `bullship export` can hold a field that an older command does not know.
- The file replaces descriptions and names too. A description that you leave out becomes empty.
- `owner`, `purpose` and `remove_by` are optional. One that you leave out stays as it is on the server, and `""` clears it. The values are the same as in the [API](flags.md#create-or-update-a-flag).
- A rule can name a global segment, but the file cannot define one. The server must already have it.
- The project and the environments must exist. The file does not hold roles, keys or approval settings.

## What apply does

`apply` reads the server, prints the differences and writes segments, flags and flag states in this order. It stops at the first error. What was written before stays, and the next run continues with the rest.

- **Nothing is deleted.** `diff` and `apply` name the segments, flags and environments of the project that are not in the file, and leave them as they are. Delete a flag in the UI or the API.
- **A flag or segment of another project is an error.** `apply` does not move objects. The server checks this again at each write, so use a server of the same version as the command or newer.
- **A state that changes while `apply` runs is not overwritten.** The server answers 412. Run `diff` again. Descriptions and segments have no such check, so the file wins.
- **A flag with an unfinished [release plan](release-templates.md)** is refused before anything is written. Finish or stop the plan first.
- **A flag with a running [experiment](experiments.md)** can be refused by the server. The error names the experiment.

## Environments that need approval

When an environment requires [change requests](change-requests.md), `apply` opens one request in review with all changes for that environment and exits with code 3. More than 100 changes, or more than 900 KiB, become several requests. After approval, someone applies the request as usual.

A second run with the same file does not open a second request while the first one is open. When an open request holds a different change for the same flag, or uses a segment whose conditions the file changes, `apply` stops and prints the number of that request. Apply or cancel it first.

The conditions of a segment that a protected environment uses cannot change. `apply` stops before it writes anything. Create a new segment and switch the flag to it.

## Run it in CI

In GitHub Actions, show the differences in a pull request and apply after the merge. Replace `VERSION` with your server version.

```yaml
- uses: actions/checkout@v4
- run: |
    docker run --rm -e BULLSHIP_API_KEY -v "$PWD:/src:ro" ghcr.io/redcapedev/bullship:VERSION \
      apply --url https://flags.example.com --file /src/shop.json || [ $? -eq 3 ]
  env:
    BULLSHIP_API_KEY: ${{ secrets.BULLSHIP_API_KEY }}
```

Two runs at the same time can open two requests for the same change. Give the job a `concurrency` group.

The last part accepts exit code 3, so a change that waits for approval does not fail the job. Use `diff` instead of `apply` in the pull request.

## Permissions of the key

Use a [service account](access-control.md#service-accounts) key. `export` and `diff` need a key that can see the project. `apply` needs these permissions in the project, each only when the file changes such an object:

| Change | Permission |
|---|---|
| Segment | `segment.manage` |
| New flag | `flag.create` |
| Flag description, owner, purpose or removal date | `flag.update` |
| Flag state or change request | `state.write` in the environment |
