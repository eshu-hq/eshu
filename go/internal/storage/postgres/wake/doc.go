// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package wake implements PostgreSQL LISTEN/NOTIFY push-wake delivery for Eshu
// projector and reducer work queues (#11941).
//
// Each listener holds exactly one dedicated unpooled pgx.Conn — never a
// database/sql pool slot — so idle workers wait on server push instead of
// high-frequency empty claim polling while a 2s–5s fallback poll preserves
// liveness if a notification is ever dropped.
//
// Producers emit coalesced pg_notify calls inside enqueue, reopen, and
// wait-wake transactions so PostgreSQL delivers notifications atomically on
// commit and stays silent on rollback. Channels are bounded to strictly fewer
// than 63 bytes (PostgreSQL NAMEDATALEN - 1).
//
// On the first successful LISTEN the listener seeds a 0 for the reconnect and
// notification counters, so healthy connected pods export immediately while
// absent still means disabled or never-connected (the metrics_gather.go
// zero-baseline convention). Consumers pair Wake with a 2s–5s fallback poll;
// projector idle workers deduplicate that probing to a single prober
// (fallbackProberGate) with sibling handoff on busy claims.
package wake
