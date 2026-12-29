# Supply-chain impact snapshots

`impact` declares the envelope-bearing snapshot views shared by the
Postgres storage layer (producer) and the supply-chain reducer
(consumer).

## Why a separate package

The views carry `facts.Envelope` slices, which Layer 0
(`go/internal/contract/**`) must not name, and the reducer packages that
used to own them sit above storage in the layering gate. Declaring the
structs in a leaf both sides already import keeps one definition with no
new layering edge: storage constructs, the reducer names, neither imports
the other.

The reducer keeps its historic spellings as type aliases, so handler,
evidence, and fan-out code is unchanged.

## Exported surface

- `StaticImpactLoad`, `StaticImpactExpansion` — one static expansion run
  over an authority-filtered snapshot
- `AuthorizedScanTargetEvidence`, `AuthorizedImpactLoad` — the authorized
  target snapshot and the assembled impact load
- `ManifestDependencyView`, `ManifestDependencyGeneration`,
  `ManifestDependencyReader` — one marker pass's generation views
- `FileFoldAdder`, `FoldAdd` — the fold mutation seam (fail-closed)
- `PayloadBudgetSpent` — the active-load payload budget check

## Ownership boundary

Declarations only. The snapshot SQL lives in
`go/internal/storage/postgres`; the expansion, classification, and marker
logic that reads these views lives in
`go/internal/reducer/supplychain`. Changes here need both sides'
tests green.
