// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// RepoDependencyProjectionEpoch is the graph-write projection epoch stamped
// onto completed repo_dependency shared_projection_intents rows. Bump it
// whenever repo-dependency Cypher/graph-write semantics change without
// altering upstream intent payloads so RepoDependencyProjectionRunner
// automatically re-projects completed acceptance units after upgrade.
//
// Version history:
//   - 0: pre-#13825 hardcoded "Runtime services list declares repository dependency" Cypher reason.
//   - 1: #13825 (#13670) parameterized evidence-derived rel.reason Cypher templates.
const RepoDependencyProjectionEpoch = 1

const defaultRepoDependencyStaleEpochReopenBatch = 16

// RepoDependencyEpochCompleter is an optional extension implemented by
// PostgreSQL intent stores to stamp projection_epoch alongside completed_at.
type RepoDependencyEpochCompleter interface {
	MarkIntentsCompletedWithEpoch(
		ctx context.Context,
		intentIDs []string,
		completedAt time.Time,
		projectionEpoch int,
	) (int64, error)
}

// RepoDependencyStaleEpochReopener is an optional extension implemented by
// PostgreSQL intent stores to reopen a bounded batch of active completed
// repo_dependency acceptance units whose projection_epoch lags behind the
// runner's current RepoDependencyProjectionEpoch.
type RepoDependencyStaleEpochReopener interface {
	ReopenStaleEpochIntents(
		ctx context.Context,
		domain string,
		targetEpoch int,
		limit int,
		now time.Time,
	) (reopenedUnits int, stampedInactiveRows int, err error)
}

func (r *RepoDependencyProjectionRunner) markAcceptanceIntentsCompleted(
	ctx context.Context,
	reader RepoDependencyProjectionIntentReader,
	intentIDs []string,
	completedAt time.Time,
) (int64, error) {
	if r.ProjectionEpoch > 0 {
		if completer, ok := reader.(RepoDependencyEpochCompleter); ok {
			affected, err := completer.MarkIntentsCompletedWithEpoch(ctx, intentIDs, completedAt, r.ProjectionEpoch)
			if err != nil {
				return 0, fmt.Errorf("mark intents completed at epoch %d: %w", r.ProjectionEpoch, err)
			}
			return affected, nil
		}
	}
	affected, err := reader.MarkIntentsCompleted(ctx, intentIDs, completedAt)
	if err != nil {
		return 0, fmt.Errorf("mark intents completed: %w", err)
	}
	return affected, nil
}

func (r *RepoDependencyProjectionRunner) reopenStaleEpochWork(
	ctx context.Context,
	now time.Time,
) (int, error) {
	if r.ProjectionEpoch <= 0 || r.StaleEpochReopener == nil || r.Config.partitionID() != 0 {
		return 0, nil
	}
	reopenedUnits, stampedInactive, err := r.StaleEpochReopener.ReopenStaleEpochIntents(
		ctx,
		reducercontract.DomainRepoDependency,
		r.ProjectionEpoch,
		defaultRepoDependencyStaleEpochReopenBatch,
		now,
	)
	if err != nil {
		return 0, fmt.Errorf("reopen stale-epoch repo dependency intents at epoch %d: %w", r.ProjectionEpoch, err)
	}
	if (reopenedUnits > 0 || stampedInactive > 0) && r.Logger != nil {
		r.Logger.InfoContext(
			ctx,
			"repo dependency projection epoch backfill processed stale intents",
			slog.String("runner", "repo_dependency_projection"),
			log.Domain(reducercontract.DomainRepoDependency),
			slog.Int("target_epoch", r.ProjectionEpoch),
			slog.Int("reopened_units", reopenedUnits),
			slog.Int("stamped_inactive_rows", stampedInactive),
			telemetry.PhaseAttr(telemetry.PhaseShared),
		)
	}
	return reopenedUnits + stampedInactive, nil
}
