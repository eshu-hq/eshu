// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// BarrierStore is the narrow claim-store seam BarrierStage needs: the
// chunked 2b delete, the lease-guarded barrier stamp and rows_deleted
// ledger, and the phase advance.
type BarrierStore interface {
	DeleteSharedIntentsBatch(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, repoID string, scopeIDs []string, limit int) (sharedDeleted, unroutableDeleted int64, err error)
	StampIntentBarrier(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64) (time.Time, error)
	AddRowsDeleted(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, table string, delta int64) error
	AdvancePhase(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPhase, nextPhase string) error
}

// BarrierStage is steps 2b and 2b' (#10822 S2). Step 2b deletes the
// retired repository's shared intents in bounded chunks and stamps
// intent_barrier_at after the last delete; a resume that deletes nothing
// keeps the existing stamp, so retries never push the barrier forward
// and starve 2b'. Step 2b' then waits until no repo-graph-writer lease
// claimed at or before the barrier remains live, and advances the row to
// graph_retract.
type BarrierStage struct {
	Store                 BarrierStore
	CountPreBarrierLeases func(ctx context.Context, domains []string, barrier time.Time) (int64, BlockingLease, error)
	Domains               []string
	BatchSize             int
	Backoff               time.Duration
	Clock                 clock.Clock
	Instruments           *telemetry.Instruments
	Logger                *slog.Logger
}

// Run executes 2b/2b' at phase barrier. A row at any other phase is a
// no-op, so a resumed attempt never re-runs a completed barrier.
func (s *BarrierStage) Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error {
	if rec.Phase != "barrier" {
		return nil
	}
	if len(rec.GraphScopeIDs) == 0 {
		recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeFailed)
		return missingGraphCapture(rec)
	}
	totalShared, totalUnroutable, err := s.deleteIntents(ctx, rec)
	if err != nil {
		recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeError)
		return err
	}
	if (totalShared > 0 || totalUnroutable > 0) && s.Logger != nil {
		s.Logger.InfoContext(ctx, "repository retirement shared intents deleted",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			slog.Int64("shared_intents_deleted", totalShared),
			slog.Int64("unroutable_intents_deleted", totalUnroutable),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	if totalShared > 0 || totalUnroutable > 0 || rec.IntentBarrierAt.IsZero() {
		stamped, err := s.Store.StampIntentBarrier(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch)
		if err != nil {
			recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeError)
			return fmt.Errorf("retirement barrier stamp %s: %w", rec.RetirementID, err)
		}
		rec.IntentBarrierAt = stamped
		if s.Logger != nil {
			s.Logger.InfoContext(ctx, "repository retirement intent barrier stamped",
				slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
				slog.Int64("shared_intents_deleted", totalShared),
				slog.Int64("unroutable_intents_deleted", totalUnroutable),
				slog.Time("intent_barrier_at", stamped),
				telemetry.PhaseAttr(telemetry.PhaseReduction))
		}
	}
	domains := s.Domains
	if len(domains) == 0 {
		domains = retirement.RetirementBarrierLeaseDomains()
	}
	blocking, oldest, err := s.CountPreBarrierLeases(ctx, domains, rec.IntentBarrierAt)
	if err != nil {
		recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeError)
		return fmt.Errorf("retirement barrier lease wait %s: %w", rec.RetirementID, err)
	}
	if blocking > 0 {
		recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeParked)
		s.logLeaseWait(ctx, rec, blocking, oldest)
		next := stageClock{clock: s.Clock}.now().Add(stageBackoff(s.Backoff))
		return &ParkError{
			Reason: "shared_lease_live", NextAttemptAt: next,
			Detail: fmt.Sprintf("%d pre-barrier leases live (oldest %s/%d held by %s)",
				blocking, oldest.Domain, oldest.PartitionID, oldest.LeaseOwner),
		}
	}
	if err := s.Store.AdvancePhase(ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, "barrier", "graph_retract"); err != nil {
		recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeError)
		return fmt.Errorf("retirement barrier advance %s: %w", rec.RetirementID, err)
	}
	rec.Phase = "graph_retract"
	recordStage(ctx, s.Instruments, StageBarrier, stageOutcomeAdvanced)
	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "repository retirement barrier passed; advanced to graph_retract",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}

// deleteIntents drains both intent tables in chunks, checking the
// attempt context between statements so a lost lease stops the loop, and
// recording each committed chunk in rows_deleted immediately so a mid-loop
// failure or cancellation never under-reports already-deleted rows.
func (s *BarrierStage) deleteIntents(ctx context.Context, rec *pgretirement.ClaimedRetirement) (totalShared, totalUnroutable int64, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, fmt.Errorf("retirement barrier delete %s: %w", rec.RetirementID, err)
		}
		shared, unroutable, err := s.Store.DeleteSharedIntentsBatch(
			ctx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, rec.RepoID, rec.GraphScopeIDs, s.BatchSize)
		if err != nil {
			return 0, 0, fmt.Errorf("retirement barrier delete %s: %w", rec.RetirementID, err)
		}
		if shared == 0 && unroutable == 0 {
			return totalShared, totalUnroutable, nil
		}
		if err := s.recordChunkDeleted(ctx, rec, shared, unroutable); err != nil {
			return 0, 0, err
		}
		totalShared += shared
		totalUnroutable += unroutable
	}
}

// recordChunkDeleted persists one committed 2b chunk in the rows_deleted
// ledger under the lease; the purge phase reads both tables as zero, so
// recording per chunk keeps the ledger exact even across mid-loop retries.
func (s *BarrierStage) recordChunkDeleted(ctx context.Context, rec *pgretirement.ClaimedRetirement, shared, unroutable int64) error {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalWriteBound)
	defer cancel()
	if shared > 0 {
		if err := s.Store.AddRowsDeleted(writeCtx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, "shared_projection_intents", shared); err != nil {
			return fmt.Errorf("retirement barrier rows deleted %s: %w", rec.RetirementID, err)
		}
	}
	if unroutable > 0 {
		if err := s.Store.AddRowsDeleted(writeCtx, rec.RetirementID, rec.LeaseOwner, rec.LeaseEpoch, "shared_projection_unroutable_intents", unroutable); err != nil {
			return fmt.Errorf("retirement barrier rows deleted %s: %w", rec.RetirementID, err)
		}
	}
	return nil
}

func (s *BarrierStage) logLeaseWait(ctx context.Context, rec *pgretirement.ClaimedRetirement, blocking int64, oldest BlockingLease) {
	if s.Logger == nil {
		return
	}
	attrs := []any{
		slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
		slog.Int64("blocking_leases", blocking),
		slog.String("oldest_domain", oldest.Domain), slog.Int("oldest_partition_id", oldest.PartitionID),
		slog.String("oldest_lease_owner", oldest.LeaseOwner),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	}
	if oldest.ClaimedAt != nil {
		attrs = append(attrs, slog.Time("oldest_claimed_at", *oldest.ClaimedAt))
	}
	s.Logger.InfoContext(ctx, "repository retirement barrier waiting on a pre-barrier lease", attrs...)
}

var _ BarrierStore = pgretirement.Store{}
