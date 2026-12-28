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
	// FailureClassMissingGraphCapture fails a tombstone the fence left
	// without captured graph scopes: the stage has nothing truthful to
	// recheck, delete, or retract against.
	FailureClassMissingGraphCapture = "missing_graph_capture"
	// FailureClassQuiesceNotReached fails a tombstone whose scopes hold
	// live generations or actionable reducer rows after the fence: only
	// an operator re-fence can move them.
	FailureClassQuiesceNotReached = "quiesce_not_reached"
)

// QuiesceStore is the narrow phase-advance seam QuiesceStage needs.
type QuiesceStore interface {
	AdvancePhase(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPhase, nextPhase string) error
}

// QuiesceStage is step 2q (#10822 S2): it re-asserts the fence's quiesce
// predicates over the tombstone's captured scopes under the runner lease.
// A live stage lease parks the row blocked until the writer finishes; a
// live generation or actionable reducer row fails it closed, because the
// fence already ran and only a re-fence can move those.
type QuiesceStage struct {
	Store       QuiesceStore
	Reassert    func(ctx context.Context, scopeIDs []string) (QuiesceCounts, error)
	Backoff     time.Duration
	Clock       clock.Clock
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// Run rechecks quiescence at phase fenced/quiesce and advances a quiet
// tombstone to barrier. A row already past quiesce is a no-op, so a
// resumed attempt never re-runs the recheck.
func (s *QuiesceStage) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	switch rec.Phase {
	case "fenced", "quiesce":
	default:
		return nil
	}
	if len(rec.GraphScopeIDs) == 0 {
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeFailed)
		return missingGraphCapture(rec)
	}
	counts, err := s.Reassert(ctx, rec.GraphScopeIDs)
	if err != nil {
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeError)
		return fmt.Errorf("retirement quiesce recheck %s: %w", rec.RetirementID, err)
	}
	clk := stageClock{clock: s.Clock}
	next := clk.now().Add(stageBackoff(s.Backoff))
	switch {
	case counts.LiveProjectorLeases > 0:
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeParked)
		s.logWait(ctx, rec, counts, "projector_lease_live")
		return &ParkError{
			Reason: "projector_lease_live", NextAttemptAt: next,
			Detail: fmt.Sprintf("%d live projector leases", counts.LiveProjectorLeases),
		}
	case counts.LiveReducerLeases > 0:
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeParked)
		s.logWait(ctx, rec, counts, "reducer_lease_live")
		return &ParkError{
			Reason: "reducer_lease_live", NextAttemptAt: next,
			Detail: fmt.Sprintf("%d live reducer leases", counts.LiveReducerLeases),
		}
	case !counts.Quiet():
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeFailed)
		return quiesceNotReached(rec, counts)
	}
	if err := s.Store.AdvancePhase(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, rec.Phase, "barrier"); err != nil {
		recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeError)
		return fmt.Errorf("retirement quiesce advance %s: %w", rec.RetirementID, err)
	}
	rec.Phase = "barrier"
	recordStage(ctx, s.Instruments, StageQuiesce, stageOutcomeAdvanced)
	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "repository retirement scopes quiesced; advanced to barrier",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}

func (s *QuiesceStage) logWait(ctx context.Context, rec *pgretirement.ClaimedRetirement, counts QuiesceCounts, reason string) {
	if s.Logger == nil {
		return
	}
	s.Logger.InfoContext(ctx, "repository retirement quiesce waiting on a live writer lease",
		slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
		slog.String("blocked_reason", reason),
		slog.Int64("live_projector_leases", counts.LiveProjectorLeases),
		slog.Int64("live_reducer_leases", counts.LiveReducerLeases),
		slog.Int64("live_generations", counts.LiveGenerations),
		slog.Int64("actionable_reducer_rows", counts.ActionableReducerRows),
		telemetry.PhaseAttr(telemetry.PhaseReduction))
}

// missingGraphCapture builds the fail-closed outcome both S2 stages share.
func missingGraphCapture(rec *pgretirement.ClaimedRetirement) *FailError {
	details, _ := json.Marshal(map[string]string{"repo_id": rec.RepoID, "phase": rec.Phase})
	return &FailError{
		FailureClass: FailureClassMissingGraphCapture, Details: details,
		Cause: fmt.Errorf("retirement %s carries no captured graph scope ids", rec.RetirementID),
	}
}

func quiesceNotReached(rec *pgretirement.ClaimedRetirement, counts QuiesceCounts) *FailError {
	details, _ := json.Marshal(map[string]int64{
		"live_generations":        counts.LiveGenerations,
		"actionable_reducer_rows": counts.ActionableReducerRows,
		"live_reducer_leases":     counts.LiveReducerLeases,
		"live_projector_leases":   counts.LiveProjectorLeases,
	})
	return &FailError{
		FailureClass: FailureClassQuiesceNotReached, Details: details,
		Cause: fmt.Errorf("retirement %s scopes are not quiesced (see failure details); operator re-fence required", rec.RetirementID),
	}
}

// Compile-time seam check: the claim store satisfies the stage store.
var _ QuiesceStore = pgretirement.Store{}
