// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// CollectionWarning is one decoded kubernetes_live.warning fact observed in
// the generation. Partial-snapshot per-label absent-node retraction inspects
// warnings fail-closed before sweeping a label.
type CollectionWarning struct {
	Reason        string
	ResourceScope string
}

func (b *builder) addWarning(env facts.Envelope) error {
	warning, err := schemadecode.DecodeKubernetesLiveWarning(env)
	if err != nil {
		return err
	}
	b.warnings[CollectionWarning{
		Reason:        strings.TrimSpace(warning.Reason),
		ResourceScope: deref(warning.ResourceScope),
	}] = struct{}{}
	return nil
}

func sortedWarnings(warnings map[CollectionWarning]struct{}) []CollectionWarning {
	if len(warnings) == 0 {
		return nil
	}
	out := make([]CollectionWarning, 0, len(warnings))
	for w := range warnings {
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b CollectionWarning) int {
		if c := cmp.Compare(a.Reason, b.Reason); c != 0 {
			return c
		}
		return cmp.Compare(a.ResourceScope, b.ResourceScope)
	})
	return out
}

type absentNodeRetractReport struct {
	sweptLabels   []string
	blockedLabels []string
}

type snapshotScope struct {
	clusterID         string
	reconcileComplete bool
	complete          bool
}

// nonGitOpsPartialWarningScopes lists collector warning resource_scope values
// whose RBAC denial or partial listing cannot affect
// kubernetes_live.gitops_application completeness. Any warning scope outside
// this closed allowlist (blank, unknown, GitOps/ArgoCD, or cluster-wide) fails
// closed and blocks partial-snapshot GitOps absent-node retraction.
var nonGitOpsPartialWarningScopes = map[string]struct{}{
	"crossplane_composites":        {},
	"crossplane_managed_resources": {},
}

// resolveSnapshotScope extracts the snapshot's cluster_id and completeness
// posture. When cluster_id is present in intent.Payload, every built node row
// must share that exact cluster_id so neither complete nor partial retraction
// can ever act against a mismatched cluster.
func resolveSnapshotScope(intent reducercontract.Intent, snapshot Snapshot, invalid int) (snapshotScope, error) {
	reconcileComplete, _ := intent.Payload["reconcile_complete"].(bool)
	clusterID, _ := intent.Payload["cluster_id"].(string)
	clusterID = strings.TrimSpace(clusterID)
	if reconcileComplete && clusterID == "" {
		return snapshotScope{}, fmt.Errorf("reconcile complete kubernetes topology snapshot requires cluster_id")
	}
	if clusterID == "" {
		return snapshotScope{}, nil
	}
	for label, rows := range snapshot.Nodes {
		for _, row := range rows {
			if rowCluster, _ := row["cluster_id"].(string); rowCluster != clusterID {
				return snapshotScope{}, fmt.Errorf("kubernetes topology snapshot cluster_id %q does not match %s row cluster_id %q", clusterID, label, rowCluster)
			}
		}
	}
	return snapshotScope{
		clusterID:         clusterID,
		reconcileComplete: reconcileComplete,
		complete:          reconcileComplete && invalid == 0,
	}, nil
}

// reconcileTopologyNodesAndEdges retracts stale topology edges and nodes for
// the active generation, returning the reconciliation mode and any per-label
// absent-node retraction report.
func (h Handler) reconcileTopologyNodesAndEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	snapshot Snapshot,
	snapScope snapshotScope,
) (string, absentNodeRetractReport, error) {
	_, hasAbsentRetractor := h.Writer.(AbsentNodeRetractor)
	reconciliation := "by_source"
	var absentReport absentNodeRetractReport
	if snapScope.complete {
		reconciliation = "complete"
		if err := h.Writer.RetractStaleKubernetesTopologyEdges(ctx, intent.ScopeID, snapScope.clusterID, intent.GenerationID, EvidenceSource); err != nil {
			return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology edges: %w", err)
		}
		// When AbsentNodeRetractor is wired and clusterID is set, retractAbsentNodes
		// sweeps all absent nodes (including prior generations) across all 9 labels
		// in 9 statements, superseding RetractStaleKubernetesTopologyNodes.
		if !hasAbsentRetractor || snapScope.clusterID == "" {
			if err := h.Writer.RetractStaleKubernetesTopologyNodes(ctx, snapScope.clusterID, intent.GenerationID, EvidenceSource); err != nil {
				return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology nodes: %w", err)
			}
		}
	} else if len(snapshot.Sources) > 0 {
		if err := h.Writer.RetractStaleKubernetesTopologyEdgesBySources(ctx, intent.ScopeID, snapshot.Sources, intent.GenerationID, EvidenceSource); err != nil {
			return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology edges by source: %w", err)
		}
	}
	if snapScope.clusterID != "" && hasAbsentRetractor {
		var err error
		if snapScope.reconcileComplete {
			absentReport, err = h.retractAbsentNodes(ctx, snapScope.clusterID, snapshot)
		} else {
			absentReport, err = h.retractPartialAbsentNodes(ctx, snapScope.clusterID, snapshot)
		}
		if err != nil {
			return "", absentNodeRetractReport{}, err
		}
		if !snapScope.complete && len(absentReport.sweptLabels) > 0 {
			// Postgres ownership stays observed-only until a zero-quarantine complete snapshot.
			reconciliation = "per_label"
		}
	}
	return reconciliation, absentReport, nil
}

// retractAbsentNodes retracts nodes of every topology label that had zero
// quarantined facts on a reconcile_complete snapshot, keyed by the current
// snapshot's desired uid set so same-generation reopens and isolated label
// quarantines still clean up stale or excluded nodes.
func (h Handler) retractAbsentNodes(ctx context.Context, clusterID string, snapshot Snapshot) (absentNodeRetractReport, error) {
	retractor, ok := h.Writer.(AbsentNodeRetractor)
	if !ok {
		return absentNodeRetractReport{}, nil
	}
	blocked, blockAll := quarantinedNodeLabels(snapshot.Quarantined)
	if blockAll {
		return absentNodeRetractReport{blockedLabels: slices.Clone(nodeLabels)}, nil
	}
	var report absentNodeRetractReport
	for _, label := range nodeLabels {
		if blocked[label] {
			report.blockedLabels = append(report.blockedLabels, label)
			continue
		}
		keepUIDs := collectNodeUIDs(snapshot.Nodes[label])
		if err := retractor.RetractAbsentKubernetesTopologyNodesInLabel(ctx, clusterID, label, keepUIDs, EvidenceSource); err != nil {
			return absentNodeRetractReport{}, fmt.Errorf("retract absent kubernetes topology %s nodes: %w", label, err)
		}
		report.sweptLabels = append(report.sweptLabels, label)
	}
	return report, nil
}

// retractPartialAbsentNodes performs warning-gated absent-node retraction on a
// partial snapshot strictly for KubernetesGitOpsApplication (#13622). It sweeps
// only when at least one concrete GitOps application was materialized, zero
// GitOps or warning facts were quarantined, and every collection warning in
// the generation is proven safe for GitOps completeness.
func (h Handler) retractPartialAbsentNodes(ctx context.Context, clusterID string, snapshot Snapshot) (absentNodeRetractReport, error) {
	retractor, ok := h.Writer.(AbsentNodeRetractor)
	if !ok {
		return absentNodeRetractReport{}, nil
	}
	keepUIDs := collectNodeUIDs(snapshot.Nodes[gitOpsApplicationLabel])
	if len(keepUIDs) == 0 {
		return absentNodeRetractReport{}, nil
	}
	if !canRetractPartialGitOpsApps(snapshot) {
		return absentNodeRetractReport{blockedLabels: []string{gitOpsApplicationLabel}}, nil
	}
	if err := retractor.RetractAbsentKubernetesTopologyNodesInLabel(ctx, clusterID, gitOpsApplicationLabel, keepUIDs, EvidenceSource); err != nil {
		return absentNodeRetractReport{}, fmt.Errorf("retract absent kubernetes topology %s nodes: %w", gitOpsApplicationLabel, err)
	}
	return absentNodeRetractReport{sweptLabels: []string{gitOpsApplicationLabel}}, nil
}

func canRetractPartialGitOpsApps(snapshot Snapshot) bool {
	blocked, blockAll := quarantinedNodeLabels(snapshot.Quarantined)
	if blockAll || blocked[gitOpsApplicationLabel] {
		return false
	}
	for _, q := range snapshot.Quarantined {
		if q.FactKind == cloud.KubernetesWarningFactKind {
			return false
		}
	}
	for _, w := range snapshot.Warnings {
		if !warningAllowsPartialGitOpsRetract(w) {
			return false
		}
	}
	return true
}

func warningAllowsPartialGitOpsRetract(w CollectionWarning) bool {
	if strings.TrimSpace(w.Reason) == "invalid_owner_reference" {
		return true
	}
	scope := strings.TrimSpace(w.ResourceScope)
	if scope == "" {
		return false
	}
	_, allowed := nonGitOpsPartialWarningScopes[scope]
	return allowed
}

func collectNodeUIDs(rows []map[string]any) []string {
	keepUIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if uid := rowString(row, "uid"); uid != "" {
			keepUIDs = append(keepUIDs, uid)
		}
	}
	return keepUIDs
}

// quarantinedNodeLabels maps quarantined fact kinds to the topology node labels
// they could hide. Warning facts and unrecognized fact kinds block all labels
// (fail closed).
func quarantinedNodeLabels(quarantined []factdecode.QuarantinedFact) (map[string]bool, bool) {
	blocked := map[string]bool{}
	for _, q := range quarantined {
		switch q.FactKind {
		case cloud.KubernetesServiceFactKind:
			blocked[serviceLabel] = true
		case cloud.KubernetesIngressFactKind:
			blocked[ingressLabel] = true
		case cloud.KubernetesNodeFactKind:
			blocked[nodeLabel] = true
		case cloud.KubernetesPersistentVolumeClaimFactKind, cloud.KubernetesPersistentVolumeFactKind:
			blocked[pvcLabel] = true
		case cloud.KubernetesSecretMetadataFactKind:
			blocked[secretLabel] = true
		case cloud.KubernetesExternalSecretFactKind:
			blocked[externalSecretLabel] = true
		case cloud.KubernetesGatewayRouteFactKind:
			blocked[gatewayRouteLabel] = true
		case cloud.KubernetesGitOpsApplicationFactKind:
			blocked[gitOpsApplicationLabel] = true
		case cloud.KubernetesPlatformResourceFactKind:
			blocked[crossplaneResourceLabel] = true
		case cloud.KubernetesPodTemplateFactKind, cloud.KubernetesNamespaceFactKind, cloud.KubernetesRelationshipFactKind:
			// Does not materialize any of the nine topology node labels.
		case cloud.KubernetesWarningFactKind:
			// A malformed warning could report a listing failure for any label.
			return nil, true
		default:
			return nil, true
		}
	}
	return blocked, false
}
