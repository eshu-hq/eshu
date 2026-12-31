// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package observer owns Postgres queue-depth, corpus-fence, claimed-expired,
// requeue-reason, reducer graph-drain, and reducer input-invalid fact reads
// and writes:
//
//   - [QueueObserverStore] (via [NewQueueObserverStore]) reads queue depth,
//     oldest-item age, source-scoped depth, corpus-fence gauges, and
//     claimed-expired reclaim backlog.
//   - Requeue-reason queries group outstanding work by last_requeue_reason.
//   - [ReducerGraphDrain] (via [NewReducerGraphDrain]) reports whether
//     reducer graph work is still active and whether canonical code scopes
//     remain uncommitted.
//   - [ReducerInputInvalidFactStore] (via [NewReducerInputInvalidFactStore])
//     writes bounded reducer_input_invalid_facts rows.
//
// This package is a storage leaf: it imports Postgres leaf helpers, queue
// contracts, and telemetry, and never imports the parent storage/postgres
// package.
package observer
