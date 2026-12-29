# testutil/deltaunion

Pure standard-library delta-base union expectation assembly and per-repository
comparison helpers shared between parent-module Postgres live proofs
(`go/internal/storage/postgres/delta_union*_live_test.go`) and
`go/tools/internal/goldengate`.

## Responsibilities

- Assembles per-scope ACTIVE expectations (`AssembleExpectations`) by
  overlaying active delta layers (single delta or multi-link chain) over the
  superseded base full generation.
- Compares expected file and entity counts against observed graph state
  (`CompareRepo`), classifying each scope as `complete`, `mismatch`, or
  `skipped`.

## Dependencies

- Standard library only (`fmt`, `sort`, `strings`).

## Telemetry and Operations

- Pure test and gate math helper; emits no metrics, spans, or logs.

## Proof

```sh
cd go && go test -count=1 ./internal/testutil/deltaunion/...
```
