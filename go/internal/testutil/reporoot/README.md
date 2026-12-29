# testutil/reporoot

Resolves the eshu repository checkout root for tests in the parent `go/`
module without `runtime.Caller` depth escapes.

## Responsibilities

- Provides `EnvVar`, `Root`, `MustRoot`, and `Join` for parent-module tests
  that read repository-level fixtures (`specs/`, `testdata/`, `deploy/`, etc.).
- Resolves the checkout root strictly from `ESHU_REPO_ROOT` (validated as a
  checkout root) or by walking up from `os.Getwd()` until a directory holds
  `go/go.mod`, `go/tools/go.mod`, and either a `specs/` directory or a `.git`
  entry. Never falls back to `runtime.Caller`.

## Dependencies

- Standard library only (`fmt`, `os`, `path/filepath`, `testing`).
- Kept in lockstep with `go/tools/internal/reporoot` via
  `go/tools/internal/reporoot/parity_test.go`.

## Telemetry and Operations

- Test-only filesystem helper; emits no metrics, spans, or logs.

## Proof

```sh
cd go && go test -count=1 ./internal/testutil/reporoot/...
cd go/tools && go test -count=1 ./internal/reporoot/...
```
