// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graph wires the reducer's Neo4j session adapters, counted-write and
// timeout decorators, backpressure permit gates, canonical graph writers,
// endpoint-presence readiness gates, orphan/retirement graph runners, and
// graph-backed workload and ECS binding lookups.
//
// Callers in go/internal/app/reducer, go/internal/app/reducer/handlers, and
// go/internal/app/reducer/ifa construct Neo4j executors and canonical writers
// through this package without duplicating driver or permit-ordering rules.
// Permit ordering (aggregate -> class gate, outside per-statement write
// timeouts) and owner/lock gate sharing across CloudResource writers are owned
// here.
package graph
