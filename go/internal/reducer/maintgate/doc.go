// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package maintgate provides a shared lag-, index-build-, and concurrency-aware
// admission gate for periodic PostgreSQL maintenance backfill loops (#12922).
//
// Each general maintenance backfill loop calls [Gate.Acquire] before opening a
// session advisory-lock connection:
//
//   - Concurrency cap: a non-blocking semaphore bounded by [Config.MaxConcurrent]
//     (default [DefaultMaxConcurrent] = 2) ensures multiple backfill loops cannot
//     stampede the primary concurrently. Contending loops receive
//     [PauseReasonConcurrencyLimit] immediately without blocking on a neighbor.
//   - Health probe: reuses [postgres.StableKeyFillProbe] to query
//     pg_stat_replication max replay_lag and pg_stat_progress_create_index.
//     Active index builds return [PauseReasonIndexBuild], replay lag above
//     [Config.MaxReplayLag] (default [DefaultMaxReplayLag] = 60s) returns
//     [PauseReasonReplayLag], and any probe failure fails closed with
//     [PauseReasonProbeError] and a wrapped error. Free-disk limits are disabled
//     (MinFreeDiskBytes = 0) because managed PostgreSQL services do not expose
//     volume free space over SQL.
//
// Whenever a pass is paused or the probe fails, the semaphore slot is released
// before [Gate.Acquire] returns. When a pass is admitted, the returned release
// function is idempotent and must be called when the pass ends.
//
// When [Config.Instruments] is set, every pause return also increments
// eshu_dp_reducer_maintenance_gate_pauses_total by loop and reason, so a
// persistent probe_error stall is alertable in Prometheus as well as in the
// structured WARN logs.
package maintgate
