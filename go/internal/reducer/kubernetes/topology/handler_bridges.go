// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"maps"
	"slices"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// BridgeDependencies groups what the cross-domain bridges need. CrossScope
// and BridgeWriter enable them; with either nil the handler writes
// intra-cluster topology only. ReopenEpochProber and ReopenEpochRecorder keep
// the deferred-maintenance reopen quiet while no bridge target moved; nil
// records nothing, so the next maintenance pass re-opens the item.
type BridgeDependencies struct {
	CrossScope          CrossScopeLookup
	BridgeWriter        BridgeWriter
	ReopenEpochProber   reducercontract.KubernetesTopologyReopenEpochProber
	ReopenEpochRecorder reducercontract.KubernetesTopologyReopenEpochRecorder
}

// BridgeWriter persists and retracts the cross-domain bridges. Upserts MUST
// MATCH both endpoints (a missing target writes nothing). The desired-set
// retract MUST delete, per observed source uid, only this producer's bridges
// whose target is no longer desired, so a same-generation reopen still
// retracts a target that went away or became ambiguous.
// *storage/cypher/kubernetes/topology.GraphWriter implements it.
type BridgeWriter interface {
	WriteKubernetesTopologyBridges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractStaleKubernetesTopologyBridges(ctx context.Context, desired []map[string]any, sources map[string][]string, scopeID, evidenceSource string) error
	RetractStaleKubernetesTopologyBridgesInCluster(ctx context.Context, scopeID, clusterID, generationID, evidenceSource string) error
}

// bridgePlan is the resolved bridge work for one intent, computed before any
// graph write so a failed cross-scope read changes nothing.
type bridgePlan struct {
	enabled bool
	bridges Bridges
	epoch   *reducercontract.KubernetesTopologyReopenEpoch
}

// planBridges probes the reopen epoch and then resolves every bridge. The
// epoch is read first: a target that lands after the probe moves the epoch
// past the recorded value, so the next maintenance pass re-opens the item
// and the bridge is written then.
func (h Handler) planBridges(ctx context.Context, snapshot Snapshot) (bridgePlan, error) {
	// The epoch is probed even with the bridges off: recording it is what
	// keeps the gated maintenance pass from reopening every item every pass.
	var plan bridgePlan
	if h.ReopenEpochProber != nil {
		epoch, err := h.ReopenEpochProber.ProbeKubernetesTopologyReopenEpoch(ctx)
		if err != nil {
			return bridgePlan{}, fmt.Errorf("probe kubernetes topology reopen epoch: %w", err)
		}
		plan.epoch = &epoch
	}
	if h.CrossScope == nil || h.BridgeWriter == nil {
		return plan, nil
	}
	plan.enabled = true
	bridges, err := ResolveBridges(ctx, h.CrossScope, snapshot)
	if err != nil {
		return bridgePlan{}, err
	}
	plan.bridges = bridges
	return plan, nil
}

func (h Handler) writeBridges(ctx context.Context, intent reducercontract.Intent, plan bridgePlan) error {
	if !plan.enabled || len(plan.bridges.Rows) == 0 {
		return nil
	}
	if err := h.BridgeWriter.WriteKubernetesTopologyBridges(ctx, plan.bridges.Rows, intent.ScopeID, intent.GenerationID, EvidenceSource); err != nil {
		return fmt.Errorf("write kubernetes topology bridges: %w", err)
	}
	byType := map[string]int{}
	for _, row := range plan.bridges.Rows {
		byType[rowString(row, "relationship_type")]++
	}
	for _, relType := range slices.Sorted(maps.Keys(byType)) {
		h.recordWrites(ctx, "bridge", relType, byType[relType])
	}
	return nil
}

// retractBridges runs after every upsert. The desired-set retract covers the
// observed sources; a complete snapshot also sweeps prior-generation bridges
// cluster-wide.
func (h Handler) retractBridges(ctx context.Context, intent reducercontract.Intent, plan bridgePlan, clusterID string, complete bool) error {
	if !plan.enabled {
		return nil
	}
	if len(plan.bridges.Sources) > 0 {
		if err := h.BridgeWriter.RetractStaleKubernetesTopologyBridges(ctx, plan.bridges.Rows, plan.bridges.Sources, intent.ScopeID, EvidenceSource); err != nil {
			return fmt.Errorf("retract stale kubernetes topology bridges: %w", err)
		}
	}
	if complete {
		if err := h.BridgeWriter.RetractStaleKubernetesTopologyBridgesInCluster(ctx, intent.ScopeID, clusterID, intent.GenerationID, EvidenceSource); err != nil {
			return fmt.Errorf("retract stale kubernetes topology bridges in cluster: %w", err)
		}
	}
	return nil
}

// recordReopenEpoch stores the probed epoch, fenced on the exact claim, after
// every durable write. A crash before it leaves the previous row, which no
// longer matches, so the item re-opens.
func (h Handler) recordReopenEpoch(ctx context.Context, intent reducercontract.Intent, plan bridgePlan) error {
	if h.ReopenEpochRecorder == nil || intent.ClaimedAt == nil || plan.epoch == nil {
		return nil
	}
	if err := h.ReopenEpochRecorder.RecordKubernetesTopologyReopenEpoch(ctx, intent.IntentID, intent.ClaimedAt.UTC(), *plan.epoch); err != nil {
		return fmt.Errorf("record kubernetes topology reopen epoch: %w", err)
	}
	return nil
}
