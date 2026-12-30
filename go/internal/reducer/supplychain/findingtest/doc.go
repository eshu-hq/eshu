// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package findingtest shares the supply-chain test assertions and selections
// that are typed on [finding.SupplyChainImpactFinding] and its status and
// reachability types ([AssertSupplyChainImpactStatus],
// [AssertSupplyChainReachability], [SupplyChainImpactFindingsByCVE],
// [SupplyChainImpactFindingForDigest]) and that more than one supplychain
// sibling test package needs.
//
// It is a regular (non-_test.go) package because Go forbids importing another
// package's _test.go files, and it is separate from supplychain/testutil
// because testutil must never import a supplychain sibling: keeping the
// finding-typed helpers here leaves testutil importable from every sibling's
// internal tests. The trade-off is one-directional: this package imports
// supplychain/finding, so finding's own internal test package must never
// import findingtest (that would be an import cycle). Finding's black-box
// (finding_test) tests may import it freely.
//
// Only assertion and selection helpers belong here. Helpers that execute a
// build or handler path to produce findings stay with the tests that own
// them. Test-only: no production code may import this package.
package findingtest
