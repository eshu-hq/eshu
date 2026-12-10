// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"
	"log/slog"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// zeroRefreshGate decides a #12436 zero-refresh intent before any fact load.
// The projector emits one when a complete, non-first generation of an
// eligible collector carried no observability.* facts. The gate probes
// observability_assets_current for the scope while the handler holds the
// scope's reducer conflict lease, the only writer of that table, so the
// answer is stable for the rest of the handler:
//
//   - no prior rows: nothing to prune; return done=true with a succeeded,
//     zero-write result (no fact load, no read-model write, no graph call);
//   - prior rows: return done=false so Handle runs the normal path, which
//     writes a complete empty generation (pruning the read model) and
//     retracts the observability topology with complete=true;
//   - probe error: returned wrapped so the queue retries the intent.
//
// A fact-triggered intent, or a handler wired without an assets projector,
// returns done=false without probing; the latter keeps the normal path so a
// graph-only deployment still converges its topology.
func (h ObservabilityCoverageCorrelationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, bool, error) {
	if !reducercontract.IsZeroRefresh(intent.Payload) || h.AssetsProjector == nil {
		return reducercontract.Result{}, false, nil
	}
	hasRows, err := h.AssetsProjector.ScopeHasRows(ctx, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, false, fmt.Errorf("zero-refresh probe observability_assets_current: %w", err)
	}
	outcome := telemetry.ReadModelZeroRefreshOutcomeRefreshed
	if !hasRows {
		outcome = telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows
	}
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLaneObservabilityAssets, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("lane", telemetry.ReadModelZeroRefreshLaneObservabilityAssets),
		slog.Bool("prior_rows", hasRows),
		slog.String("outcome", outcome),
	)
	if hasRows {
		return reducercontract.Result{}, false, nil
	}
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainObservabilityCoverageCorrelation,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: "observability zero-refresh: no prior observability_assets_current rows for scope; nothing to prune",
		CanonicalWrites: 0,
	}, true, nil
}
