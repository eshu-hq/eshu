# internal/reducer/supplychain/findingtest

## Purpose

Shares the supply-chain test assertions and selections typed on
`finding.SupplyChainImpactFinding` and its status and reachability types,
for the sibling test suites that relocated out of `supplychain/core`.
Go test files cannot share unexported symbols across a package boundary,
so one exported leaf replaces per-package copies.

## Ownership boundary

Owns finding-typed assertion and selection helpers only
(`AssertSupplyChainImpactStatus`, `AssertSupplyChainReachability`,
`SupplyChainImpactFindingsByCVE`, `SupplyChainImpactFindingForDigest`,
and the smaller predicates beside them). Fact and envelope builders live
in `supplychain/testutil`, which must never import a sibling; helpers
that execute a build or handler path to produce findings stay with the
tests that own them. Does not own any production behavior, and
production code must never import this package.

## Exported surface

- `AssertSupplyChainImpactStatus` / `AssertSupplyChainReachability` /
  `AssertVendorLineVerdict` / `WantReachability` — status and
  reachability assertions over one finding
- `SupplyChainImpactFindingsByCVE` / `SupplyChainImpactFindingForDigest` /
  `OneRecordFinding` — selections over a finding slice
- `AssertRetractedOffersNoFix`, `ContainsRemediationMissingEvidence`,
  `FindingHas*`, `RemediationBranchVersions`, `RepDirectSummary` —
  retraction, remediation, and provenance predicates

See `doc.go` for the full contract.

## Dependencies

- stdlib (`fmt`, `strings`, `testing`)
- `internal/reducer/supplychain/finding` — the asserted types

Nothing else. In particular this package must not grow imports of other
siblings, `supplychain/core`, or `supplychain/testutil`: its allowed set
is what keeps it importable from every sibling's black-box tests and
from `core`'s internal tests.

## Telemetry

None. Test-only support code with no production call path.

## Gotchas / invariants

- Import this package only from a `_test.go` file.
- `finding`'s own internal test package (`package finding`) must never
  import this package; that would be an import cycle, because this
  package imports `finding`. `finding`'s black-box (`finding_test`)
  tests may import it.
- No helper may exist in two sibling test packages at merge time; an
  assertion a second sibling needs moves here instead of being copied.

## Related docs

- `go/internal/reducer/supplychain/testutil/README.md` — the Layer-0
  fixture builders these assertions pair with
- `go/internal/reducer/supplychain/finding/README.md` — the finding
  types under assertion
- `go/internal/reducer/supplychain/core/README.md` — the handler
  orchestration suite these helpers were extracted from
