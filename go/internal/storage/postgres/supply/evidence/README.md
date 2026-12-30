# internal/storage/postgres/supply/evidence

Supply-chain impact evidence reads and fills: the authorized-evidence
loader, advisory-group projection enqueue, holder evidence reads, scoped
finding-package lists, manifest dependency generation reads, the
owner-scope and key-presence backfills, the stable-key fill pause probe,
the dead-letter observer, and the finding-fact write stop.

The fanout store delegates its holder reads here over
`pgshared.FanOutHandles` / `pgshared.ScopeIDReader`. This package does
not import the postgres root package, the fanout package, or any upward
layer. The authorized loader's fact store and snapshot seams are injected
by the postgres root wiring.

## Exported Surface

- `AuthorizedSupplyChainImpactEvidenceLoader` — the protected impact
  loader: disengaged static load, snapshot-engaged authorized load, and
  the Unix-socket peer-credential gate.
- `AdvisoryGroupProjectionEnqueuer` / `NewAdvisoryGroupProjectionEnqueuer`
  — admits advisory-group projection intents into the reducer queue.
- `FindPackageHolderCandidates`, `FindSBOMProductHolderCandidates`,
  `FindRepositoryFindingHolders`, `FindInFlightNonMarkerScopes`,
  `ReadManifestDependencyGeneration`, `RecordManifestTriggerCompleted` —
  holder and manifest reads the fanout store delegates to.
- `ListScopedSupplyChainImpactFindingPackages`,
  `HasOutOfStampActiveSupplyChainImpactRows`,
  `HasLinkedOutOfStampActiveSupplyChainImpactRows` — scoped evidence seed
  lists over a repeatable-read snapshot.
- `SupplyChainImpactOwnerScopeFill`, `SupplyChainImpactKeyPresenceFillExpr`
  — the owner-scope attribution backfill and its SQL expression.
- `StableKeyFillProbe`, `StableKeyFillLimits` — the fill pause probe
  (replica lag, index progress, WAL budget, statement timeout).
- `SupplyChainImpactActiveDeadLetters` — dead letters by failure class
  for the queue observer surface.
- `SupplyChainImpactFactWriteStopWatch`, `ClassifyFactWriteStopped`,
  `ClassifyGoEvidenceLockTimeout` — the finding-fact write stop and its
  error classification.

## Invariants

- Holder reads use the bounded read-only transaction and statement timeout
  from pgshared; a timeout fails the pass instead of answering partially.
- The owner-scope fill advances its marker cursor inside the chunk
  transaction under the pair's advisory lock and completes only after a
  disagreement-free verification sweep.
- Driver errors are wrapped with the failing step (`%w`) so retry and
  dead-letter classification downstream still sees them.

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/supply/evidence
```
