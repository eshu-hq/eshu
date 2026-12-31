// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package runner implements Eshu's conformance verification suites:
//
//   - Replay (RunReplay): Docker-free schema validation across every fact kind
//     in fixturepack, typed factschema encode/decode round-trips, catalog
//     payload validation, the starter offline conformance replay, and the
//     bundled correlation-dsl suite.
//   - Correlation DSL (RunCorrelationDSL): Docker-free correlation-pack/v1
//     checks for schema validation, positive admission, negative suppression,
//     ambiguous abstention, permutation determinism, and retraction lifecycle
//     against generic Cypher writers and an in-memory recording graph.
//     External -pack runs resolve the pack and fixtures from the given paths
//     and do not require a repository checkout. -fixtures requires -pack.
//     Name-matched fixture cases evaluate the supplied -pack file.
//   - Determinism (RunDeterminism): Multi-worker-count (N in {1, 2, 4}) replay
//     and projection against isolated Postgres and Neo4j stacks, asserting
//     byte-identical canonical graph digests, optional overlapping-scope
//     contention, dead-letter set equality, and determinism-teeth negative
//     verification.
//   - Fault Injection (RunFaultInjection): Consolidated fault-recovery checks
//     across balanced shards covering worker crash recovery, forced lease
//     expiry, transient graph write failures, backend restarts, duplicate
//     delivery, generation delta retraction, and permit-pool backpressure.
//   - Load (RunLoad): Scale-lab performance contract verification, smoke
//     fact-kind schema compilation, hermetic multi-scope committed work-count
//     equality across worker counts (N=1 vs N=4), and permit-pool saturation
//     bounds.
package runner
