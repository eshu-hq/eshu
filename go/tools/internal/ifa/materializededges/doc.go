// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package materializededges implements Ifá's materialized-edge coverage
// contract (#5351): one pure vacuity guard per reducer-materialized graph
// edge family (SQL relationships, documentation edges, code calls, rationale
// edges, codeowners ownership, deployable-unit edges, repository
// dependencies, submodule pins, inheritance edges, shell-exec edges,
// workload dependencies, handles_route, runs_in, and invokes_cloud_action),
// plus the replaycoverage.Resolver that dispatches a coverage-manifest row
// to the right guard by family name. The last three (handles_route, runs_in,
// invokes_cloud_action) share one cassette/Odù and one backend-free
// extraction seam (symbol_runtime_shared.go); each has its
// own hand-derived exact-set fixture (2, 2, and 1 edges respectively),
// proven live on both the ifa-determinism and ifa-fault-injection gates,
// with no remaining waiver (#5995/#6000/#5997).
//
// # What a vacuity guard proves
//
// A guard takes a cataloged Odù and a hand-derived expected-edge-set fixture,
// runs the SAME production extraction/resolution seam the reducer uses over
// the Odù's own facts, and asserts the result matches the fixture EXACTLY —
// not "contains," both directions. A family with no registered guard cannot
// resolve covered even if a manifest row names one: "add a domain = DATA
// ONLY" (design §3) covers the fixture and manifest rows, but a new family's
// first coverage always adds its own small guard function too
// (MaterializedEdgeOduResolver.Resolve's dispatch switch, materialized_edges.go).
//
// This is deliberately narrower than "coverage": a guard proves the
// extractor, not the live graph write. The live edge write is a MERGE on
// endpoint identity, so a missing endpoint node can make the write a silent
// no-op no offline guard sees — the live ifa-determinism/ifa-fault-injection
// proof gates close that half, and the manifest's committed baseline row is
// what justifies trusting them together.
//
// # Package boundary (#6053)
//
// This package was split out of go/tools/internal/ifa preemptively, to buy headroom
// under the repository's directory file-count gate before the families still
// queued consumed it -- ifa was under the cap when the split was taken, not
// over it. It depends on ifa (Odu,
// Catalog, CatalogByName, DiscoveredEvidence, and several exported per-family
// catalog identifiers and cassette loaders) but ifa's production code does
// not import this package back — the dependency is one-directional.
//
// A handful of ifa test files could not move here even though they exercise
// a moved guard, because they also prove a genuinely cross-family invariant
// (e.g. TestIFALiveMatrixGenerationIDsAreUniqueAcrossScopes spans every
// family's live cassette, including ones outside this package's move set).
// Those files read what they need from ifa rather than importing this package.
// A generic helper they share is exported from ifa (LoadCassetteEnvelopes); a
// constant is duplicated only where a stale copy fails closed, which README.md
// requires be tested by mutation -- in both directions, suffix and
// substitution -- rather than assumed.
//
// RunMaterializedEdgeCoverage derives reducer edge-family requirements and
// resolves them against hand-derived Odù expectations. SQL relationships
// require baseline, delta-tombstone, and fault dimensions; the live matrices
// prove all three across the nine SQL writer-registry types. Code calls require
// baseline and fault dimensions; the live matrices exact-assert their five
// edges at N=1/2/4 and after domain-scoped worker and graph-write failures.
// Documentation edges require baseline and fault dimensions. Both live matrices
// exact-assert their five edges (three DOCUMENTS and two DOCUMENTS_REPO, #12263)
// in baseline and domain-scoped recovery cells; the fault delta cell protects
// them through its full-record collateral comparison.
// Rationale edges require baseline and fault dimensions. Both live matrices
// exact-assert full EXPLAINS records with the complete source, relationship,
// and target properties carried by the expected fixture. The determinism
// matrix also proves the generation-2 exact-one survivor.
// Repository dependencies require baseline and fault dimensions. The live
// gates exact-assert the six repository relationships and one RUNS_ON edge.
// Workload dependencies require baseline and fault dimensions.
// Both live matrices drive the committed cassette through its maintenance-backed
// repository prerequisite and exact-assert the two workload-owned DEPENDS_ON
// edges without waivers.
// Handles_route, runs_in, and invokes_cloud_action each require baseline and
// fault dimensions. Both live matrices drive the shared symbol-runtime
// cassette and exact-assert each family's own edge set (2/2/1 edges
// respectively); the fault matrix recovers through a domain-scoped
// graph-write-failure cell anchored at each family's own MERGE template,
// without waivers.
package materializededges
