# reducer

Layer 0 reducer root contracts: work-source/sink interfaces (`WorkSource`, `BatchWorkSource`, `BatchWorkSink`), `BatchAckSupersededError`, ECS binding declaration census (`ECSBindingCensusCap`, `ECSBindingDeclaration`, `ECSBindingCensusResult`, `ECSBindingDeclarationCensus`), workload replay outcome & dead-letter checker (`WorkloadMaterializationReplayOutcome`, `WorkloadMaterializationDeadLetterChecker`), repo-dependency projection gate & intent reader (`RepoDependencyAcceptanceUnitGateKey`, `RepoDependencyProjectionIntentReader`, `RepoDependencyReadinessFencePayloadKey`, `RepoDependencyReadinessRepoIDPayloadKey`), repository scope resolver (`RepoScopeIdentity`, `DeploymentRepoScopeResolver`), `AWSResourceRetractedNodesSignal`, and readiness/shutdown failure-class constants. `go/internal/reducer` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
