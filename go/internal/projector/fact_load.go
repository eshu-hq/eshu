// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ProjectionFacts aliases the Layer 0 projection facts wrapper specialized for
// internal fact envelopes.
type ProjectionFacts = projectorcontract.ProjectionFacts[facts.Envelope]

// RequiresDeltaUnionForCrossFileCanonical aliases facts.RequiresDeltaUnionForCrossFileCanonical.
var RequiresDeltaUnionForCrossFileCanonical = facts.RequiresDeltaUnionForCrossFileCanonical

type graphRepositoryPresenceChecker interface {
	HasLiveRepository(ctx context.Context, repoID string) (bool, error)
}

type fullUnionFactStore interface {
	LoadProjectionFactsFullUnion(ctx context.Context, work ScopeGenerationWork) (ProjectionFacts, error)
}

// ResolveFastPathGraphFallback reloads work via the full delta chain union
// when loaded used the O(changed) fast path but runner reports that the
// canonical graph does not currently hold the repository.
func ResolveFastPathGraphFallback(
	ctx context.Context,
	work ScopeGenerationWork,
	loaded ProjectionFacts,
	runner ProjectionRunner,
	store FactStore,
	logger *slog.Logger,
) (ProjectionFacts, error) {
	if !loaded.FastPath {
		return loaded, nil
	}
	repoID := strings.TrimSpace(work.Scope.Metadata["repo_id"])
	if repoID == "" {
		return loaded, nil
	}
	checker, ok := runner.(graphRepositoryPresenceChecker)
	if !ok {
		return loaded, nil
	}
	fullStore, ok := store.(fullUnionFactStore)
	if !ok {
		return loaded, nil
	}
	present, err := checker.HasLiveRepository(ctx, repoID)
	if err == nil && present {
		return loaded, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return ProjectionFacts{}, err
		}
		if logger != nil {
			logger.WarnContext(
				ctx,
				"projector delta fast-path graph presence probe failed; falling back to full union",
				slog.String("event_name", "projector.delta_fast_path.graph_probe_fallback"),
				slog.String("scope_id", work.Scope.ScopeID),
				slog.String("generation_id", work.Generation.GenerationID),
				slog.String("repo_id", repoID),
				slog.String("reason", "probe_error"),
				slog.Any("error", err),
			)
		}
	} else if logger != nil {
		logger.InfoContext(
			ctx,
			"projector delta fast-path repository absent from canonical graph; falling back to full union",
			slog.String("event_name", "projector.delta_fast_path.graph_absent_fallback"),
			slog.String("scope_id", work.Scope.ScopeID),
			slog.String("generation_id", work.Generation.GenerationID),
			slog.String("repo_id", repoID),
			slog.String("reason", "repository_absent"),
		)
	}
	return fullStore.LoadProjectionFactsFullUnion(ctx, work)
}

func recordProjectionLoadDuration(ctx context.Context, f ProjectionFacts, instruments *telemetry.Instruments, elapsed time.Duration) {
	if mode := f.EffectiveProjectionMode(); mode != "" && instruments != nil && instruments.ProjectorDeltaProjectionDuration != nil {
		instruments.ProjectorDeltaProjectionDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
			attribute.String("mode", mode),
			attribute.String("stage", telemetry.DeltaProjectionStageLoadFacts),
		))
	}
}

func projectorAckContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), defaultProjectorAckShutdownTimeout)
}

func projectorClaimCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}
