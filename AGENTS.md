# AGENTS.md

Bullship is a self-hosted feature flag server: one Go binary with an embedded Svelte UI and one SQLite file, plus eight SDKs and a Helm chart. It stays small on purpose.

These rules apply to every coding agent and win over older text in `docs/` and over general advice in skills. Setup and the directory map are in [CONTRIBUTING.md](CONTRIBUTING.md). The documentation starts at [docs/index.md](docs/index.md), and [docs/llms.txt](docs/llms.txt) lists every page: read the pages your change touches.

## Commands

Run from the repository root.

| Task | Command |
|---|---|
| One Go test | `go test -race -count=1 -run TestPutState ./internal/store` |
| All Go checks (several minutes) | `make test` |
| Format Go | `gofmt -w <files>` |
| UI types and unit tests | `(cd web && npm ci && npm run check && npm test)` |
| UI build | `(cd web && npm run build)` |
| TypeScript SDK | `(cd sdk/js && npm ci && npm test && npm run build)` |
| SDK contract, for each SDK you touch | `BULLSHIP_CONTRACT_SDKS=python go test -count=1 ./sdk/contract` |
| Other SDKs | the `sdk-languages` job in `.github/workflows/ci.yml` |
| Helm chart | `make chart` |

Run the narrowest test while you work and the full set for the areas you touched before you finish. CI does not run `npm test` in `web/`, so run it yourself.

## Rules that must not break

- **Evaluation never touches the disk.** The evaluate and stream paths read memory only. `eval/` stays pure: no I/O, no clock, no imports from `internal/`.
- **There is one SQLite connection.** A query made while `rows` is open, or outside `tx` while a transaction is open, blocks forever. Read all rows, close them, then query again. Inside a transaction use only `tx`.
- **Commit first, then memory.** Write the change and its audit event in one transaction. Update the maps and publish to the broker only after the commit.
- **Migrations are append-only.** Never edit or reorder a step in `internal/database/migrate.go` that is on `develop` or `main`. Add the next one.
- **Flag state changes go through `Store`**, never through direct SQL in a handler. Set the change request bypass only in trusted internal code, never from request data.
- **Every management route checks permission on the server.** Lists, counts, exports and streams must hide private projects too. Test it as the weakest principal that should fail.
- **Secrets are stored as hashes** and never appear in logs, URLs, audit events or error messages.
- **SDKs outlive releases.** Do not rename or remove a wire field, change a status code or move rollout buckets without the maintainer's decision. An outage keeps the last values.
- **No new dependency** in Go, the UI or an SDK without the maintainer's agreement. There is no ORM, no `client-go` and no router, by decision.

## Code

- Write no comments. Use names, types and small functions to explain the code, and put the reason for a decision in the commit message or `docs/architecture/decisions.md`. Only directives such as `//go:embed` and the version tag after a pinned action SHA are allowed.
- Leave existing comments alone unless your change makes them wrong. Then delete them.
- Older code uses `ponytail:` comments for known limits. Do not add new ones. Record the limit in `docs/architecture/limits.md`.
- Go: use the standard library. Wrap the sentinel errors of `internal/store/errors.go` with `%w` and let `reply` choose the status. Pass `ctx` first. Every goroutine needs an owner and a way to stop.
- Svelte: use runes, `web/src/api.ts` for requests, the CSS variables in `web/src/app.css` for colours, and `web/src/motion.ts` for transitions. Handle loading, empty and error states. Every control works with the keyboard and has a label.

## No slop

Slop is output that looks finished but costs the reader more than it cost to write. Delete it before review.

**Scope**
- Make the smallest change that solves the problem. No drive-by refactors, renames or reformatting. Report other problems instead of fixing them here.
- Search for an existing helper before you write one. Extend the file that owns the topic instead of adding a new one.
- No abstraction with one caller, no option nobody asked for, no "for future use" parameter, no compatibility layer for unreleased code.
- Delete what your change makes unused. Leave no commented-out code, debug output or `v2` copy beside the original.

**Honesty**
- Read the code before you change it. Check that a function, flag or field exists in the installed version before you use it.
- Fix the cause. Do not swallow an error, add a sleep or retry, cast to `any`, silence a check, or special-case a test input.
- Validate at the boundary, then trust the types. No checks for states that cannot happen and no fallback that hides a failure.
- Never say that something works unless you ran it. Name what failed and what you skipped. Do not call a failure pre-existing until you have seen it on a clean `develop`.
- After two failed attempts at the same approach, stop and rethink the cause.

**Tests**
- A bug fix starts with a test that fails without it. A test that cannot fail is worse than none.
- Test behaviour through the public path: HTTP tests use `newTestApp` and `do` from `internal/server/helpers_test.go`. Extend a table or a nearby test before you add a new one.
- Do not mock the database or assert that a mock was called. Never delete, skip or loosen a test to get green.

**Writing** (docs, UI text, commits, pull requests)
- Use plain, short sentences in English. No em dashes, no emojis.
- State facts the reader can use. No "robust", "seamless", "comprehensive" or "powerful", no introduction that repeats the title, no closing summary.
- Describe the system as it is now. Do not mention the prompt, the conversation or discarded attempts.
- Do not create summary, plan or report files that nobody asked for. Never commit plans, design specs or status files.
- Pages in `docs/` are plain Markdown with `title` and `description` front matter and relative `.md` links. No raw HTML, Mermaid or admonition syntax. Each fact has one page. A new page needs a line in `docs/index.md` and `docs/llms.txt`.

## Commits and pull requests

- Branch from `develop` and open the pull request against `develop`. A merge to `main` publishes a release, see [CONTRIBUTING.md](CONTRIBUTING.md#releases).
- Commit with the git identity of the person you work for, signed off with `git commit -s`. CI rejects commits without a sign-off. Add no AI co-author and no session link to a commit message.
- Use Conventional Commits: `feat(signals): add endpoint tokens`. One logical change per commit and per pull request.
- In the description say what changes for the user, why, and what a reviewer should look at first. List only the checks you ran.
- Update the docs in the same change: the page in `docs/guides/` or `docs/sdks/` for behaviour, `docs/reference/api.md` for a route, `docs/reference/configuration.md` for a setting, `docs/operations/` for backup or upgrade, `docs/architecture/` for schema, decisions and limits.
- Never commit secrets, `.admin-token`, databases or `web/dist` output. Never force-push a branch that someone else uses.

## Before you finish

1. Read the full diff as a reviewer who has not seen the task. Remove every line you cannot justify.
2. Check empty, large, concurrent and failing input, and access by a principal without permission.
3. Run the checks for the areas you touched.
4. Report what changed, what you ran and what is still open.

When a mistake repeats, prefer a test or a CI check over a new line here. Keep this file short.
