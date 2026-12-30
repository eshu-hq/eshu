// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package testutil shares the supply-chain test fixture builders that more
// than one supplychain sibling test package needs: canonical test identities
// ([PackageID], [RepositoryID]), vulnerability-suppression fact envelopes
// ([VulnerabilitySuppressionFactEnvelope]), and affected-range shapes
// ([SemverLine], [SemverLastAffectedLine], [AffectedPackageWithRanges],
// [TaggedRange], [OSVDebianCurlFact], [VerifiedForOSHost]).
//
// It is a regular (non-_test.go) package because Go forbids importing another
// package's _test.go files. It must never import supplychain/core: the
// sibling test packages are internal and core imports every sibling, so a
// core import here would create an import cycle for any sibling test that
// imports this package. Core-interface doubles (the stub FactLoader, the
// recording Writer, and the other handler fixtures) therefore stay in core's
// own test files. Test-only: no production code may import this package.
package testutil
