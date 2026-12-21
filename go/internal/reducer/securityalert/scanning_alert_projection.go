// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

// ScanningAlertProjector projects one scope generation's Code Scanning and
// Secret Scanning alerts into security_scanning_alerts_current (#12257).
// *supplyreadmodel.Projector implements it.
type ScanningAlertProjector interface {
	ProjectScanningAlerts(ctx context.Context, req supplyreadmodel.ScanningAlertsRequest) (supplyreadmodel.Result, error)
	PurgeRetiredScopeScanningAlerts(ctx context.Context, scopeID, generationID string) (supplyreadmodel.Result, error)
}

// projectScanningAlerts loads and projects the generation's scanning alerts
// once per generation: on the unpartitioned intent, or on partition 0 (the
// one partition that carries include_unscoped_alerts) of a partitioned
// generation. Scanning alerts never join the reconciliation itself.
//
// The projection keys each row by the canonical repository:r_<hex> id the
// read-model queries and scoped repository grants filter on (#12784): it
// hands the projector the graph's fail-closed resolver over the active
// repository catalog whenever an alert or tombstone carries a provider
// repository_id.
func (h SecurityAlertReconciliationHandler) projectScanningAlerts(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
	catalog *alertRepositoryCatalog,
) ([]factdecode.QuarantinedFact, error) {
	if h.ScanningAlertProjector == nil || (partition.active && !partition.includeUnscopedAlerts) {
		return nil, nil
	}
	if reducercontract.IsScopeRetirement(intent.Payload) {
		if _, err := h.ScanningAlertProjector.PurgeRetiredScopeScanningAlerts(ctx, intent.ScopeID, intent.GenerationID); err != nil {
			return nil, fmt.Errorf("purge retired scope scanning alerts: %w", err)
		}
		return nil, nil
	}
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, supplyreadmodel.ScanningAlertFactKinds())
	if err != nil {
		return nil, fmt.Errorf("load scanning alert facts: %w", err)
	}
	resolver, err := h.alertRepositoryResolver(ctx, catalog, hasNonCanonicalScanningRepository(envelopes))
	if err != nil {
		return nil, err
	}
	result, err := h.ScanningAlertProjector.ProjectScanningAlerts(ctx, supplyreadmodel.ScanningAlertsRequest{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: envelopes,
		ResolveRepository: resolver.resolve,
		// The load above is generation-wide (LoadFactsForKinds over the
		// whole scope generation) and this projection runs once per
		// generation, so its coverage aggregation sees every scanning
		// alert and explicit security_alert.scanning_coverage fact of the
		// generation — never one partition's slice. A proven-complete
		// verdict sweeps superseded rows (#12785, #13065), including on
		// literal zero-alert generations carrying complete
		// scanning_coverage facts; generations with zero alerts and no
		// scanning_coverage facts still fail closed without sweeping.
		// Unresolvable-repository rows the fail-closed resolver leaves
		// under raw provider ids are retained by the sweep and counted in
		// the projector's completion log, never guessed or deleted.
		WholeGeneration: true,
	})
	if err != nil {
		return nil, fmt.Errorf("project scanning alert read model: %w", err)
	}
	return result.Quarantined, nil
}

// hasNonCanonicalScanningRepository reports whether a scanning alert, live
// or tombstoned, names a non-canonical repository_id. Unlike the graph, the
// read model keys a tombstone's delete by repository_id, so a tombstone
// needs the catalog as much as a live alert does. Explicit
// security_alert.scanning_coverage facts carry no repository_id and are
// skipped so zero-alert generations avoid an unnecessary repository catalog
// load (#13065).
func hasNonCanonicalScanningRepository(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.FactKind == facts.SecurityAlertScanningCoverageFactKind {
			continue
		}
		if !canonicalRepositoryID(payloadcore.PayloadStr(env.Payload, "repository_id")) {
			return true
		}
	}
	return false
}
