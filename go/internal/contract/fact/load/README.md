# go/internal/contract/fact/load

Dependency-neutral fact-loading interfaces, scope-generation pair keys,
fact-kind filter constants, and workload candidate signal-key tables shared
between `go/internal/storage/postgres` and `go/internal/reducer/factload`.

## Exports

- `FactKindContentEntity`, `FactKindFile`, `FactKindParsedFile`,
  `FactKindRepository`, `FactKindCodeownersOwnership`, `FactKindSubmodulePin`.
- `ScopeGenerationPair`, `FactLoader[E any]`,
  `ScopeGenerationFactKindLoader[E any]`, `WorkloadCandidateProbe`.
- `WorkloadCandidateSignalKeys`, `WorkloadCandidateArrayBucketKeys`,
  `WorkloadCandidatePresenceKeys`, `WorkloadCandidateTokenKeys`.
