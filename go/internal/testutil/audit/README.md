# testutil/audit

## Purpose

Pure-Go precision/recall edge scorer shared by `internal/accuracygate` and
`internal/correlation/parity` tests without depending on `internal/parser`. See
`doc.go` for the godoc contract.

## Ownership boundary

Test helpers only, no production behavior. Depends only on the Go standard
library. No production file may import this package.

## Exported surface

- `Edge`, `Graph` — expected and observed edge collections with deterministic
  `Edge.Key()`.
- `Score`, `TypeAccuracy`, `AccuracyResult` — per-type and overall
  precision/recall breakdown with `WrongTarget`, `Missing`, and `Extra` edge
  lists, `Summary()`, and `MeetsThreshold(minPrecision, minRecall)`.
- `ScoreAccuracy(golden, observed)` — computes precision, recall, and
  deterministic mismatch lists.

## Telemetry

None. Test helpers emit no signals.
