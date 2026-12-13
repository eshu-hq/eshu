// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

// SecurityAlertGraphProjector projects one scope generation's dependency,
// Code Scanning, and Secret Scanning alerts into the Neo4j supply-chain graph
// as metadata-only SecurityAlert nodes (#12258). The graphmodel Projector
// implements it.
type SecurityAlertGraphProjector interface {
	ProjectSecurityAlerts(ctx context.Context, in graphmodel.SecurityAlertInput) (graphmodel.WriteStats, error)
}

// projectSupplyChainAlerts runs the scanning alert read model and the alert
// graph projection, each once per generation: on the unpartitioned intent or
// on partition 0, the one partition that carries include_unscoped_alerts.
// The graph reads the whole generation's alert facts with its own kind load,
// so a partition's repository filter never hides an alert from the graph.
func (h SecurityAlertReconciliationHandler) projectSupplyChainAlerts(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]factdecode.QuarantinedFact, error) {
	quarantined, err := h.projectScanningAlerts(ctx, intent, partition)
	if err != nil {
		return nil, err
	}
	if h.GraphProjector == nil || (partition.active && !partition.includeUnscopedAlerts) {
		return quarantined, nil
	}
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, graphmodel.SecurityAlertFactKinds())
	if err != nil {
		return nil, fmt.Errorf("load security alert graph facts: %w", err)
	}
	if _, err := h.GraphProjector.ProjectSecurityAlerts(ctx, graphmodel.SecurityAlertInput{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: envelopes,
	}); err != nil {
		return nil, fmt.Errorf("project security alert graph: %w", err)
	}
	return quarantined, nil
}
