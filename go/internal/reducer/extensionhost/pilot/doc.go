// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pilot holds the end-to-end proof for the Tier-3 reducer pilot in
// examples/reducers/iam-role-chain. It has no production code: its tests build
// the pilot as a real standalone binary (GOWORK=off, -mod=readonly, no replace
// directive) and run it out of process through extensionhost.Host.
//
// The default tests use ProcessRunner against an in-memory model of the
// generic writers and prove: the pilot's CloudResource uids equal
// payload.CloudResourceUID; the graph after each generation matches the
// pilot's committed golden digests; the same graph falls out of the bundled
// Tier-2 iam_can_assume pack plus an independent breadth-first closure;
// tombstones retract exactly the pairs they break; concurrent retries of one
// claim converge; and missing or mismatched grants commit nothing.
//
// Build-tagged tests repeat the proof against live Neo4j
// (live_neo4j_answer_truth), including pack and plugin CAN_ASSUME
// relationships coexisting on one pair and the upgrade of legacy unkeyed pack
// edges, and through a digest-pinned OCIRunner image (reducer_pilot_oci). Benchmarks measure host.Run with ProcessRunner against
// the same host fed the pilot's captured output in process, so the difference
// is the cost of the process boundary.
package pilot
