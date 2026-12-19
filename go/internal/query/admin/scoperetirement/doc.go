// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scoperetirement serves the operator-driven standalone collector
// scope retirement routes (#12770):
//
//   - POST /api/v0/admin/scope-retirements — dry-run preview (default) or
//     mark-and-fence enqueue returning 202 Accepted for the reducer runner.
//   - GET /api/v0/admin/scope-retirements/{id} — read-only tombstone progress
//     readback.
//
// The API process never writes to Neo4j: dry-run graph counts run through the
// read-only GraphQuery port when wired, and graph retraction plus Postgres
// purge execute asynchronously in the reducer-owned lease runner.
package scoperetirement
