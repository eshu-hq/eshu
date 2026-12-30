# internal/reducer/supplychain/testutil

## Purpose

Shares the supply-chain test fixture builders that more than one
supplychain sibling test package needs in common. Created when the
sibling-scoped suites moved out of `supplychain/core`: Go test files
cannot share unexported symbols across a package boundary, so one
exported leaf replaces per-package copies (#13628, follow-up to
#13610).

## Ownership boundary

Owns the shared fixture builders only: the canonical test identities
(`PackageID`, `RepositoryID`), the vulnerability-suppression fact
envelope builder, and the affected-range builders. Does not own any
production behavior, and production code must never import this
package. Core-interface doubles (the stub `FactLoader`, the recording
`Writer`, and the other `core.Handler` fixtures rooted in
`core/impact_test.go`) stay in `core`'s own test files, and helpers
used by only one sibling's tests stay in that sibling's test files.

## Exported surface

- `PackageID` / `RepositoryID` — the canonical test identities
- `VulnerabilitySuppressionFactEnvelope` — one suppression fact envelope
- `SemverLine` / `SemverLastAffectedLine` — one SEMVER affected range
- `AffectedPackageWithRanges` — the canonical npm package over given ranges
- `TaggedRange` — one ECOSYSTEM range tagged with OS release lines
- `OSVDebianCurlFact` — DEBIAN-CVE-2023-38039 as the OSV converter emits it
- `VerifiedForOSHost` — stamp packages with the verified debian:12 line

See `doc.go` for the full contract.

## Dependencies

- `internal/facts` and `internal/facts/supply/chain` — envelope shape and
  the suppression fact kind/schema version
- `internal/reducer/supplychainmodel` — the affected-package shapes

This package must never import `supplychain/core`: the sibling test
packages are internal and `core` imports every sibling, so a `core`
import here would create an import cycle for any sibling test that
imports this package.

## Telemetry

None. Test-only support code with no production call path.

## Gotchas / invariants

- Import this package only from a `_test.go` file.
- No helper may exist in two sibling test packages at merge time; a
  builder a second sibling needs moves here instead of being copied.
- `PackageID` and `RepositoryID` must keep matching the identities
  `core`'s own test fixtures use, so a suppression scope built here
  matches a finding built there.

## Related docs

- `go/internal/reducer/supplychain/core/README.md` — the handler
  orchestration suite these fixtures were extracted from
- `go/internal/reducer/supplychain/suppress/README.md`
- `go/internal/reducer/supplychain/version/README.md`
