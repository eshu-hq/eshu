// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workload finds the name-only Workload nodes the repository
// scoped identity change (#5385) should have removed, and says whether each
// one is safe to retire (#8795).
//
// A leftover has the exact legacy handle id (workload:<name>) and no
// generation_id. It is safe to retire when a generation-stamped
// repository-scoped twin with the same trimmed name and repo_id exists and
// the same repository defines it, every WorkloadInstance referencing it (by
// INSTANCE_OF edge or by workload_id property) is absent or is a verified
// superseded legacy WorkloadInstance eligible for atomic co-retirement, and
// every relationship on the leftover is a DEFINES from its own repository, a
// SAME_NAME to another Workload, or an incoming INSTANCE_OF from one of those
// verified superseded legacy WorkloadInstance nodes.
//
// [Detect] reads the candidates and the facts about them with single-clause,
// identity-anchored statements and [Evaluate] decides in Go, so the readiness
// check, the admin dry run, and the pre-delete verification share one code
// path and one answer. [DeleteNeo4jCypher] is the Neo4j delete statement; it
// takes each Workload's write lock, collects referencing WorkloadInstance
// nodes, takes each instance's write lock, re-evaluates every clause itself,
// and atomically deletes the verified superseded instances together with the
// Workload. Because Neo4j's NodesDeleted() counts every node removed by the
// statement, co-retiring k legacy instances with one Workload reports 1 + k
// deleted nodes. Its comment states the exact lock boundary and which
// concurrent writers it does and does not cover.
//
// [RetireRequest], [RetireResponse], [RetireCandidate], and the retirement
// errors are the contract of POST /admin/retire-legacy-workloads, shared by the
// runtime admin route and the reducer runner so neither imports the other.
//
// The package depends only on the standard library and workloadid. It runs no
// writes and emits no telemetry; the reducer's workload/legacy/retire package
// owns the execution, counters, and logs.
package workload
