// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package writer persists derived supply-chain impact findings for a
// (scope, generation) pair inside a fenced, advisory-locked replace-set
// Postgres transaction.
//
// PostgresSupplyChainImpactWriter enforces monotonic fencing-token admission,
// diffs content and enrichment-stripped identity digests against stored rows,
// upserts versioned finding facts and support index entries, tombstones
// superseded findings (unless evidence was truncated), stages winners dirty
// captures, stamps monotonic first_seen timestamps, and validates Go-evidence
// generation locks before commit.
package writer
