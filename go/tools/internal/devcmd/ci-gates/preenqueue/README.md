# preenqueue

`preenqueue` is the Go implementation of the read-only, fail-closed
`pre-enqueue-check` gate (invoked via `ci-gates pre-enqueue-check`).

See [doc.go](doc.go) for the eight-arm contract and exit-code semantics.

## Usage

```bash
cd go/tools && go run ./internal/devcmd/ci-gates pre-enqueue-check \
  [--repo-root ../..] \
  [--dispositioned <context>=<issue-or-reason>]... \
  <pr-number> <expected-head-sha>
```

Environment variables:

- `GH_TOKEN`: GitHub CLI authentication.
- `ESHU_REVIEWD_AUTHORS`: comma-separated trusted GitHub logins for `reviewd`
  verdict markers (default: `reviewd[bot],eshu-reviewd[bot]`).
- `PRE_ENQUEUE_REPO`: `owner/name` override (default: `gh repo view`).
- `PRE_ENQUEUE_REMOTE`: git remote to fetch from (default: `origin`).
- `PRE_ENQUEUE_CI_GATES`: optional external `ci-gates` command override; when
  unset, contexts are loaded directly via `internal/cigates` from the registry.
- `PRE_ENQUEUE_REGISTRY`: registry path override (default:
  `<repo>/specs/ci-gates.v1.yaml`).
- `PRE_ENQUEUE_CHECK_SHAPE`: `check-shape.sh` path override.
- `GH`, `GIT`: command overrides for integration testing.

## Ownership boundary

This package owns CLI argument parsing, read-only Git/GitHub/check-shape
adapters, and the eight pre-merge verification arms. It never writes to GitHub
or mutates local branches, indexes, or working trees. It cites
`docs/internal/gates/registry.md` as the human reference for gate registry
outputs and loads live required contexts from `internal/cigates`.

## Tests

```bash
cd go/tools && go test -race -count=1 ./internal/devcmd/ci-gates/preenqueue/...
```
