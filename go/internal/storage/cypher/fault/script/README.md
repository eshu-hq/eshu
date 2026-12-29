# storage/cypher/fault/script

Versioned, fail-closed schema and codec for Layer 4 deterministic
fault-injection scripts.

## Responsibilities

- Defines `Script`, `FaultOp`, `Trigger`, `Target`, `CurrentVersion`, the six
  `Kind*` fault-kind constants, and the two `Lane*` retry-lane constants.
- Provides `Parse`, `Load`, and `Script.Validate` to reject unknown JSON
  fields, trailing JSON tokens, unsupported schema versions, non-ordinal
  triggers (`after_duration`, `at_timestamp`, `random_seed`), and cross-kind
  trigger fields.

## Dependencies

- Standard library only (zero internal or external imports).
- Consumed directly by `go/internal/storage/cypher/fault/executor`,
  `go/internal/app/reducer/ifa`, and `go/internal/replay/faultreplay` (which
  re-exports the vocabulary via type aliases and thin forwarders).

## Telemetry and Operations

- Pure data model and validation codec; emits no metrics, spans, or logs.

## Proof

```sh
cd go && go test -count=1 ./internal/storage/cypher/fault/script/...
```
