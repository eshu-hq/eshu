# scope

Layer 0 cross-scope completion edges (`CompletionEdge`, `CompletionEdges`), producer collector-kind map (`CollectorKindForProducerDomain`), producer readiness contracts (`ProducerNotReadyFailureClass`, `ValueFlowInputsNotReadyFailureClass`, `ProducerNotReadyError`, `ProducerReadiness`, `ProducerReadinessByDomain`), readiness-wait ledger contracts (`ReadinessWait`, `ReadinessWaitLedger`, `ReadinessWaitMaxKeys`, `CommittedInGeneration`), and completion lease/result DTOs (`CompletionLease`, `CompletionResult`). `go/internal/reducer/crossscope` and `go/internal/reducer` alias them; storage imports them here.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
