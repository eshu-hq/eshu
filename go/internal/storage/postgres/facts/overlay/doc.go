// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package overlay owns stateless Postgres delta-overlay snapshot, base
// derivation, base resolution, refusal classification, and manifest-dependency
// read-plan helpers shared by active-fact and drift readers.
//
// Each entry point accepts an explicit Env value carrying the database handle,
// optional telemetry instruments, and optional logger without importing the
// root storage/postgres package. WithSnapshot opens one read-only
// repeatable-read transaction whose Snapshot caches the active delta-target
// lookup across every leg of a multi-leg reader call and refuses writes.
//
// DeriveBaseQuery rewrites active fact_records query branches into candidate
// base-generation queries and fails closed when branch counts, placeholders, or
// aliases do not match the expected contract. Base and BaseWithRefusals resolve
// both legacy cumulative deltas (in at most two statements via
// ResolveLegacyBases) and incremental delta chains (in at most two statements
// via deltachain.ResolveBatch), fold surviving base rows under active delta
// rows, and emit bounded counter, span-event, and WARN telemetry.
//
// The package is a storage leaf: it imports only Postgres leaf helpers
// (backfill, db, deltachain, internal/pgshared), domain contracts, facts,
// telemetry, and logging, and never imports storage/postgres root or upward
// reducer/projector/query packages.
package overlay
