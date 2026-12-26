// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

type stubReconcileBaselineResolver struct {
	state     scope.FullReconcileState
	uncovered []scope.UncoveredProjectionWriter
}

func (s stubReconcileBaselineResolver) DeltaSyncBaseline(context.Context, string) (scope.DeltaSyncBaseline, error) {
	return scope.DeltaSyncBaseline{}, nil
}

func (s stubReconcileBaselineResolver) FullReconcileState(context.Context, string) (scope.FullReconcileState, error) {
	return s.state, nil
}

func (s stubReconcileBaselineResolver) UncoveredProjectionWriters(context.Context, string) ([]scope.UncoveredProjectionWriter, error) {
	return s.uncovered, nil
}

func TestReconcileSweepDecisionHonorsWatermarksAndGraphDirty(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 24, 12, 0, 0, 0, time.UTC)
	fresh := stubReconcileBaselineResolver{
		state: scope.FullReconcileState{
			HasProjectedFull:    true,
			LastProjectedFullAt: now.Add(-2 * time.Hour),
			LastStoredFullAt:    now.Add(-2 * time.Hour),
		},
	}

	if due, reason := ReconcileSweepDecision(context.Background(), nil, 24*time.Hour, time.Time{}, time.Time{}, now, "scope-1", nil); due || reason != "" {
		t.Fatalf("nil resolver = (%v, %q), want (false, \"\")", due, reason)
	}
	if due, reason := ReconcileSweepDecision(context.Background(), fresh, 0, time.Time{}, time.Time{}, now, "scope-1", nil); due || reason != "" {
		t.Fatalf("disabled sweep without watermark = (%v, %q), want (false, \"\")", due, reason)
	}
	if due, reason := ReconcileSweepDecision(context.Background(), fresh, 24*time.Hour, time.Time{}, time.Time{}, now, "scope-1", nil); due || reason != reconcileReasonFresh {
		t.Fatalf("fresh scope = (%v, %q), want (false, %q)", due, reason, reconcileReasonFresh)
	}
	if due, reason := ReconcileSweepDecision(context.Background(), fresh, 0, now.Add(-time.Hour), time.Time{}, now, "scope-1", nil); !due || reason != reconcileReasonReindexRequested {
		t.Fatalf("fleet reindex watermark = (%v, %q), want (true, %q)", due, reason, reconcileReasonReindexRequested)
	}
	if due, reason := ReconcileSweepDecision(context.Background(), fresh, 0, time.Time{}, now.Add(-time.Hour), now, "scope-1", nil); !due || reason != reconcileReasonRepositoryReindexRequested {
		t.Fatalf("repository reindex watermark = (%v, %q), want (true, %q)", due, reason, reconcileReasonRepositoryReindexRequested)
	}

	dirty := stubReconcileBaselineResolver{
		state:     fresh.state,
		uncovered: []scope.UncoveredProjectionWriter{{GenerationID: "gen-dirty"}},
	}
	if due, reason := ReconcileSweepDecision(context.Background(), dirty, 24*time.Hour, time.Time{}, time.Time{}, now, "scope-1", nil); !due || reason != reconcileReasonGraphDirty {
		t.Fatalf("graph dirty scope = (%v, %q), want (true, %q)", due, reason, reconcileReasonGraphDirty)
	}
}

func TestReconcileSweepDecisionAtHeadHoldsAtPendingRemoteHead(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 24, 12, 0, 0, 0, time.UTC)
	watermark := now.Add(-time.Hour)
	resolver := stubReconcileBaselineResolver{
		state: scope.FullReconcileState{
			HasProjectedFull:          true,
			LastProjectedFullAt:       now.Add(-48 * time.Hour),
			LastStoredFullAt:          now.Add(-48 * time.Hour),
			HasLatestFull:             true,
			LatestFullProjected:       false,
			LatestFullStatus:          scope.GenerationStatusPending,
			LatestFullAt:              now.Add(-30 * time.Hour),
			LatestFullWorkLive:        true,
			LatestFullSourceCommitSHA: "samesha",
		},
	}

	if due, reason := ReconcileSweepDecisionAtHead(context.Background(), resolver, 0, watermark, time.Time{}, now, "scope-1", "samesha", nil); due || reason != reconcileReasonInFlightExpiredHeld {
		t.Fatalf("ReconcileSweepDecisionAtHead(samesha) = (%v, %q), want (false, %q)", due, reason, reconcileReasonInFlightExpiredHeld)
	}
	if due, reason := ReconcileSweepDecisionAtHead(context.Background(), resolver, 0, watermark, time.Time{}, now, "scope-1", "othersha", nil); !due || reason != reconcileReasonReindexRequested {
		t.Fatalf("ReconcileSweepDecisionAtHead(othersha) = (%v, %q), want (true, %q)", due, reason, reconcileReasonReindexRequested)
	}
	if due, reason := ReconcileSweepDecision(context.Background(), resolver, 0, watermark, time.Time{}, now, "scope-1", nil); !due || reason != reconcileReasonReindexRequested {
		t.Fatalf("ReconcileSweepDecision() = (%v, %q), want (true, %q)", due, reason, reconcileReasonReindexRequested)
	}
}
