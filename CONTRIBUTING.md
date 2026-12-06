# Contributing

Thank you for helping. Bug reports, fixes and documentation are welcome. For a
new feature, open an issue first, so that we can agree on it before you write
code: Bullship stays small on purpose.

## Sign off your commits

Bullship uses the [Developer Certificate of Origin](https://developercertificate.org/)
(DCO). It says that you wrote the change, or have the right to submit it, under
the project's licence (Apache-2.0).

Sign off each commit with `-s`. It adds a `Signed-off-by:` line with the name
and email in your git configuration:

```bash
git commit -s -m "fix: keep the stream open after a heartbeat"
```

A check on each pull request fails when a commit has no sign-off. To fix the
commits of a branch:

```bash
git rebase --signoff main
```

## Repository layout

| Path | What is in it |
|---|---|
| `cmd/bullship/` | The command: `main()` and the operator subcommands. |
| `internal/config/` | The `BULLSHIP_*` settings. |
| `internal/database/` | The SQLite file: lock, migrations, backup and restore. |
| `internal/store/` | The flag data in memory, and the broker that wakes the streams. |
| `internal/auth/` | The admin token and the API keys. |
| `internal/server/` | The HTTP routes, streams, probes and metrics. |
| `eval/` | The evaluation engine. The server and the Go SDK use it. |
| `sdk/go/`, `sdk/js/` | The SDKs. |
| `web/` | The admin UI (Svelte). `web/embed.go` puts the built UI into the binary. |
| `charts/bullship/` | The Helm chart. |
| `hack/` | Scripts for CI. |

The packages in `internal/` import in one direction: `server` uses `auth`,
`store`, `database` and `config`; `auth` uses `store` and `config`; the others
use none of them.

## Build and test

You need Go (the version in `go.mod`), Node 26, Docker and Helm. The chart
checks also need [kubeconform](https://github.com/yannh/kubeconform), and the
end-to-end test needs [kind](https://kind.sigs.k8s.io).

| Command | What it does |
|---|---|
| `make build` | Builds the UI and the binary `./bullship`. |
| `make test` | `go vet` and the Go tests with the race detector. |
| `cd web && npm ci && npm run check` | Type-checks the UI. |
| `cd sdk/js && npm ci && npm test` | Tests the TypeScript SDK. |
| `make chart` | Lints the chart and checks the rendered objects. |
| `make chart-e2e` | Installs the chart on a throwaway kind cluster and runs the checks in `hack/chart-e2e.sh`. |
| `make run` | Runs the image locally on http://localhost:8080. |

CI runs all of them on each pull request, except `make build` and `make run`.

## Pull requests

- One change per pull request, with a test that fails without it.
- Use [Conventional Commits](https://www.conventionalcommits.org/) for the
  title: `feat:`, `fix:`, `docs:`, `chore:`.
- No new Go dependency without an issue that agrees on it first. The server uses
  the standard library and SQLite only.
- Run `gofmt` on Go code.

## Security problems

Do not open an issue. See [SECURITY.md](SECURITY.md).
