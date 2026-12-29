// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// BlockedClaimFenceBusy parks a purge inside the takeover safety
	// window. The value is already in the tombstone's blocked_reason
	// CHECK set (migration 207).
	BlockedClaimFenceBusy = "claim_fence_busy"
	// BlockedScopeLockBusy parks a purge whose scope or derive lock a
	// concurrent pass holds; nothing was written.
	BlockedScopeLockBusy = "scope_lock_busy"
	// FailureClassTerminalNotReached fails a purge whose generations
	// went live again after the fence; only a fresh fence can move them.
	FailureClassTerminalNotReached = "terminal_not_reached"
	// FailureClassPurgeGenerationCap fails a purge whose scopes exceed
	// the single-transaction generation bound; retention or a fresh
	// fence must bound the purge before retrying.
	FailureClassPurgeGenerationCap = "purge_generation_cap_exceeded"

	blockedDeriveLockBusy        = "derive_lock_busy"
	blockedTerminalNotReached    = "terminal_not_reached"
	blockedGenerationCapExceeded = "purge_generation_cap_exceeded"
	defaultTakeoverSafetyWindow  = DefaultMaxGraphStatementTimeout
)

// ClaimedPurger is the narrow purge seam the purge stage needs. The
// wiring layer adapts storage/postgres RetirementPurger to it, so this
// package never imports the parent postgres package.
type ClaimedPurger interface {
	PurgeClaimedRetirement(ctx context.Context, req ClaimedPurgeRequest) (ClaimedPurgeResult, error)
}

// PurgeStage is step 2e/finalize (#10822 S4): the lease-guarded
// single-transaction Postgres purge that completes the tombstone. It
// runs only at phase purge, after a clean 2z census. The purge adapter
// deletes the scope rows and leftovers, prunes the post-census
// taint/interproc ledgers, and finalizes state complete / phase done in
// the same transaction, additively merging rows_deleted over the counts
// prior stages committed.
type PurgeStage struct {
	Purger ClaimedPurger
	// SafetyWindow is the takeover safety window: no finalize until
	// this long after a takeover, so a graph statement the stale owner
	// launched just before losing its lease (bounded by
	// DefaultMaxGraphStatementTimeout) has drained before the purge
	// deletes the Postgres truth it could still be retracting from.
	// Zero selects DefaultMaxGraphStatementTimeout (30s).
	SafetyWindow time.Duration
	Backoff      time.Duration
	Clock        clock.Clock
	Instruments  *telemetry.Instruments
	Logger       *slog.Logger
}

func (s *PurgeStage) safetyWindow() time.Duration {
	if s.SafetyWindow <= 0 {
		return defaultTakeoverSafetyWindow
	}
	return s.SafetyWindow
}

// stopsHeartbeatBeforeRun asks RunOnce to stop the background heartbeat
// goroutine and perform one synchronous lease renewal right before the
// purge transaction runs, so no background heartbeat can contend on the
// tombstone's FOR UPDATE lock or emit a spurious lease_lost after commit.
func (s *PurgeStage) stopsHeartbeatBeforeRun(phase string) bool {
	return phase == "purge"
}

// Run purges and finalizes a tombstone at phase purge. A row at any
// other phase is a no-op. Inside the takeover safety window the stage
// parks claim_fence_busy until the window passes; a lock-busy purge
// parks scope_lock_busy at the backoff; live generations and over-bound
// generation counts fail closed; completion moves the in-memory record to
// complete/done so RunOnce stops without parking it back to pending.
func (s *PurgeStage) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	if rec.Phase != "purge" {
		return nil
	}
	if s.Purger == nil {
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeError)
		return fmt.Errorf("retirement purge %s: stage is not wired (purger is required)", rec.RetirementID)
	}
	now := stageClock{clock: s.Clock}.now()
	if !rec.TakeoverAt.IsZero() {
		safeAt := rec.TakeoverAt.Add(s.safetyWindow())
		if now.Before(safeAt) {
			recordStage(ctx, s.Instruments, StagePurge, stageOutcomeParked)
			if s.Logger != nil {
				s.Logger.InfoContext(ctx, "repository retirement purge inside takeover safety window; parking",
					slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
					slog.Time("takeover_at", rec.TakeoverAt), slog.Time("safe_at", safeAt),
					telemetry.PhaseAttr(telemetry.PhaseReduction))
			}
			return &ParkError{
				Reason:        BlockedClaimFenceBusy,
				NextAttemptAt: safeAt,
				Detail: fmt.Sprintf("takeover at %s; finalize is unsafe until %s",
					rec.TakeoverAt.Format(time.RFC3339), safeAt.Format(time.RFC3339)),
			}
		}
	}
	// Forward the live context deadline (which Runner advances on every
	// Heartbeat renewal via leaseDeadlineContext.Extend) instead of the
	// initial claim-time rec.ClaimUntil, which may have expired during
	// earlier stages.
	claimUntil := rec.ClaimUntil
	if deadline, ok := ctx.Deadline(); ok {
		claimUntil = deadline
	}
	result, err := s.Purger.PurgeClaimedRetirement(ctx, ClaimedPurgeRequest{
		RetirementID: rec.RetirementID,
		LeaseOwner:   rec.LeaseOwner,
		LeaseEpoch:   rec.LeaseEpoch,
		ClaimUntil:   claimUntil,
	})
	if err != nil {
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeError)
		return fmt.Errorf("retirement purge %s: %w", rec.RetirementID, err)
	}
	if result.Completed {
		rec.State = "complete"
		rec.Phase = "done"
		if result.RowsDeleted != nil {
			rec.RowsDeleted = result.RowsDeleted
		}
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeAdvanced)
		if s.Logger != nil {
			s.Logger.InfoContext(ctx, "repository retirement purge finalized the tombstone",
				slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
				slog.Int("generations_purged", result.GenerationsPurged),
				slog.Int64("scopes_deleted", result.ScopesDeleted),
				slog.Int64("taint_nodes_pruned", result.TaintNodesPruned),
				slog.Int64("interproc_edges_pruned", result.InterprocEdgesPruned),
				telemetry.PhaseAttr(telemetry.PhaseReduction))
		}
		return nil
	}
	switch result.BlockedReason {
	case BlockedScopeLockBusy, blockedDeriveLockBusy:
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeParked)
		return &ParkError{
			Reason:        BlockedScopeLockBusy,
			NextAttemptAt: now.Add(stageBackoff(s.Backoff)),
			Detail:        "purge lock busy (" + result.BlockedReason + "); nothing was written",
		}
	case blockedTerminalNotReached:
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeFailed)
		details, _ := json.Marshal(map[string]string{"blocking_statuses": result.BlockingStatuses})
		return &FailError{
			FailureClass: FailureClassTerminalNotReached,
			Details:      details,
			Cause: fmt.Errorf("retirement %s generations still live at purge (%s); a new fence must move them",
				rec.RetirementID, result.BlockingStatuses),
		}
	case blockedGenerationCapExceeded:
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeFailed)
		details, _ := json.Marshal(map[string]string{"detail": result.BlockedDetail})
		return &FailError{
			FailureClass: FailureClassPurgeGenerationCap,
			Details:      details,
			Cause: fmt.Errorf("retirement %s purge generation bound exceeded: %s",
				rec.RetirementID, result.BlockedDetail),
		}
	default:
		recordStage(ctx, s.Instruments, StagePurge, stageOutcomeError)
		return fmt.Errorf("retirement purge %s: purger reported neither completion nor a known blocked reason (%q)",
			rec.RetirementID, result.BlockedReason)
	}
}
