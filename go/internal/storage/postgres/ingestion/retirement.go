// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// commitRefusalRepositoryRetiring is the collector.CommitRefusal reason of a
// commit the retirement gate refused (#10037). It equals the outcome the
// logRetirementRefusal line carries.
const commitRefusalRepositoryRetiring = "repository_retiring"

// applyScopeGateOutcome applies the folded retirement marker gate's answer
// inside the commit transaction (#7766). It reports admitted: true means
// the commit proceeds; false means the commit was refused and fully wound
// down (rolled back, stream drained, WARN logged), so the caller returns
// nil on the finalized-skip path. A refused commit is not a commit
// failure.
func (s IngestionStore) applyScopeGateOutcome(
	ctx context.Context,
	tx db.Transaction,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	gateOutcome ScopeGateOutcome,
	retirementID string,
	factStream <-chan facts.Envelope,
	factStreamErr func() error,
	transactionClosed *bool,
) (bool, error) {
	switch gateOutcome {
	case ScopeGateRefusedRetiring, ScopeGateRefusedRetired:
		// An open tombstone covers the repository: non-complete for a
		// retiring scope, complete for a retired derived parent. Roll
		// back before draining the stream, so no fact, generation, or
		// projector work from the refused commit can land.
		outcome := derivedCommitOutcomeRetiring
		if gateOutcome == ScopeGateRefusedRetired {
			outcome = derivedCommitOutcomeRetired
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			return false, fmt.Errorf("rollback retiring scope commit: %w", rollbackErr)
		}
		*transactionClosed = true
		if streamErr := drainFactsAndCheckStream(factStream, factStreamErr); streamErr != nil {
			return false, fmt.Errorf("read refused retiring scope stream: %w", streamErr)
		}
		collector.MarkCommitRefused(ctx, collector.CommitRefusal{Reason: commitRefusalRepositoryRetiring})
		s.logRetirementRefusal(ctx, scopeValue, generation, outcome)
		return false, nil
	case ScopeGateReadmitted:
		// The open tombstone is complete: this commit re-admits the
		// repository as a fresh first generation. The stamp lands in the
		// same transaction, so a rollback undoes both. Concurrent
		// re-admitting commits serialize on the row; only the winner
		// logs.
		stamped, err := pgshared.StampRetirementReadmitted(ctx, tx, retirementID, s.now())
		if err != nil {
			return false, fmt.Errorf("stamp retirement readmission: %w", err)
		}
		if stamped {
			s.logRetirementReadmission(ctx, scopeValue, generation, retirementID)
		}
		return true, nil
	default:
		return true, nil
	}
}

// logRetirementRefusal emits the operator WARN for a commit the folded
// retirement marker gate refused (#7766, #10054). The refusal returns nil on
// the finalized-skip path, so this log is the signal a retiring or retired
// repository stopped ingesting. The outcome matches the refused-commit
// counter: retiring for an open non-complete tombstone, retired for a
// complete tombstone over a derived scope's parent. Writer attribution
// (collector, webhook, backfill, recover, reindex) lands with the
// ingest-refusals counter wiring; the commit boundary does not know its
// writer.
func (s IngestionStore) logRetirementRefusal(
	ctx context.Context,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	outcome string,
) {
	if s.Logger == nil {
		return
	}
	s.Logger.WarnContext(ctx, "repository ingest refused: "+outcome,
		slog.String("scope_id", scopeValue.ScopeID),
		slog.String("repo_id", retirementRepoKey(scopeValue)),
		slog.String("generation_id", generation.GenerationID),
		slog.String("outcome", "repository_"+outcome),
		telemetry.PhaseAttr(telemetry.PhaseEmission),
	)
}

// logRetirementReadmission emits the operator WARN for a commit that
// re-admitted a retired repository as a fresh first generation (#7766).
// Only the commit that wins the readmitted_at stamp logs.
func (s IngestionStore) logRetirementReadmission(
	ctx context.Context,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	retirementID string,
) {
	if s.Logger == nil {
		return
	}
	s.Logger.WarnContext(ctx, "repository readmitted after retirement",
		slog.String("scope_id", scopeValue.ScopeID),
		slog.String("repo_id", scopeValue.PartitionKey),
		slog.String("generation_id", generation.GenerationID),
		slog.String("retirement_id", retirementID),
		slog.String("outcome", "readmitted_after_retirement"),
		telemetry.PhaseAttr(telemetry.PhaseEmission),
	)
}
