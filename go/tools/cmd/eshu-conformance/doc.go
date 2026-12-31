// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command eshu-conformance runs Eshu's replay, correlation-dsl, determinism,
// fault-injection, and load conformance verification suites.
//
// Subcommands:
//   - replay: Docker-free schema validation, typed round-trips, offline
//     projection conformance checks, and the bundled correlation-dsl suite.
//   - correlation-dsl: Docker-free correlation-pack/v1 six-cell suite covering
//     schema validation, positive admission, negative suppression, ambiguous
//     abstention, permutation determinism, and retraction lifecycle. Accepts
//     -pack, -fixtures, -json, -list-cells, and -shard. -fixtures requires
//     -pack. External -pack runs do not require a repository checkout.
//   - determinism: Multi-worker Postgres + Neo4j determinism matrix across
//     freshly isolated stacks, including optional overlapping-scope contention,
//     dead-letter equality, and negative teeth checks.
//   - fault-injection: Consolidated fault-recovery verification across four
//     balanced shards with fail-closed non-vacuity assertions.
//   - load: Performance-contract verification, smoke schema compilation,
//     committed work-count equality across worker counts, and permit-pool
//     saturation checks.
package main
