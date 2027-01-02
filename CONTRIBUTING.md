# Contributing to Eshu

Contributions are welcome. Small, well-scoped pull requests are preferred over
broad refactors.

Please read the [Code of Conduct](CODE_OF_CONDUCT.md) before participating.

## Guidelines

- Keep pull requests focused on a single problem or feature.
- Match the existing Go-first runtime architecture and package boundaries.
- Add or update tests when behavior changes.
- Keep handwritten source files under the repo line limit.
- Call out follow-up work separately instead of bundling unrelated cleanup.
- Keep normal-path runtime ownership in Go (Python remains only in offline fixtures and tooling).

### Issue-first and failing-repro bar

- **Bugs:** include a regression test that fails before the fix and passes after
  it. A pull request that only describes the failure is not enough.
- **Non-trivial features:** open an issue first so scope, ownership, and the
  verification bar are settled before a large patch lands.
- Search existing issues and pull requests before opening a new one.

## Where to contribute

Core pull requests belong in this repository when they fix or extend Eshu
itself. New collectors, correlation rule packs, IaC or language parsers, and
Tier-3 reducers should start outside a core pull request:

| You want to add | Start here instead of a core PR |
| --- | --- |
| A new collector | Copy [`templates/collector/`](templates/collector/) into a standalone `eshu-collector-<source>` repository. See [Community Extension Authoring](docs/public/extend/community-extension-authoring.md). |
| A correlation rule pack | Write a `correlation-pack/v1` document. Shipped first-party packs live under `go/internal/correlation/rules/packs/` (deployable-unit correlation) and `go/internal/correlation/pack/bundled/` (manifest-registered materialization packs). Authoring guidance is in [Community Extension Authoring](docs/public/extend/community-extension-authoring.md) and [Correlation Pack Authoring](docs/public/guides/correlation-pack-authoring.md). |
| An IaC or language parser | Contribute in [`eshu-hq/eshu-parser`](https://github.com/eshu-hq/eshu-parser). |
| A Tier-3 reducer | Copy [`templates/reducer/`](templates/reducer/) into a standalone repository. See [Reducer Plugin Authoring](docs/public/guides/reducer-plugin-authoring.md). Reducer package installs are not shipped yet, so a plugin that needs core grants or runtime wiring starts with an issue. |
| Discover or publish a community collector | See [Component Package Manager](docs/public/reference/component-package-manager.md) and [Community Extension Authoring](docs/public/extend/community-extension-authoring.md) (`eshu-registry` holds the discovery-only community extension index; a listing never grants runtime trust). |

If you are unsure which boundary applies, open an issue and describe the
source, the facts you want to emit, and who would consume them.

## Development Setup

1. Fork the repository.
2. Confirm your Go toolchain matches `go/go.mod` and install the repo git hooks
   (this needs [`pre-commit`](https://pre-commit.com/)):

```bash
go version
./scripts/dev/bootstrap-hooks.sh
```

`bootstrap-hooks.sh` runs `pre-commit install` for the commit, pre-push, and
commit-msg hook types. Those default hooks are the ones every contributor
runs. They need no API keys or maintainer tooling.

3. Create a branch for your work:

```bash
git checkout -b feature/my-change
```

## Running Checks

Before opening a pull request, run the Go checks for the packages you touched:

```bash
cd go
go test ./cmd/bootstrap-data-plane ./cmd/bootstrap-index ./cmd/collector-component-extension ./cmd/derived-planner ./cmd/eshu-admin ./cmd/ingester ./cmd/reducer -count=1
go test ./internal/collector/... ./internal/runtime ./internal/reducer ./internal/projector -count=1
go test ./internal/relationships/... ./internal/storage/postgres -count=1
golangci-lint run ./...
git diff --check
```

`eshu-admin status` renders the local status report, so `go/cmd/` no longer has
a separate status binary to test.

Two `make` targets wrap the repository's standard gates:

| Command | When to run it | What it does |
| --- | --- | --- |
| `make verify` | After your final edit, including small doc or comment changes | Formats, vets, and tests the Go packages you changed |
| `make pre-push` | Once per PR, before the push that opens it | Runs the fast local floor: lint, build, vet, test, and exactness checks on changed packages |

CI runs the blocking gates either way, so a local pass saves a round trip but
does not replace them.

### Git hooks

The default hooks installed by `pre-commit install` (or
`./scripts/dev/bootstrap-hooks.sh`) cover whitespace, YAML, file size, the
AI-attribution and private-identifier checks, and the changed-package Go
checks. Do not bypass them with `--no-verify`; fix the cause instead.

Three hooks are for maintainers and agent workflows, so they sit in the opt-in
`manual` stage and do not run on a normal commit or push:

| Hook ID | What it checks | Needs |
| --- | --- | --- |
| `naming-glue-gate` | New Go directory names that glue two full words together | A model API key |
| `agent-doc-refs` | That paths and Go test names cited in `AGENTS.md` files still resolve | Nothing extra |
| `go-dir-gate` | Go directory-size and sibling-package naming rules | Nothing extra |

Run one on demand with:

```bash
pre-commit run --hook-stage manual naming-glue-gate
pre-commit run --hook-stage manual agent-doc-refs --all-files
pre-commit run --hook-stage manual go-dir-gate --all-files
```

`review-attest-pre-push` stays on the `pre-push` stage because it classifies
pushes by process ancestry: human terminal pushes pass automatically without
any API key, trailer, or receipt, while agent-harness pushes require a matching
review receipt. CI enforces `agent-doc-refs` (`ci.yml`,
`Agent hygiene gate`), `go-dir-gate` (`ci.yml`, `dirgate`), and the
`review-attest-pre-push` hermetic self-test mirror
(`ci.yml`, `Verify ci-gate registry test mirror`); `naming-glue-gate` is local/manual-only, and
per-push receipt enforcement is local-only. See
[pre-commit hooks](docs/internal/testing/pre-commit-hooks.md) for the full hook
list.

See [DEVELOPING.md](DEVELOPING.md#testing-strategy-and-common-gates) for the full test strategy and layer breakdown.

## Where Tooling Lives

Three places hold repository tooling. Pick by what the tool is:

| Path | What it is | Put a new tool here when |
| --- | --- | --- |
| `tools/` | Four standalone Go modules, each with its own `go.mod`: `codemod` (AST rewrite runner), `go-mutate` (mutation enumerator), and the `golangci-lint-eshu` and `golangci-lint-filelength` lint plugins | It is a self-contained developer utility or lint plugin that does not need Eshu's own packages |
| `go/tools/` | One nested Go module (`github.com/eshu-hq/eshu/go/tools`) with the CI gates, generators, verifiers, and test mocks under `cmd/`, plus `internal/` packages. See [go/tools/README.md](go/tools/README.md) | It is a gate, generator, or verifier written in Go, which is where new gates belong |
| `scripts/` | Shell and Python wrappers: installers, hooks, Compose and image helpers, and operator proof runners. See [scripts/README.md](scripts/README.md) | It is a thin wrapper or orchestration step that cannot reasonably be Go |

Runtime binaries live in `go/cmd/` and never import `go/tools/`.

## Documentation Changes

Follow the [documentation style guide](docs/public/contributing.md#documentation-style-guide)
when adding or revising public pages. Choose the page type before writing, check
commands and configuration names against their source, and run the focused docs
checks listed in the guide.

## Submitting Changes

1. Make the smallest change that solves the problem.
2. Run the checks above locally.
3. Commit with a clear message.
4. Open a pull request against `main`. Use a conventional title of the form
   `type(scope): summary` (`feat`, `fix`, `docs`, `style`, `refactor`, `perf`,
   `test`, `build`, `ci`, `chore`, or `revert`; scopes accept letters, digits,
   `.`, `_`, `/`, `-`, and comma-separated scopes). Fill in the pull request
   template, including the linked issue and the verification commands you ran.

## Maintainer

Eshu is maintained by Allen Sanabria. GitHub:
[@linuxdynasty](https://github.com/linuxdynasty)
