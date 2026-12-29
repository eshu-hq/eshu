// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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
	// OwnershipWriter persists the derived owning repository per live
	// object (#13488). Nil skips both the ownership write and its retract.
	OwnershipWriter OwnershipWriter
}

// OwnershipWriter persists one cluster generation's ownership rows;
// *storage/postgres/kubernetes.Store implements it.
type OwnershipWriter interface {
	ReplaceClusterOwnership(ctx context.Context, write k8sstore.OwnershipGenerationWrite) (k8sstore.OwnershipWriteResult, error)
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

// writeOwnership persists this generation's ownership rows after the bridge
// writes and retracts, so the rows always describe graph truth that is
// already committed. Bridges off or a nil writer skips write and retract
// alike. A non-complete snapshot resolves its single cluster from the
// payload, then from the observed workloads, applications, and ownership
// rows; an empty or mixed cluster set skips cleanly (logged) instead of
// failing the intra-cluster topology that already committed. The bool
// reports whether the writer was called.
func (h Handler) writeOwnership(ctx context.Context, intent reducercontract.Intent, plan bridgePlan, snapshot Snapshot, clusterID string, complete bool) (k8sstore.OwnershipWriteResult, bool, error) {
	if !plan.enabled || h.OwnershipWriter == nil {
		return k8sstore.OwnershipWriteResult{}, false, nil
	}
	effective := clusterID
	if !complete {
		effective = ownershipCluster(intent, snapshot, plan)
		if effective == "" {
			slog.WarnContext(ctx, "kubernetes topology ownership skipped: no single cluster for non-complete snapshot",
				slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
				slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			)
			return k8sstore.OwnershipWriteResult{}, false, nil
		}
	}
	var rows []k8sstore.OwnershipRow
	for _, row := range plan.bridges.Ownership {
		if row.ClusterID == effective {
			rows = append(rows, row)
		}
	}
	observed := append([]string(nil), plan.bridges.Sources[workloadLabel]...)
	observed = append(observed, plan.bridges.Sources[gitOpsApplicationLabel]...)
	result, err := h.OwnershipWriter.ReplaceClusterOwnership(ctx, k8sstore.OwnershipGenerationWrite{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, ClusterID: effective,
		Rows: rows, ObservedObjectIDs: observed, Complete: complete,
	})
	if err != nil {
		return k8sstore.OwnershipWriteResult{}, true, fmt.Errorf("write kubernetes live object ownership: %w", err)
	}
	return result, true, nil
}

// ownershipCluster derives the one cluster a non-complete snapshot owns.
func ownershipCluster(intent reducercontract.Intent, snapshot Snapshot, plan bridgePlan) string {
	if raw, _ := intent.Payload["cluster_id"].(string); strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	clusters := map[string]struct{}{}
	for _, w := range snapshot.Bridge.Workloads {
		if w.ClusterID != "" {
			clusters[w.ClusterID] = struct{}{}
		}
	}
	for _, row := range snapshot.Nodes[gitOpsApplicationLabel] {
		if c := rowString(row, "cluster_id"); c != "" {
			clusters[c] = struct{}{}
		}
	}
	for _, row := range plan.bridges.Ownership {
		if row.ClusterID != "" {
			clusters[row.ClusterID] = struct{}{}
		}
	}
	if len(clusters) != 1 {
		return ""
	}
	for c := range clusters {
		return c
	}
	return ""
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
