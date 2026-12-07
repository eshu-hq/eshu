// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command replay-coverage-gate is the C-1/C-8/C-9/C-10/C-13 replay coverage manifest
// + lockstep gate (issues #4173, #4187, #4188, #4189, and #4366, epic #4172). It
// enumerates every surface Eshu claims to support from the source-of-truth
// registries and reports any required surface/scenario_type pair lacking a green
// replay scenario.
//
// The registries it reconciles:
//
//   - surface-inventory: collectors on the implemented readiness lane (only that
//     lane asserts production readiness) — required cassette scenarios.
//   - fact-kind registry: each distinct read_surface — required API/MCP golden
//     scenarios.
//   - B-12 CLI query shapes: each CLI read surface — required CLI golden
//     scenarios with offline parity metadata.
//   - parser-backing ledger: each parser — required parser-fixture scenarios.
//   - capability matrix: each positively-claimed capability — required
//     claim-or-refusal scenarios.
//   - product claim ledger: each public product claim — required deterministic
//     proof-ledger scenarios.
//   - authorization catalog: each live permission family in both in-grant and
//     out-of-grant modes — required scoped-route scenarios.
//
// Each supported surface is reconciled against the curated coverage manifest
// (specs/replay-coverage-manifest.v1.yaml), which maps a surface plus depth
// scenario_type (baseline, delta_tombstone, fault, ordering, crash, or cost) to
// the scenario that exercises it. A required pair with no mapping is uncovered; a
// mapping whose artifact is missing is unresolved; a mapping for a requirement
// no registry claims is stale drift.
//
// Local runs are advisory by default; the single -blocking flag flips every
// uncovered, unresolved, and stale finding to required. CI passes -blocking now
// that C-2..C-10 have burned the gaps down, so coverage can never regress. When
// requested, the command writes a machine-readable coverage report (-report-out)
// and the committed, docs-discoverable C-7 dashboard (-dashboard-out,
// docs/public/reference/generated/replay-coverage.md).
// TestCommittedDashboardIsCurrent and TestCommittedReportIsCurrent hold both
// committed artifacts in lockstep by rendering in blocking mode and comparing
// against the committed bytes (refresh with -update-dashboard /
// -update-report).
//
// Coverage is existence-only: the gate proves a scenario artifact exists and is
// wired, not that it passes. Greenness is proven by the sibling gate named in
// each manifest entry's proof_gate. That keeps this gate fast, credential-free,
// and Docker-free.
//
// The command validates proof_gate names against specs/ci-gates.v1.yaml before
// reporting coverage. Unknown, stale, or unenforceable proof gates fail the
// static run instead of letting a manifest entry count as covered.
//
// Usage:
//
//	replay-coverage-gate \
//	  -specs-dir specs \
//	  -snapshot testdata/golden/e2e-20repo-snapshot.json \
//	  -repo-root . \
//	  -report-out coverage-report.json
//
// Add -blocking to make a coverage regression fail the run.
package main
