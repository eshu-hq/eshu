// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

// The content_substring_index_state.state values the finalizer reads.
const (
	stateNotBuilt = "not_built"
	stateBuilding = "building"
	stateReady    = "ready"
	stateFailed   = "failed"
)

// Poll reasons. Each is the reason field of a finalizer log line and of
// [Result]; they are not metric labels.
const (
	// ReasonNoStateRow: no content_substring_index_state row exists (a schema
	// without the lifecycle), so there is nothing to finalize.
	ReasonNoStateRow = "no_state_row"
	// ReasonReady: the state is ready; the steady-state poll.
	ReasonReady = "ready"
	// ReasonBuildingLive: the state is building and its claim is younger than
	// the abandoned-claim threshold, so a live finalizer owns it.
	ReasonBuildingLive = "building_live"
	// ReasonUnknownState: the state value is not one the lifecycle writes.
	ReasonUnknownState = "unknown_state"
	// ReasonContentEmpty: content_files has no row, so there is nothing to
	// index yet.
	ReasonContentEmpty = "content_empty"
	// ReasonQueueEmpty: fact_work_items has no row; ingestion has not started.
	ReasonQueueEmpty = "queue_empty"
	// ReasonQueueOpen: a fact_work_items row is still outstanding (pending,
	// retrying, claimed, or running); terminal rows that will never run again
	// (failed, dead_letter, superseded) do not hold the drain open.
	ReasonQueueOpen = "queue_open"
	// ReasonNoProjectorWork: no projector work item has succeeded yet.
	ReasonNoProjectorWork = "no_completed_projector_work"
	// ReasonSharedOpen: a shared_projection_intents row is not completed.
	ReasonSharedOpen = "shared_projection_open"
	// ReasonDrainDebounce: the queue is drained on this poll but not yet on
	// two consecutive polls.
	ReasonDrainDebounce = "drain_debounce"
	// ReasonEligible: the check passed.
	ReasonEligible = "eligible"
	// ReasonGatePaused: the shared maintenance gate paused the pass.
	ReasonGatePaused = "gate_paused"
	// ReasonLockBusy: another session held the finalizer lock.
	ReasonLockBusy = "lock_busy"
	// ReasonAlreadyReady: under the lock the state was already ready.
	ReasonAlreadyReady = "already_ready"
	// ReasonBuilt: the pass built the indexes and published ready.
	ReasonBuilt = "built"
	// ReasonFailed: a read or the build failed.
	ReasonFailed = "failed"
	// ReasonCanceled: shutdown canceled the pass.
	ReasonCanceled = "canceled"
)

// readIndexStateSQL is the cheap per-poll read: the singleton row by primary
// key. The age is computed by the server clock so replica clock skew cannot
// mark a live claim abandoned.
const readIndexStateSQL = `
SELECT state,
       EXTRACT(EPOCH FROM (clock_timestamp() - build_started_at))::double precision
FROM content_substring_index_state
WHERE singleton = TRUE`

// readDrainStateSQL is the retired local supervisor's drain predicate with one expected
// projector (total_work > 0, open_work = 0, completed_projector_work >= 1,
// open_shared_work = 0), plus content presence. Open work is a row whose
// status is still outstanding (queuestore.OutstandingStatusesSQL); terminal
// rows that will never run again (failed, dead_letter, superseded) do not
// hold the drain open. Positive EXISTS checks stop at the first matching
// row, while proving no open work remains scans until exhaustion; the
// four-value outstanding list probes the leading column of
// fact_work_items_status_idx, so the scan skips every finished-status entry.
// This runs only on pre-ready polls at the poll interval.
const readDrainStateSQL = `
SELECT
  EXISTS (SELECT 1 FROM content_files),
  EXISTS (SELECT 1 FROM fact_work_items),
  EXISTS (SELECT 1 FROM fact_work_items WHERE status IN (` + queuestore.OutstandingStatusesSQL + `)),
  EXISTS (SELECT 1 FROM fact_work_items WHERE stage = 'projector' AND status = 'succeeded'),
  EXISTS (SELECT 1 FROM shared_projection_intents WHERE completed_at IS NULL)`

// indexState is one read of content_substring_index_state.
type indexState struct {
	Found        bool
	State        string
	BuildStarted bool
	BuildAge     time.Duration
}

// buildEligible reports whether the lifecycle row permits a build attempt:
// not_built or failed, or a building claim older than staleAfter (abandoned).
// A building row with no start time is treated as abandoned; the non-waiting
// lock still refuses it if a builder is alive.
func (s indexState) buildEligible(staleAfter time.Duration) (bool, string) {
	if !s.Found {
		return false, ReasonNoStateRow
	}
	switch s.State {
	case stateReady:
		return false, ReasonReady
	case stateNotBuilt, stateFailed:
		return true, ReasonEligible
	case stateBuilding:
		if s.BuildStarted && s.BuildAge <= staleAfter {
			return false, ReasonBuildingLive
		}
		return true, ReasonEligible
	}
	return false, ReasonUnknownState
}

// drainState is one read of content presence and queue drain.
type drainState struct {
	HasContent                bool
	HasWork                   bool
	HasOpenWork               bool
	HasCompletedProjectorWork bool
	HasOpenSharedWork         bool
}

// drained reports whether there is content to index and the queue is drained,
// naming the first unmet condition otherwise.
func (d drainState) drained() (bool, string) {
	switch {
	case !d.HasContent:
		return false, ReasonContentEmpty
	case !d.HasWork:
		return false, ReasonQueueEmpty
	case d.HasOpenWork:
		return false, ReasonQueueOpen
	case !d.HasCompletedProjectorWork:
		return false, ReasonNoProjectorWork
	case d.HasOpenSharedWork:
		return false, ReasonSharedOpen
	}
	return true, ReasonEligible
}

func readIndexState(ctx context.Context, queryer db.Queryer) (indexState, error) {
	rows, err := queryer.QueryContext(ctx, readIndexStateSQL)
	if err != nil {
		return indexState{}, fmt.Errorf("read content substring index state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return indexState{}, fmt.Errorf("read content substring index state: %w", err)
		}
		return indexState{}, nil
	}
	var (
		state string
		age   sql.NullFloat64
	)
	if err := rows.Scan(&state, &age); err != nil {
		return indexState{}, fmt.Errorf("scan content substring index state: %w", err)
	}
	if err := rows.Err(); err != nil {
		return indexState{}, fmt.Errorf("read content substring index state: %w", err)
	}
	return indexState{
		Found:        true,
		State:        state,
		BuildStarted: age.Valid,
		BuildAge:     time.Duration(age.Float64 * float64(time.Second)),
	}, nil
}

func readDrainState(ctx context.Context, queryer db.Queryer) (drainState, error) {
	rows, err := queryer.QueryContext(ctx, readDrainStateSQL)
	if err != nil {
		return drainState{}, fmt.Errorf("read content search index drain state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return drainState{}, fmt.Errorf("read content search index drain state: %w", err)
		}
		return drainState{}, fmt.Errorf("read content search index drain state: no row")
	}
	var d drainState
	if err := rows.Scan(&d.HasContent, &d.HasWork, &d.HasOpenWork, &d.HasCompletedProjectorWork, &d.HasOpenSharedWork); err != nil {
		return drainState{}, fmt.Errorf("scan content search index drain state: %w", err)
	}
	if err := rows.Err(); err != nil {
		return drainState{}, fmt.Errorf("read content search index drain state: %w", err)
	}
	return d, nil
}
