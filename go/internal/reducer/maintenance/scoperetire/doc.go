// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scoperetire owns the reducer-side lease-claimed maintenance runner
// that executes standalone non-repository collector scope retirements (#12770).
//
// The API process marks and fences a standalone scope in Postgres and returns
// 202 Accepted without holding any Neo4j write port. This runner claims pending
// scope_retirements tombstones via FOR UPDATE SKIP LOCKED, retracts the scope's
// Neo4j edges and zero-degree nodes (demoting shared nodes), executes the
// census-derived Postgres purge, and marks the tombstone complete.
package scoperetire
