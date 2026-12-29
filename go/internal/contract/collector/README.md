# collector

Layer 0 collector commit-state ports (`CommitExecutor`, `GenerationStateWriter`), commit-disposition context box (`CommitDisposition`, `CommitRefusal`, `MarkCommitRefused`, `MarkCommitUnchangedSkip`, `MarkCommitFreshnessSkip`, `MarkCommitFinalizedReplay`), and generation dead-letter DTOs and ports (`GenerationDeadLetter*`). `go/internal/collector` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library and `go/internal/scope`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
