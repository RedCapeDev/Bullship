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
git rebase --signoff develop
```

## Repository layout

| Path | What is in it |
|---|---|
| `cmd/bullship/` | The command: `main()` and the operator subcommands. |
| `internal/` | The server packages, listed in [Architecture](docs/architecture/index.md#packages-of-the-go-server). |
| `eval/` | The evaluation engine. The server and the Go SDK use it. |
| `sdk/` | The SDKs. |
| `e2e/` | Browser tests of the admin UI against the real binary (Playwright). |
| `web/` | The admin UI (Svelte). `web/embed.go` puts the built UI into the binary. |
| `charts/bullship/` | The Helm chart. |
| `docs/` | The documentation. Start at [docs/index.md](docs/index.md). |
| `hack/` | Scripts for CI. |

## Build and test

You need Go (the version in `go.mod`), Node 26, Docker and Helm. The chart
checks also need [kubeconform](https://github.com/yannh/kubeconform), and the
end-to-end test needs [kind](https://kind.sigs.k8s.io).

| Command | What it does |
|---|---|
| `make build` | Builds the UI and the binary `./bullship`. |
| `make test` | `go vet` and the Go tests with the race detector. |
| `cd web && npm ci && npm run check && npm test` | Type-checks the UI and runs its unit tests. |
| `make ui-test` | Builds the binary and tests the UI in Chromium. |
| `cd sdk/js && npm ci && npm test` | Tests the TypeScript SDK. |
| `BULLSHIP_CONTRACT_SDKS=all go test ./sdk/contract` | Runs the same behaviour tests against each SDK. Needs the toolchains of all SDKs; name one, such as `python`, to run only that. |
| `make chart` | Lints the chart and checks the rendered objects. |
| `make chart-e2e` | Installs the chart on a throwaway kind cluster and runs the checks in `hack/chart-e2e.sh`. |
| `make run` | Runs the image locally on http://localhost:8080. |

CI runs all of them on each pull request, except `make build` and `make run`.

## Pull requests

- Branch from `develop` and open the pull request against `develop`.
- One change per pull request, with a test that fails without it.
- Use [Conventional Commits](https://www.conventionalcommits.org/) for the
  title: `feat:`, `fix:`, `docs:`, `chore:`.
- No new Go dependency without an issue that agrees on it first. The server uses
  the standard library and SQLite only.
- Run `gofmt` on Go code.

## Releases

A merge to `main` publishes the version in `charts/bullship/Chart.yaml` when it
has no tag yet and all checks pass. A merge with an unchanged version publishes
nothing.

1. In a pull request to `develop`, set the new version in `Chart.yaml`
   (`version` and `appVersion`), the SDK packages and the install commands in the
   docs. Add a `## X.Y.Z` section to `CHANGELOG.md`: it becomes the text of the
   release.
2. Open a pull request from `develop` to `main` and merge it with a merge commit.
3. If a check or the publishing fails, run the failed jobs of the `release`
   workflow again, or merge a fix.

The SDK packages are not published to registries.

## Security problems

Do not open an issue. See [SECURITY.md](SECURITY.md).
