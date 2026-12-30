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
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NodesNotReadyFailureClass marks an in-handler readiness miss: the intent ran
// before DomainKubernetesWorkloadMaterialization committed the generation's
// KubernetesWorkload nodes. The reducer queue treats it as a non-counting
// retry class, so a readiness miss never spends the retry budget.
const NodesNotReadyFailureClass = readiness.KubernetesTopologyNodesNotReadyFailureClass

// DomainDefinition returns the additive definition for live Kubernetes
// topology projection. It is additive because the handler needs an explicitly
// wired Writer and FactLoader; registering it without them would drop every
// intent.
func DomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainKubernetesTopologyMaterialization,
		Summary: "project live Kubernetes topology objects and their intra-cluster edges into the canonical graph",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "kubernetes_topology_materialization",
			SourceLayers:  []truth.Layer{truth.LayerObservedResource},
		},
	}
}

// Writer persists live Kubernetes topology. Implementations MUST be idempotent
// by node uid and by (source uid, type, target uid), MUST NOT create an edge
// endpoint (a row whose endpoint node is absent is a no-op), and MUST scope
// every retract to the given scope, generation, and evidence source.
// *storage/cypher/kubernetes/topology.GraphWriter implements it.
type Writer interface {
	WriteKubernetesTopologyNodes(ctx context.Context, label string, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	WriteKubernetesTopologyEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractStaleKubernetesTopologyEdges(ctx context.Context, scopeID, clusterID, generationID, evidenceSource string) error
	RetractStaleKubernetesTopologyEdgesBySources(ctx context.Context, scopeID string, sources map[string][]string, generationID, evidenceSource string) error
	RetractStaleKubernetesTopologyNodes(ctx context.Context, clusterID, generationID, evidenceSource string) error
}

// AbsentNodeRetractor is an optional extension of Writer that retracts
// topology nodes of a single label whose uid is absent from the current
// reconcile_complete snapshot, covering both same-generation reopens (e.g.
// excluded ApplicationSet templates) and per-label retraction when an
// unrelated fact kind had quarantined records. Implementations filter by
// (cluster_id, evidence_source) without scope_id, so this contract assumes a
// 1:1 mapping between reducer scope and cluster_id for EvidenceSource.
// *storage/cypher/kubernetes/topology.GraphWriter implements it.
type AbsentNodeRetractor interface {
	RetractAbsentKubernetesTopologyNodesInLabel(ctx context.Context, clusterID, label string, keepUIDs []string, evidenceSource string) error
}

type absentNodeRetractReport struct {
	sweptLabels   []string
	blockedLabels []string
}

// Handler reduces one kubernetes_topology_materialization intent. It waits for
// the generation's KubernetesWorkload nodes, loads the generation's
// kubernetes_live facts, writes the topology nodes and then the edges, and
// then retracts what the generation did not refresh. A reconcile_complete
// snapshot reconciles nodes against the desired uid set per non-quarantined
// label (skipping quarantined labels fail-closed) and retracts stale edges
// cluster-wide when zero facts were quarantined. Partial snapshots retract
// stale edges only from observed sources and never delete a node.
type Handler struct {
	FactLoader factload.FactLoader
	Writer     Writer
	// ReadinessLookup reports whether the workload canonical-nodes phase is
	// committed. Nil keeps the gate open (test wiring only).
	ReadinessLookup gpphase.ReadinessLookup
	// BridgeDependencies enables the cross-domain bridges; its zero value
	// writes intra-cluster topology only.
	BridgeDependencies
	// Clock measures handler duration for structured completion logs. Nil falls
	// back to clock.System() so replay and tests can inject a deterministic clock.
	Clock       clock.Clock
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
}

func (h Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// Handle executes one live Kubernetes topology intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	start := h.now()
	domain := reducercontract.DomainKubernetesTopologyMaterialization
	if intent.Domain != domain {
		return reducercontract.Result{}, fmt.Errorf("kubernetes topology handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil || h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes topology handler requires a fact loader and a writer")
	}
	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(ctx, telemetry.SpanReducerKubernetesTopologyMaterialization, trace.WithAttributes(
			attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
			attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		))
		defer span.End()
	}
	if !h.workloadNodesReady(intent) {
		return reducercontract.Result{}, nodesNotReadyError{scopeID: intent.ScopeID, generationID: intent.GenerationID}
	}

	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, FactKinds())
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for kubernetes topology: %w", err)
	}
	snapshot, err := Build(envelopes)
	if err != nil {
		// A fatal decode error fails before any retract, so a version skew
		// never deletes the prior generation's graph.
		return reducercontract.Result{}, err
	}
	invalid := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, domain, intent.ScopeID, intent.GenerationID, snapshot.Quarantined)
	clusterID, complete, err := completeSnapshot(intent, snapshot, invalid)
	if err != nil {
		return reducercontract.Result{}, err
	}
	// Bridges resolve before any write, so a failed cross-scope read leaves
	// the graph untouched.
	plan, err := h.planBridges(ctx, snapshot)
	if err != nil {
		return reducercontract.Result{}, err
	}

	nodeCount := 0
	for _, label := range nodeLabels {
		rows := snapshot.Nodes[label]
		if len(rows) == 0 {
			continue
		}
		if err := h.Writer.WriteKubernetesTopologyNodes(ctx, label, rows, intent.ScopeID, intent.GenerationID, EvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write kubernetes topology %s nodes: %w", label, err)
		}
		nodeCount += len(rows)
		h.recordWrites(ctx, "node", label, len(rows))
	}
	if len(snapshot.Edges) > 0 {
		if err := h.Writer.WriteKubernetesTopologyEdges(ctx, snapshot.Edges, intent.ScopeID, intent.GenerationID, EvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write kubernetes topology edges: %w", err)
		}
		h.recordEdgeWrites(ctx, snapshot.Edges)
	}
	if err := h.writeBridges(ctx, intent, plan); err != nil {
		return reducercontract.Result{}, err
	}

	// Retracts run after the current generation is written, so a retract
	// failure can leave stale state behind but never removes current truth.
	reconciliation, absentReport, err := h.reconcileTopologyNodesAndEdges(ctx, intent, snapshot, clusterID, complete)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if err := h.retractBridges(ctx, intent, plan, clusterID, complete); err != nil {
		return reducercontract.Result{}, err
	}
	ownershipResult, err := h.writeOwnership(ctx, intent, plan, snapshot, clusterID, complete)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if err := h.recordReopenEpoch(ctx, intent, plan); err != nil {
		return reducercontract.Result{}, err
	}
	h.recordSkipped(ctx, snapshot.Skipped)
	h.recordSkipped(ctx, plan.bridges.Skipped)
	h.recordCrossplaneAWSBridgeOutcomes(ctx, plan.bridges.CrossplaneAWSOutcomes)
	h.recordOwnershipOutcomes(ctx, plan, ownershipResult)

	skipped := 0
	for _, count := range snapshot.Skipped {
		skipped += count
	}
	bridgeSkipped := 0
	for _, count := range plan.bridges.Skipped {
		bridgeSkipped += count
	}
	bridgeCount := len(plan.bridges.Rows)
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("node_count", nodeCount),
		attribute.Int("edge_count", len(snapshot.Edges)),
		attribute.Int("skipped_ref_count", skipped),
		attribute.Int("bridge_count", bridgeCount),
		attribute.Int("bridge_skipped_count", bridgeSkipped),
		attribute.Int64("ownership_written_count", ownershipResult.Written),
		attribute.Int64("ownership_pruned_count", ownershipResult.Pruned),
		attribute.Bool("ownership_superseded", ownershipResult.Superseded),
		attribute.String("reconciliation", reconciliation),
		attribute.StringSlice("absent_retract_labels", absentReport.sweptLabels),
		attribute.StringSlice("absent_retract_blocked_labels", absentReport.blockedLabels),
	)
	slog.InfoContext(ctx, "kubernetes topology materialization completed",
		slog.String(telemetry.LogKeyDomain, string(domain)),
		slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		slog.Int("fact_count", len(envelopes)),
		slog.Int("node_count", nodeCount),
		slog.Int("edge_count", len(snapshot.Edges)),
		slog.Int("skipped_unresolved", snapshot.Skipped[skipUnresolved]),
		slog.Int("skipped_ambiguous", snapshot.Skipped[skipAmbiguous]),
		slog.Int("skipped_endpoint_missing", snapshot.Skipped[skipEndpointMissing]),
		slog.Int("bridge_count", bridgeCount),
		slog.Int("bridge_skipped", bridgeSkipped),
		slog.Int64("ownership_written_count", ownershipResult.Written),
		slog.Int64("ownership_pruned_count", ownershipResult.Pruned),
		slog.Bool("ownership_superseded", ownershipResult.Superseded),
		slog.Int("ownership_skipped_ambiguous", plan.bridges.OwnershipSkipped[ownershipSkipAmbiguous]),
		slog.Int("ownership_skipped_multi_repo", plan.bridges.OwnershipSkipped[ownershipSkipMultiRepo]),
		slog.Bool("bridges_enabled", plan.enabled),
		slog.Int("input_invalid_count", invalid),
		slog.String("reconciliation", reconciliation),
		slog.Any("absent_retract_labels", absentReport.sweptLabels),
		slog.Any("absent_retract_blocked_labels", absentReport.blockedLabels),
		slog.Float64("duration_seconds", h.now().Sub(start).Seconds()),
	)
	summary := fmt.Sprintf(
		"materialized %d topology node(s), %d edge(s), and %d bridge(s) from %d fact(s); %d reference(s) and %d bridge(s) skipped; %d input_invalid fact(s) quarantined; reconciliation=%s",
		nodeCount, len(snapshot.Edges), bridgeCount, len(envelopes), skipped, bridgeSkipped, invalid, reconciliation,
	)
	if len(absentReport.sweptLabels) > 0 || len(absentReport.blockedLabels) > 0 {
		summary += fmt.Sprintf(
			"; absent_retract_labels=[%s]; absent_retract_blocked_labels=[%s]",
			strings.Join(absentReport.sweptLabels, ","),
			strings.Join(absentReport.blockedLabels, ","),
		)
	}
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          domain,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: summary,
		CanonicalWrites: nodeCount + len(snapshot.Edges) + bridgeCount,
		SubSignals:      factdecode.InputInvalidSubSignals(invalid),
	}, nil
}

// reconcileTopologyNodesAndEdges retracts stale topology edges and nodes for
// the active generation, returning the reconciliation mode and any per-label
// absent-node retraction report.
func (h Handler) reconcileTopologyNodesAndEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	snapshot Snapshot,
	clusterID string,
	complete bool,
) (string, absentNodeRetractReport, error) {
	_, hasAbsentRetractor := h.Writer.(AbsentNodeRetractor)
	reconciliation := "by_source"
	var absentReport absentNodeRetractReport
	if complete {
		reconciliation = "complete"
		if err := h.Writer.RetractStaleKubernetesTopologyEdges(ctx, intent.ScopeID, clusterID, intent.GenerationID, EvidenceSource); err != nil {
			return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology edges: %w", err)
		}
		// When AbsentNodeRetractor is wired and clusterID is set, retractAbsentNodes
		// sweeps all absent nodes (including prior generations) across all 9 labels
		// in 9 statements, superseding RetractStaleKubernetesTopologyNodes.
		if !hasAbsentRetractor || clusterID == "" {
			if err := h.Writer.RetractStaleKubernetesTopologyNodes(ctx, clusterID, intent.GenerationID, EvidenceSource); err != nil {
				return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology nodes: %w", err)
			}
		}
	} else if len(snapshot.Sources) > 0 {
		if err := h.Writer.RetractStaleKubernetesTopologyEdgesBySources(ctx, intent.ScopeID, snapshot.Sources, intent.GenerationID, EvidenceSource); err != nil {
			return "", absentNodeRetractReport{}, fmt.Errorf("retract stale kubernetes topology edges by source: %w", err)
		}
	}
	if clusterID != "" && hasAbsentRetractor {
		var err error
		absentReport, err = h.retractAbsentNodes(ctx, clusterID, snapshot)
		if err != nil {
			return "", absentNodeRetractReport{}, err
		}
		if !complete && len(absentReport.sweptLabels) > 0 {
			// Postgres ownership stays observed-only until a zero-quarantine complete snapshot.
			reconciliation = "per_label"
		}
	}
	return reconciliation, absentReport, nil
}

// completeSnapshot reports whether this intent may retract cluster-wide. It
// requires reconcile_complete with a cluster_id that every node row shares,
// and no quarantined fact: a malformed fact could hide a live object, and
// retracting around it would delete current truth.
func completeSnapshot(intent reducercontract.Intent, snapshot Snapshot, invalid int) (string, bool, error) {
	reconcileComplete, _ := intent.Payload["reconcile_complete"].(bool)
	if !reconcileComplete {
		return "", false, nil
	}
	clusterID, _ := intent.Payload["cluster_id"].(string)
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return "", false, fmt.Errorf("reconcile complete kubernetes topology snapshot requires cluster_id")
	}
	for label, rows := range snapshot.Nodes {
		for _, row := range rows {
			if rowCluster, _ := row["cluster_id"].(string); rowCluster != clusterID {
				return "", false, fmt.Errorf("reconcile complete kubernetes topology snapshot cluster_id %q does not match %s row cluster_id %q", clusterID, label, rowCluster)
			}
		}
	}
	return clusterID, invalid == 0, nil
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
		rows := snapshot.Nodes[label]
		keepUIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			if uid := rowString(row, "uid"); uid != "" {
				keepUIDs = append(keepUIDs, uid)
			}
		}
		if err := retractor.RetractAbsentKubernetesTopologyNodesInLabel(ctx, clusterID, label, keepUIDs, EvidenceSource); err != nil {
			return absentNodeRetractReport{}, fmt.Errorf("retract absent kubernetes topology %s nodes: %w", label, err)
		}
		report.sweptLabels = append(report.sweptLabels, label)
	}
	return report, nil
}

// quarantinedNodeLabels maps quarantined fact kinds to the topology node labels
// they could hide. An unrecognized fact kind blocks all labels (fail closed).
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
		default:
			return nil, true
		}
	}
	return blocked, false
}

func (h Handler) workloadNodesReady(intent reducercontract.Intent) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	key, ok := gpphase.KeyFromScope(intent.ScopeID, intent.GenerationID, intent.EntityKeys, gpphase.KeyspaceKubernetesWorkloadUID)
	if !ok {
		return false
	}
	ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
	return found && ready
}

func (h Handler) recordWrites(ctx context.Context, kind, label string, count int) {
	if h.Instruments == nil || h.Instruments.KubernetesTopologyWrites == nil || count == 0 {
		return
	}
	h.Instruments.KubernetesTopologyWrites.Add(ctx, int64(count), metric.WithAttributes(
		attribute.String("write_kind", kind), attribute.String("graph_label", label),
	))
}

func (h Handler) recordEdgeWrites(ctx context.Context, edges []map[string]any) {
	byType := map[string]int{}
	for _, edge := range edges {
		relType, _ := edge["relationship_type"].(string)
		byType[relType]++
	}
	for _, relType := range slices.Sorted(maps.Keys(byType)) {
		h.recordWrites(ctx, "edge", relType, byType[relType])
	}
}

func (h Handler) recordSkipped(ctx context.Context, skipped map[string]int) {
	if h.Instruments == nil || h.Instruments.KubernetesTopologyRefsSkipped == nil {
		return
	}
	for _, reason := range slices.Sorted(maps.Keys(skipped)) {
		h.Instruments.KubernetesTopologyRefsSkipped.Add(ctx, int64(skipped[reason]), metric.WithAttributes(
			attribute.String("skip_reason", reason),
		))
	}
}

// recordCrossplaneAWSBridgeOutcomes emits one
// eshu_dp_kubernetes_topology_crossplane_aws_bridge_total point per outcome
// (linked, unresolved, ambiguous), so an operator can tell a Crossplane
// managed resource that bridged to AWS from one whose ARN anchor matched no
// CloudResource or too many.
func (h Handler) recordCrossplaneAWSBridgeOutcomes(ctx context.Context, outcomes map[string]int) {
	if h.Instruments == nil || h.Instruments.KubernetesTopologyCrossplaneAWSBridge == nil {
		return
	}
	for _, outcome := range slices.Sorted(maps.Keys(outcomes)) {
		h.Instruments.KubernetesTopologyCrossplaneAWSBridge.Add(ctx, int64(outcomes[outcome]), metric.WithAttributes(
			telemetry.AttrOutcome(outcome),
		))
	}
}

// recordOwnershipOutcomes emits eshu_dp_kubernetes_topology_ownership_total
// after the ownership write and epoch record succeed, so a retried write
// does not double-count. Skipped outcomes count the objects that failed
// closed this generation; written/pruned/superseded describe the store.
func (h Handler) recordOwnershipOutcomes(ctx context.Context, plan bridgePlan, result k8sstore.OwnershipWriteResult) {
	if h.Instruments == nil || h.Instruments.KubernetesTopologyOwnership == nil || !plan.enabled {
		return
	}
	add := func(outcome string, n int64) {
		if n == 0 {
			return
		}
		h.Instruments.KubernetesTopologyOwnership.Add(ctx, n, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
	}
	add("written", result.Written)
	add("pruned", result.Pruned)
	if result.Superseded {
		add("superseded", 1)
	}
	add("skipped_ambiguous", int64(plan.bridges.OwnershipSkipped[ownershipSkipAmbiguous]))
	add("skipped_multi_repo", int64(plan.bridges.OwnershipSkipped[ownershipSkipMultiRepo]))
}

type nodesNotReadyError struct{ scopeID, generationID string }

func (e nodesNotReadyError) Error() string {
	return fmt.Sprintf("canonical kubernetes workload nodes not committed for scope %s generation %s", e.scopeID, e.generationID)
}

// Retryable reports that the intent should re-enter the queue.
func (nodesNotReadyError) Retryable() bool { return true }

// FailureClass names the non-counting readiness class.
func (nodesNotReadyError) FailureClass() string { return NodesNotReadyFailureClass }
