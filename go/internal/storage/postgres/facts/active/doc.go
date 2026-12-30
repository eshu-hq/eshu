// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package active owns stateless Postgres readers for active, non-tombstoned
// fact sets across ingestion scopes and active generations.
//
// Each loader accepts an explicit Env value carrying the database handle,
// optional telemetry instruments, optional logger, optional LSN-fenced standby
// reader, and static-snapshot mode flag. Root storage/postgres.FactStore owns
// shared in-process caches and coalescing groups (IdentityEpochCache,
// sharedFleetLoadGroup) and forwards its public methods to these uncached
// readers.
//
// Loaders enforce active-generation joins, exclude tombstones, page through
// keyset or primary-key hydration bounds, overlay delta-active scopes onto
// their verified base full generations via facts/overlay where applicable
// (code-call symbol definitions, Crossplane XRD/Claim/redrive, JVM
// reachability, and package manifest dependencies), and fail closed on missing
// database handles, unsupported static-snapshot or delta-base query shapes,
// safety-cap overflow, refused delta bases for retracting readers, or
// non-advancing support cursors. Empty selector lists return nil without
// issuing unbounded scans.
//
// The package is a storage leaf: it imports only Postgres leaf helpers
// (db, array, backfill, code/producers, crossplane, facts/impact,
// facts/overlay, filters, internal/pgshared), domain contracts, facts, and
// telemetry, and never imports storage/postgres root or upward
// reducer/projector/query packages.
package active
