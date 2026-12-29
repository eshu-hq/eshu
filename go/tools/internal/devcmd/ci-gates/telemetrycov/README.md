# telemetrycov

`telemetrycov` is the pure-Go implementation of the `telemetry-coverage` CI gate
(invoked via `ci-gates telemetry-coverage`).

See [doc.go](doc.go) for the package contract and invariants.

## Usage

```bash
cd go/tools && go run ./internal/devcmd/ci-gates telemetry-coverage --repo-root ../.. [--base <ref>]
cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --check
cd go/tools && go run ./internal/devcmd/ci-gates telemetry-registry --repo-root ../.. --write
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
registrations), deterministic export and drift-checking of the machine-readable
metric registry (`specs/telemetry-registry.v1.json`, covering all registered
`eshu_dp_*` and `eshu_runtime_*` metric names), and git diffs for newly added
pipeline stage files. It does not emit runtime metrics or manage CI workflows;
only `telemetry-registry --write` writes the generated registry file.

## Tests

```bash
cd go/tools && go test -race -count=1 ./internal/devcmd/ci-gates/telemetrycov/...
```
