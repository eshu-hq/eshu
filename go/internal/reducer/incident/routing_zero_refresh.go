// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"log/slog"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// zeroRefreshGate decides a #12436 zero-refresh intent before the raw
// evidence load. The projector emits one when a complete, non-first
// PagerDuty or terraform_state generation carried no incident-routing or
// incident facts. The gate probes pagerduty_entities_current and
// incidents_current for the scope while the handler holds the scope's
// reducer conflict lease, the only writer of those tables, so the answer is
// stable for the rest of the handler:
//
//   - no prior rows: nothing to prune; return done=true with a succeeded,
//     zero-write result (no load, no read-model write, no graph retract or
//     topology write);
//   - prior rows: return done=false so Handle runs the normal path, which
//     writes complete empty read models, retracts routing graph evidence, and
//     writes the PagerDuty topology with complete=true;
//   - probe error: returned wrapped so the queue retries the intent.
//
// A fact-triggered intent, or a handler wired without a read-model
// projector, returns done=false without probing.
func (h IncidentRoutingMaterializationHandler) zeroRefreshGate(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, bool, error) {
	if !reducercontract.IsZeroRefresh(intent.Payload) || h.ReadModelProjector == nil {
		return reducercontract.Result{}, false, nil
	}
	hasRows, err := h.ReadModelProjector.ScopeHasRows(ctx, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, false, fmt.Errorf("zero-refresh probe pagerduty read models: %w", err)
	}
	outcome := telemetry.ReadModelZeroRefreshOutcomeRefreshed
	if !hasRows {
		outcome = telemetry.ReadModelZeroRefreshOutcomeSkippedNoPriorRows
	}
	h.Instruments.RecordReadModelZeroRefresh(ctx, telemetry.ReadModelZeroRefreshLanePagerDuty, outcome)
	slog.InfoContext(ctx, "read model zero-refresh evaluated",
		"scope_id", intent.ScopeID,
		"generation_id", intent.GenerationID,
		"lane", telemetry.ReadModelZeroRefreshLanePagerDuty,
		"prior_rows", hasRows,
		"outcome", outcome,
	)
	if hasRows {
		return reducercontract.Result{}, false, nil
	}
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainIncidentRoutingMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: "incident routing zero-refresh: no prior pagerduty_entities_current or incidents_current rows for scope; nothing to prune",
		CanonicalWrites: 0,
	}, true, nil
}
