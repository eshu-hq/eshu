// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package testutil shares the Layer-0 supply-chain test fixture builders
// that more than one supplychain sibling test package needs: canonical test
// identities ([PackageID], [RepositoryID]), vulnerability, affected-package,
// consumption, SBOM, OS-advisory, and correlation fact envelopes
// ([VulnerabilityCVEFact], [VulnerabilityAffectedPackageFact],
// [PackageConsumptionFactWithRange], [SBOMComponentImpactFact],
// [OSPackageFact], [WorkloadIdentityImpactFact]), affected-range shapes
// ([SemverLine], [AffectedPackageWithRanges]), and the frozen-fixture
// loaders ([ConvertedOSVFixture], [LoadGovulncheckStream]).
//
// It is a regular (non-_test.go) package because Go forbids importing another
// package's _test.go files. It must never import supplychain/core or any
// other supplychain sibling: sibling test packages include internal ones
// and core imports every sibling, so a sibling import here would create an
// import cycle for a sibling test that imports this package — and would bar
// that sibling's internal tests from every shared fixture. Assertions typed
// on sibling (finding) values therefore live in supplychain/findingtest
// instead, and core-interface doubles (the stub FactLoader, the recording
// Writer, and the other handler fixtures) stay in core's own test files.
// Two fixture payloads carry producer constants as literals because their
// owning handler packages may not be imported here; pin tests in this
// package's external tests assert each literal still equals its owner
// constant. Test-only: no production code may import this package.
package testutil
