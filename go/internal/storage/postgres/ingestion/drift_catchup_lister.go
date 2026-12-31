// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// defaultCatchUpListLimit is the fallback bound
// ListActiveStateSnapshotScopes applies when a caller passes a non-positive
// limit, mirroring projector.ConfigStateDriftCatchUpSweeper's own default
// (issue #5593) so a misconfigured caller still gets a bounded scan instead
// of an unbounded one or a Postgres error from `LIMIT 0`/negative.
const defaultCatchUpListLimit = 500

// ListActiveStateSnapshotScopesLimitedQuery lists active state_snapshot
// scopes for the reducer's recurring catch-up sweep using keyset pagination
// (`scope_id > $1`), bounded by $2 (#5593, #12322).
//
// Filters on scope_kind (an indexed equality), NOT
// `scope_id LIKE 'state_snapshot:%'` the way listActiveStateSnapshotScopesQuery
// (drift_enqueue.go, the one-shot bootstrap Phase 3.5 sweep) does. The two
// queries still scan the SAME active set -- NewTerraformStateSnapshotScope
// (go/internal/scope/tfstate.go) sets ScopeID to the "state_snapshot:..."
// prefix and ScopeKind to scope.KindStateSnapshot in the same struct
// literal, so every row either predicate matches also matches the other,
// for every scope this codebase writes today -- but this query runs
// forever on a fixed interval from the steady-state reducer, not once from
// a one-shot bootstrap pass, so its predicate must be servable by an
// equality-indexed partial index rather than relying on the LIKE-prefix
// fallback plan bootstrap's unbounded, LIMIT-free version safely gets away
// with. Measured: the LIKE-based shape forced a near-full ingestion_scopes_pkey
// scan (~76 ms at 500K rows, ~506 ms at 2M rows, growing with total corpus
// size); the scope_kind equality shape, backed by
// ingestion_scopes_active_state_snapshot_idx (migration 091), stays flat at
// ~0.6-1.2 ms regardless of total corpus size. See
// (#5593) for
// the full EXPLAIN (ANALYZE, BUFFERS) ladder.
//
// scope_kind is INLINED as a SQL literal here, NOT bound as a query
// parameter -- a review finding (issue #5593): this lister only ever targets
// one scope_kind (there is exactly one production caller,
// projector.ConfigStateDriftCatchUpSweeper.RunOnce, and it never varies the
// value), so there is no reason to bind it. Postgres cannot statically prove
// a bound `scope_kind = $1` satisfies the partial index's
// `WHERE scope_kind = 'state_snapshot'` predicate once a forced generic plan
// is in play -- measured: a forced generic plan fell back to a full
// ingestion_scopes_pkey scan, ~296 ms at 2M rows, silently reproducing the
// exact regression this migration exists to fix. Inlining the literal
// removes that failure mode instead of documenting and hoping the planner's
// custom-plan heuristic never changes (data skew, a Postgres version change,
// or a connection pooler configured with plan_cache_mode=force_generic_plan
// could all trigger it). Built via fmt.Sprintf from scope.KindStateSnapshot,
// not copy-pasted, so a rename of that constant cannot silently desync the
// SQL literal from the Go value it names -- see
// TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes
// for the regression proof. See the evidence doc's "Plan-mode proof" section
// for the full generic-plan measurement.
var ListActiveStateSnapshotScopesLimitedQuery = fmt.Sprintf(`
SELECT scope_id, active_generation_id
FROM ingestion_scopes
WHERE scope_kind = '%s' AND active_generation_id IS NOT NULL
  AND scope_id > $1
ORDER BY scope_id ASC
LIMIT $2
`, scope.KindStateSnapshot)

// ListActiveStateSnapshotScopes implements
// projector.ActiveStateSnapshotScopeLister for
// projector.ConfigStateDriftCatchUpSweeper (issues #5593, #12322): it lists
// up to `limit` active state_snapshot:* scopes strictly after `afterScopeID`
// (empty string starts from the beginning) in ascending scope_id order, the
// same active set listActiveStateSnapshotScopes (bootstrap Phase 3.5) scans,
// so the reducer's periodic catch-up sweep converges every active generation
// across ticks without starving scopes beyond the first page.
func (s IngestionStore) ListActiveStateSnapshotScopes(ctx context.Context, afterScopeID string, limit int) ([]projector.PendingConfigStateDriftScope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("ingestion store db is required")
	}
	if limit <= 0 {
		limit = defaultCatchUpListLimit
	}

	rows, err := s.database.QueryContext(ctx, ListActiveStateSnapshotScopesLimitedQuery, afterScopeID, limit)
	if err != nil {
		return nil, fmt.Errorf("list active state_snapshot scopes for catch-up sweep: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var scopes []projector.PendingConfigStateDriftScope
	for rows.Next() {
		var scopeID string
		var generationID string
		if err := rows.Scan(&scopeID, &generationID); err != nil {
			return nil, fmt.Errorf("scan active state_snapshot scope for catch-up sweep: %w", err)
		}
		scopeID = strings.TrimSpace(scopeID)
		generationID = strings.TrimSpace(generationID)
		if scopeID == "" || generationID == "" {
			continue
		}
		scopes = append(scopes, projector.PendingConfigStateDriftScope{
			ScopeID:      scopeID,
			GenerationID: generationID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active state_snapshot scopes for catch-up sweep: %w", err)
	}
	return scopes, nil
}

// RepoReopenPendingDrainer implements projector.PendingRepoReopenDrainer
// (#12248 Wave 2A): it claims due config_state_drift_repo_reopen_pending
// rows and retries each through the repository trigger. A claimed row whose
// scope no longer exists or whose active generation moved on is cleared as
// superseded without triggering; a claimed row whose retry succeeds is
// cleared as recovered; a claimed row whose retry still fails keeps the
// backed-off next_retry_at the claim stamped and only refreshes last_error,
// so the next sweep retries it on schedule. Rows are never dropped
// silently: every outcome is either retried with backoff or cleared by a
// fence the tests pin.
//
// The claim holds no row lock across the trigger call -- the claim is one
// short UPDATE...RETURNING statement, and each retry runs after it returns,
// so a slow trigger never blocks a concurrent sweeper's claim (FOR UPDATE
// SKIP LOCKED keeps concurrent claims disjoint).
type RepoReopenPendingDrainer struct {
	Database db.ExecQueryer
	Trigger  projectorqueue.ConfigStateDriftRepositoryTrigger
	// Instruments records operator-facing retry telemetry. Nil is safe
	// (no-op) so callers that do not wire it keep working.
	Instruments *telemetry.Instruments
}

// DrainPendingRepoReopens claims up to limit due pending repo reopen
// markers and settles each one, returning per-outcome counts. A nil
// Database or Trigger is a pure no-op. Only the claim itself can fail the
// call; per-row retry failures land in counts.Failed with the row's backoff
// restamped, never as an error.
func (d RepoReopenPendingDrainer) DrainPendingRepoReopens(ctx context.Context, limit int) (projector.PendingRepoReopenDrainCounts, error) {
	var counts projector.PendingRepoReopenDrainCounts
	if d.Database == nil || d.Trigger == nil {
		return counts, nil
	}
	claimed, err := tfstate.ClaimDuePendingRepoReopens(ctx, d.Database, limit)
	if err != nil {
		return counts, fmt.Errorf("claim due pending config_state_drift repo reopens: %w", err)
	}
	counts.Claimed = len(claimed)
	for _, pending := range claimed {
		if ctx.Err() != nil {
			break
		}
		switch d.retryOnePendingRepoReopen(ctx, pending) {
		case pendingRepoReopenRecovered:
			counts.Recovered++
		case pendingRepoReopenSuperseded:
			counts.Superseded++
		default:
			counts.Failed++
		}
	}
	return counts, nil
}

// pendingRepoReopenOutcome is one claimed marker's settlement.
type pendingRepoReopenOutcome int

const (
	pendingRepoReopenFailed pendingRepoReopenOutcome = iota
	pendingRepoReopenRecovered
	pendingRepoReopenSuperseded
)

// retryOnePendingRepoReopen settles one claimed pending marker: superseded
// rows are cleared without triggering, active rows are retried through the
// repository trigger, and every failure is logged at ERROR level with the
// scope, generation, and attempt count that identify the stuck reopen.
func (d RepoReopenPendingDrainer) retryOnePendingRepoReopen(ctx context.Context, pending tfstate.PendingRepoReopen) pendingRepoReopenOutcome {
	activeGenID, active, err := tfstate.ReadRepoActiveGeneration(ctx, d.Database, pending.ScopeID)
	if err != nil {
		d.recordPendingRepoReopenRetryFailure(ctx, pending, err)
		return pendingRepoReopenFailed
	}
	if !active || activeGenID != pending.GenerationID {
		if err := tfstate.ClearPendingRepoReopen(ctx, d.Database, pending.ScopeID, pending.GenerationID); err != nil {
			slog.ErrorContext(
				ctx, "config state drift pending repo reopen superseded clear failed",
				"scope_id", pending.ScopeID,
				"generation_id", pending.GenerationID,
				"attempt_count", pending.AttemptCount,
				"error", err,
			)
			return pendingRepoReopenFailed
		}
		return pendingRepoReopenSuperseded
	}
	if err := d.Trigger.TriggerConfigStateDriftForRepository(ctx, pending.ScopeID, pending.GenerationID); err != nil {
		d.recordPendingRepoReopenRetryFailure(ctx, pending, err)
		return pendingRepoReopenFailed
	}
	if err := tfstate.ClearPendingRepoReopen(ctx, d.Database, pending.ScopeID, pending.GenerationID); err != nil {
		slog.ErrorContext(
			ctx, "config state drift pending repo reopen clear after success failed",
			"scope_id", pending.ScopeID,
			"generation_id", pending.GenerationID,
			"attempt_count", pending.AttemptCount,
			"error", err,
		)
		return pendingRepoReopenFailed
	}
	return pendingRepoReopenRecovered
}

// recordPendingRepoReopenRetryFailure refreshes a still-failing marker's
// last_error (the claim already restamped its backoff), logs the failure at
// ERROR level, and advances the shared runtime-trigger failure counter so a
// systematically failing repository is visible on a dashboard.
func (d RepoReopenPendingDrainer) recordPendingRepoReopenRetryFailure(ctx context.Context, pending tfstate.PendingRepoReopen, retryErr error) {
	if err := tfstate.UpdatePendingRepoReopenError(ctx, d.Database, pending.ScopeID, pending.GenerationID, retryErr.Error()); err != nil {
		slog.ErrorContext(
			ctx, "config state drift pending repo reopen retry failed and last_error update failed",
			"scope_id", pending.ScopeID,
			"generation_id", pending.GenerationID,
			"attempt_count", pending.AttemptCount,
			"retry_error", retryErr,
			"update_error", err,
		)
	} else {
		slog.ErrorContext(
			ctx, "config state drift pending repo reopen retry failed",
			"scope_id", pending.ScopeID,
			"generation_id", pending.GenerationID,
			"attempt_count", pending.AttemptCount,
			"error", retryErr,
		)
	}
	if d.Instruments != nil && d.Instruments.ConfigStateDriftRuntimeTriggerFailures != nil {
		d.Instruments.ConfigStateDriftRuntimeTriggerFailures.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrOutcome("trigger_error"),
		))
	}
}
