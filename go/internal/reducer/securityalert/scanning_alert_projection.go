// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

// ScanningAlertProjector projects one scope generation's Code Scanning and
// Secret Scanning alerts into security_scanning_alerts_current (#12257).
// *supplyreadmodel.Projector implements it.
type ScanningAlertProjector interface {
	ProjectScanningAlerts(ctx context.Context, req supplyreadmodel.ScanningAlertsRequest) (supplyreadmodel.Result, error)
}

// projectScanningAlerts loads and projects the generation's scanning alerts
// once per generation: on the unpartitioned intent, or on partition 0 (the
// one partition that carries include_unscoped_alerts) of a partitioned
// generation. Scanning alerts never join the reconciliation itself.
func (h SecurityAlertReconciliationHandler) projectScanningAlerts(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]factdecode.QuarantinedFact, error) {
	if h.ScanningAlertProjector == nil || (partition.active && !partition.includeUnscopedAlerts) {
		return nil, nil
	}
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, supplyreadmodel.ScanningAlertFactKinds())
	if err != nil {
		return nil, fmt.Errorf("load scanning alert facts: %w", err)
	}
	result, err := h.ScanningAlertProjector.ProjectScanningAlerts(ctx, supplyreadmodel.ScanningAlertsRequest{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: envelopes,
	})
	if err != nil {
		return nil, fmt.Errorf("project scanning alert read model: %w", err)
	}
	return result.Quarantined, nil
}
