# Contributing to Eshu

Contributions are welcome. Small, well-scoped pull requests are preferred over
broad refactors.

## Guidelines

- Keep pull requests focused on a single problem or feature.
- Match the existing Go-first runtime architecture and package boundaries.
- Add or update tests when behavior changes.
- Keep handwritten source files under the repo line limit.
- Call out follow-up work separately instead of bundling unrelated cleanup.
- Keep normal-path runtime ownership in Go (Python remains only in offline fixtures and tooling).

## Development Setup

1. Fork the repository.
2. Confirm your Go toolchain matches `go/go.mod` and install the repo git hooks:

```bash
go version
./scripts/dev/bootstrap-hooks.sh
```

3. Create a branch for your work:

```bash
git checkout -b feature/my-change
```

## Running Checks

Before opening a pull request:

```bash
cd go
go test ./cmd/admin-status ./cmd/bootstrap-data-plane ./cmd/bootstrap-index ./cmd/collector-component-extension ./cmd/derived-planner ./cmd/eshu-admin ./cmd/ingester ./cmd/reducer -count=1
go test ./internal/collector/... ./internal/runtime ./internal/reducer ./internal/projector -count=1
go test ./internal/relationships/... ./internal/storage/postgres -count=1
golangci-lint run ./...
git diff --check
```

See [DEVELOPING.md](DEVELOPING.md#testing-strategy-and-common-gates) for the full test strategy and layer breakdown.

## Documentation Changes

Follow the [documentation style guide](docs/public/contributing.md#documentation-style-guide)
when adding or revising public pages. Choose the page type before writing, check
commands and configuration names against their source, and run the focused docs
checks listed in the guide.

## Submitting Changes

1. Make the smallest change that solves the problem.
2. Run the checks above locally.
3. Commit with a clear message.
4. Open a pull request against `main`.

## Maintainer

Eshu is maintained by Allen Sanabria. GitHub:
[@linuxdynasty](https://github.com/linuxdynasty)
