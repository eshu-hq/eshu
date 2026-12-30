# internal/reducer/supplychain/testutil

## Purpose

Shares the Layer-0 supply-chain test fixture builders that more than one
supplychain sibling test package needs in common. Created when the
sibling-scoped suites moved out of `supplychain/core`: Go test files
cannot share unexported symbols across a package boundary, so one
exported leaf replaces per-package copies.

## Ownership boundary

Owns the shared fixture builders only: canonical test identities,
vulnerability / affected-package / consumption / SBOM / OS-advisory /
correlation fact envelope builders, affected-range shapes, and the
frozen-fixture loaders. Does not own any production behavior, and
production code must never import this package. Assertions typed on
`finding` values live in `supplychain/findingtest`. Core-interface
doubles (the stub `FactLoader`, the recording `Writer`, and the other
`core.Handler` fixtures rooted in `core/impact_test.go`) stay in
`core`'s own test files, and helpers used by only one sibling's tests
stay in that sibling's test files.

## Exported surface

- `PackageID` / `RepositoryID` and the `Impact*` constants — canonical
  test identities
- `VulnerabilityCVEFact`, `VulnerabilityAffectedPackageFact`,
  `FilledImpactPayload` and kin — vulnerability-intelligence fact
  envelopes (`impact_facts.go`, `product_facts.go`,
  `provenance_facts.go`, `version_match.go`)
- `PackageConsumptionFactWithRange`, `PackageConsumptionFactWithChain`
  and kin — consumption and manifest facts (`consumption_facts.go`)
- `SBOMComponentImpactFact`, `ContainerImageIdentityImpactFact` and kin
  — SBOM and image-identity facts (`sbom_facts.go`, `impact_facts.go`)
- `OSPackageFact`, `InstalledOSRow`, the distro curl rows,
  `ConvertedOSVFixture` — OS advisory fixtures (`os_facts.go`)
- `WorkloadIdentityImpactFact`, `CICDRunCorrelationImpactFact` and kin —
  runtime correlation facts (`correlation_facts.go`)
- `LoadGovulncheckStream`, `GoReachabilityEnvelope` and kin — Go
  reachability fixtures (`reachability_facts.go`, `go_reachability.go`)
- The `Record*`, `Rep*`, and `Mixed*` families — retraction-record and
  representative-election fixtures (`retraction_facts.go`,
  `representative_facts.go`)
- `VulnerabilitySuppressionFactEnvelope`, `SemverLine`,
  `AffectedPackageWithRanges`, `TaggedRange` — suppression envelopes
  and range shapes (`envelope.go`, `ranges.go`)
- `FillValue` — payload-filling support (`writer_digest_coverage.go`)

See `doc.go` for the full contract.

## Dependencies

- stdlib
- `eshu-sdk/factschema` — typed fact payload shapes
- `internal/contract/fact/load` — fact-kind names the loader filters on
- `internal/facts` (incl. `facts/supply/chain`, `facts/cloud`) —
  envelope shape and fact kinds
- `internal/reducer/contract` and `internal/reducer/packages/correlation`
  — fact-kind and correlation constants
- `internal/reducer/supplychain/model` — the affected-package shapes
- `internal/scope` — canonical `GitRepositoryScopePrefix` constant
- `internal/testutil/reporoot` — CWD-independent repository path resolution for
  committed golden cassettes

This package must never import `supplychain/core` or any other
`supplychain/<sibling>`: sibling test packages include internal ones
and `core` imports every sibling, so a sibling import here creates an
import cycle for a sibling test that imports this package and bars that
sibling's internal tests from every shared fixture.

## Telemetry

None. Test-only support code with no production call path.

## Gotchas / invariants

- Import this package only from a `_test.go` file.
- No helper may exist in two sibling test packages at merge time; a
  builder a second sibling needs moves here instead of being copied.
- `PackageID` and `RepositoryID` must keep matching the identities
  `core`'s own test fixtures use, so a suppression scope built here
  matches a finding built there.
- Two payloads carry producer constants as literals (the container
  image identity format and the CI/CD run correlation fact kind) because their
  owning handler packages may not be imported here. Pin tests in
  `pins_test.go` assert each literal still equals its owner constant,
  so drift fails loudly instead of silently changing fixture meaning.
- Fixture files stay under `supplychain/core/testdata` (resolved via
  `coreTestdataPath`) and `testdata/cassettes` (resolved via
  `internal/testutil/reporoot.Join`), so loaders work from any test
  package working directory.

## Related docs

- `go/internal/reducer/supplychain/findingtest/README.md` — the
  finding-typed assertions these fixtures pair with
- `go/internal/reducer/supplychain/core/README.md` — the handler
  orchestration suite these fixtures were extracted from
- `go/internal/reducer/supplychain/suppress/README.md`
- `go/internal/reducer/supplychain/version/README.md`
