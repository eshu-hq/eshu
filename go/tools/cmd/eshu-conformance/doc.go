// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command eshu-conformance runs Eshu's replay, determinism, fault-injection,
// and load conformance verification suites.
//
// Subcommands:
//   - replay: Docker-free schema validation, typed round-trips, and offline
//     projection conformance checks.
//   - determinism: Multi-worker Postgres + Neo4j determinism matrix across
//     freshly isolated stacks, including optional overlapping-scope contention,
//     dead-letter equality, and negative teeth checks.
//   - fault-injection: Consolidated fault-recovery verification across four
//     balanced shards with fail-closed non-vacuity assertions.
//   - load: Performance-contract verification, smoke schema compilation,
//     committed work-count equality across worker counts, and permit-pool
//     saturation checks.
package main
