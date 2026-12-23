// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contentsearch finalizes the deferred content substring (pg_trgm)
// indexes from the reducer when no bootstrap-index run is there to do it
// (#9964).
//
// A deferred bootstrap (ESHU_DEFER_CONTENT_SEARCH_INDEXES=true, as compose's
// db-migrate runs it) leaves content_substring_index_state not_built, and
// guarded substring reads fail closed until something publishes ready.
// bootstrap-index does that at the end of a cold load; a deployment that never
// runs it (local compose) had no finalizer. [Finalizer] is that finalizer: the
// reducer runs it as the content_search_index_finalize background loop.
//
// Each poll first reads the singleton state row. A ready state, or no row,
// ends the poll there, without touching the queue or the maintenance gate. A
// not_built or failed state, or a building claim older than the
// abandoned-claim threshold (15 min), reads content presence and queue drain:
// at least one work item, none outstanding (pending, retrying, claimed, or
// running; terminal failed, dead_letter, and superseded rows never run again
// and do not hold the drain open), at least one succeeded projector item,
// and no open shared projection intent. The build runs only when that holds on
// two consecutive polls; any poll where it does not resets the count. The pass
// then acquires the shared maintenance gate and calls
// postgres.TryEnsureContentSearchIndexes, which takes the finalizer advisory
// lock without waiting, so a poll never queues behind a build another session
// (bootstrap-index or another reducer replica) is running.
//
// Polls whose trigger held are counted on
// eshu_dp_content_search_index_finalize_runs_total by outcome (success,
// skipped, error, canceled); each build attempt is one
// content_search_index.finalize span and one observation of
// eshu_dp_content_search_index_finalize_duration_seconds. Errors back off,
// doubling from the poll interval to one hour, and reset on any other outcome.
package contentsearch
