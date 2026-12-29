# telemetrycov

`telemetrycov` is the pure-Go implementation of the `telemetry-coverage` CI gate
(invoked via `ci-gates telemetry-coverage`).

See [doc.go](doc.go) for the package contract and invariants.

## Usage

```bash
cd go/tools && go run ./internal/devcmd/ci-gates telemetry-coverage --repo-root ../.. [--base <ref>]
```

Environment variables honored (CLI flags take precedence):

- `ESHU_TELEMETRY_COVERAGE_REPO_ROOT`: repository root override.
- `ESHU_TELEMETRY_COVERAGE_BASE`: explicit git base revision for new-stage detection.
- `GITHUB_EVENT_NAME` / `GITHUB_BASE_REF`: CI pull-request merge-ref first-parent
  and base-branch fetch handling (preserving complete checkout depth).

## Ownership boundary

This package owns static verification of the X1 telemetry coverage contract
(`docs/internal/observability/telemetry-coverage*.md`) against OTEL instrument
registrations (`go/internal/telemetry/instruments.go` and sibling Go metric
registrations) and git diffs for newly added pipeline stage files. It does not
emit runtime metrics, mutate repository files, or manage CI workflows.

## Tests

```bash
cd go/tools && go test -race -count=1 ./internal/devcmd/ci-gates/telemetrycov/...
```
