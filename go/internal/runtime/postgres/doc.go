// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package postgres provides Eshu runtime services with separate PostgreSQL
// writer and reader pools, LSN-fenced standby read routing, and bounded
// standby gauge readers. Native host candidates share each pool's total
// connection cap; an opt-in direct-member inventory instead splits that reader
// cap across individually qualified physical standby pools. Writer candidates
// must reach the published physical primary identity; reader candidates must
// be its streaming standbys, or the same primary when configured explicitly or
// when both DSNs are equal. Startup and every new physical connection validate
// role and identity before use. A same-cluster primary restart is
// re-bootstrapped in place: a new postmaster incarnation is published only
// when the system identifier, database, and insert timeline match and the
// flushed WAL position is at or past the highest flushed position this Access
// observed. A timeline or watermark failure latches the Access to
// ErrWrongTopology until the process restarts.
//
// Access.ReadAtOrAfterLSN implements db.LSNFencedReader (#11938): when
// Config.ReadRouting is ReadRoutingLSNFenced and a streaming standby is
// configured, it borrows a verified standby connection, waits up to
// Config.LSNWaitTimeout for pg_last_wal_replay_lsn() to reach minLSN, and runs
// the callback inside a read-only repeatable-read transaction bounded by
// Config.StandbyStatementTimeout. Lag timeouts, SQLSTATE 40001 recovery
// conflicts, and transient standby failures fall back transparently to a
// read-only repeatable-read transaction on Access.Writer(), while deterministic
// callback errors propagate directly.
//
// Reader build qualification for shared-snapshot export (#7957) rides the
// identity statement every dial and borrow already runs, evaluating PostgreSQL
// 18 at or above 18.7 or exact server_version declarations in
// Config.SnapshotExportBuilds (ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS) and
// exposing the atomic verdict through pool metrics and startup logs.
//
// OpenStandbyGaugeReaderOrPrimary opens a bounded (<=4 open connections)
// read-only standby *sql.DB for background Family 16 QueueObserverStore gauge
// refreshers (#11233) when ESHU_POSTGRES_READ_DSN configures a distinct
// physical standby, and returns the caller's primary pool with a no-op closer
// when no distinct standby is configured.
//
// LoadRoleAttestedConfig and ConfigureRoleAttestors attach per-connection role
// attestation to both writer and reader pools when the Postgres role boundary
// is configured.
//
// This package does not qualify promotion, timeline forks, split brain,
// Aurora, or proxy routing; a promoted or restored primary is refused by
// design.
package postgres
