// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// CloudResourceLabel is the canonical cloud resource label a bridge
	// targets by uid. The topology writer only MATCHes it.
	CloudResourceLabel = "CloudResource"
	// DNSRecordLabel is the canonical DNS record label a bridge targets by uid.
	DNSRecordLabel = "DNSRecord"
	// RepositoryLabel is the canonical repository label a bridge targets by id.
	RepositoryLabel = "Repository"
	// WorkloadInstanceLabel is the declared workload instance label a bridge
	// targets by id.
	WorkloadInstanceLabel = "WorkloadInstance"
)

// bridgeTargetKeys maps each bridge target label to its identity property,
// the one backed by that label's uniqueness constraint.
var bridgeTargetKeys = map[string]string{
	CloudResourceLabel:    "uid",
	DNSRecordLabel:        "uid",
	RepositoryLabel:       "id",
	WorkloadInstanceLabel: "id",
	WorkloadLabel:         "uid",
}

// bridgeVocabulary is the closed cross-domain edge vocabulary. Its targets are
// owned by other writers (or cross-cluster scopes for SYNCS_RESOURCE), so
// these edges are retracted by desired set rather than solely by generation;
// it must stay disjoint from edgeVocabulary.
var bridgeVocabulary = map[string][]edgeShape{
	string(edgetype.BackedBy): {{NodeLabel, CloudResourceLabel}, {PVCLabel, CloudResourceLabel}, {CrossplaneResourceLabel, CloudResourceLabel}},
	string(edgetype.ExposedVia): {
		{IngressLabel, CloudResourceLabel},
		{IngressLabel, DNSRecordLabel},
		{ServiceLabel, CloudResourceLabel},
		{ServiceLabel, DNSRecordLabel},
		{GatewayRouteLabel, CloudResourceLabel},
		{GatewayRouteLabel, DNSRecordLabel},
	},
	string(edgetype.ReadsRemoteSecret): {{ExternalSecretLabel, CloudResourceLabel}},
	string(edgetype.DeploysFrom):       {{GitOpsApplicationLabel, RepositoryLabel}},
	string(edgetype.SyncsResource):     {{GitOpsApplicationLabel, WorkloadLabel}},
	string(edgetype.BindsLiveWorkload): {{WorkloadLabel, WorkloadInstanceLabel}},
}

var bridgeDescriptions = map[string]string{
	string(edgetype.BackedBy):          "live node, PVC, or Crossplane resource to AWS cloud resource bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
	string(edgetype.ExposedVia):        "live ingress, service, or route to load balancer or DNS record bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
	string(edgetype.ReadsRemoteSecret): "external secret to Secrets Manager secret or SSM parameter bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
	string(edgetype.DeploysFrom):       "GitOps application to source repository bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
	string(edgetype.SyncsResource):     "Argo CD application to synced live workload bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
	string(edgetype.BindsLiveWorkload): "live workload to declared workload instance bridge (WriteKubernetesTopologyBridges in kubernetes/topology/bridge_edges.go)",
}

// BridgeRelationshipTypes returns the closed cross-domain bridge vocabulary
// keyed by type and mapped to a short reason, for the materialized-edge
// family table.
func BridgeRelationshipTypes() map[string]string {
	return maps.Clone(bridgeDescriptions)
}

func allowedBridge(relType, source, target string) bool {
	for _, shape := range bridgeVocabulary[relType] {
		if shape.source == source && shape.target == target {
			return true
		}
	}
	return false
}

// bridgeShape is one (relationship type, source label, target label) triple.
type bridgeShape struct{ relType, source, target string }

// bridgeShapes returns every vocabulary triple in sorted order.
func bridgeShapes() []bridgeShape {
	var out []bridgeShape
	for relType, shapes := range bridgeVocabulary {
		for _, shape := range shapes {
			out = append(out, bridgeShape{relType, shape.source, shape.target})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.source != b.source {
			return a.source < b.source
		}
		if a.relType != b.relType {
			return a.relType < b.relType
		}
		return a.target < b.target
	})
	return out
}

// bridgeSourceLabels returns every label that sources a bridge, sorted.
func bridgeSourceLabels() []string {
	seen := map[string]struct{}{}
	for _, shape := range bridgeShapes() {
		seen[shape.source] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for label := range seen {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// bridgeAlternation is the typed alternation naming the whole bridge
// vocabulary, in sorted order.
func bridgeAlternation() string {
	types := make([]string, 0, len(bridgeVocabulary))
	for relType := range bridgeVocabulary {
		types = append(types, relType)
	}
	sort.Strings(types)
	return strings.Join(types, "|")
}

// bridgeUpsertCypherFormat fills source label, target label, target identity
// property, and relationship type, all screened against bridgeVocabulary and
// bridgeTargetKeys. Both endpoints are MATCHed, so a bridge to a target that
// is not in the graph writes nothing and never fabricates a node.
const bridgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:%s {uid: row.source_uid})
MATCH (target:%s {%s: row.target_key})
MERGE (source)-[rel:%s]->(target)
SET rel.resolution_method = row.resolution_method,
    rel.match_key = row.match_key,
    rel.target_key = row.target_key,
    rel.cluster_id = row.cluster_id,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CanonicalBridgeUpsertCypherFormat is the identity template the
// kubernetes_topology_bridges materialized-edge family holds.
const CanonicalBridgeUpsertCypherFormat = bridgeUpsertCypherFormat

// bridgeDesiredSetRetractCypher deletes this producer's bridges from each
// named source of one label whose "TYPE|target_key" pair is not in that
// source's keep list. It names the whole bridge alternation, so one source
// label is one statement. A reopen re-runs the same generation, so the
// retract keys on the current target set, never on generation_id.
func bridgeDesiredSetRetractCypher(label string) string {
	return fmt.Sprintf(`UNWIND $rows AS row
MATCH (source:%s {uid: row.source_uid})-[rel:%s]->()
WHERE rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND NOT (type(rel) + '|' + coalesce(rel.target_key, '')) IN row.keep_keys
DELETE rel`, label, bridgeAlternation())
}

// bridgeKeepKey is the keep-list entry the desired-set retract compares.
func bridgeKeepKey(relType, targetKey string) string {
	return relType + "|" + targetKey
}

// bridgeClusterSweepCypher deletes prior-generation bridges from every source
// node of one label in one cluster; a complete snapshot runs it after the
// desired-set retract.
func bridgeClusterSweepCypher(label string) string {
	return fmt.Sprintf(`MATCH (s:%s {cluster_id: $cluster_id})
CALL {
  WITH s
  WITH s
  MATCH (s)-[rel:%s]->()
  WHERE rel.scope_id = $scope_id
    AND rel.evidence_source = $evidence_source
    AND coalesce(rel.generation_id, '') <> $generation_id
  DELETE rel
}`, label, bridgeAlternation())
}

// bridgeInboundDesiredSetRetractCypher deletes this producer's inbound bridges
// targeting each named KubernetesWorkload whose "TYPE|source.uid" pair is not
// in that target's keep list. Spoke clusters write cross-cluster SYNCS_RESOURCE
// edges whose source KubernetesGitOpsApplication lives in another cluster's
// scope, so retracting by spoke workload target is the only way a spoke scope
// can clean up stale hub->spoke edges without visiting hub nodes.
func bridgeInboundDesiredSetRetractCypher() string {
	return fmt.Sprintf(`UNWIND $rows AS row
MATCH (source)-[rel:%s]->(target:%s {uid: row.target_uid})
WHERE rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND NOT (type(rel) + '|' + coalesce(source.uid, '')) IN row.keep_keys
DELETE rel`, bridgeAlternation(), WorkloadLabel)
}

// bridgeInboundClusterSweepCypher deletes prior-generation inbound bridges
// targeting every KubernetesWorkload in one cluster; a complete snapshot runs
// it alongside the outbound cluster sweeps.
func bridgeInboundClusterSweepCypher() string {
	return fmt.Sprintf(`MATCH (t:%s {cluster_id: $cluster_id})
CALL {
  WITH t
  WITH t
  MATCH ()-[rel:%s]->(t)
  WHERE rel.scope_id = $scope_id
    AND rel.evidence_source = $evidence_source
    AND coalesce(rel.generation_id, '') <> $generation_id
  DELETE rel
}`, WorkloadLabel, bridgeAlternation())
}

// BridgeRetractVariants returns every held bridge retract: the desired-set
// retract and the cluster sweep for each source label, plus the inbound
// KubernetesWorkload desired-set retract and cluster sweep.
func BridgeRetractVariants() []string {
	var out []string
	for _, label := range bridgeSourceLabels() {
		out = append(out, bridgeDesiredSetRetractCypher(label), bridgeClusterSweepCypher(label))
	}
	out = append(out, bridgeInboundDesiredSetRetractCypher(), bridgeInboundClusterSweepCypher())
	return out
}

// WriteKubernetesTopologyBridges upserts cross-domain bridge edges. Each row
// names relationship_type, source_label, target_label, source_uid, target_key,
// and resolution_method, with optional match_key and cluster_id; the triple
// must be in the closed bridge vocabulary.
func (w *GraphWriter) WriteKubernetesTopologyBridges(
	ctx context.Context,
	bridges []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	if len(bridges) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("kubernetes topology writer executor is required")
	}
	grouped := map[bridgeShape][]map[string]any{}
	for _, bridge := range bridges {
		shape, err := screenBridge(bridge)
		if err != nil {
			return err
		}
		row := maps.Clone(bridge)
		delete(row, "relationship_type")
		delete(row, "source_label")
		delete(row, "target_label")
		for _, key := range []string{"match_key", "cluster_id"} {
			if _, ok := row[key]; !ok {
				row[key] = nil
			}
		}
		row["scope_id"] = scopeID
		row["generation_id"] = generationID
		row["evidence_source"] = evidenceSource
		grouped[shape] = append(grouped[shape], row)
	}
	var stmts []sourcecypher.Statement
	for _, shape := range bridgeShapes() {
		rows := grouped[shape]
		if len(rows) == 0 {
			continue
		}
		cypher := fmt.Sprintf(bridgeUpsertCypherFormat, shape.source, shape.target, bridgeTargetKeys[shape.target], shape.relType)
		batch := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
		for index := range batch {
			batchRows := batch[index].Parameters["rows"].([]map[string]any)
			batch[index].Operation = sourcecypher.OperationCanonicalUpsert
			batch[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
			batch[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = shape.relType
			batch[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
				"bridge=%s source=%s target=%s rows=%d", shape.relType, shape.source, shape.target, len(batchRows))
		}
		stmts = append(stmts, batch...)
	}
	return w.dispatch(ctx, stmts)
}

func screenBridge(bridge map[string]any) (bridgeShape, error) {
	relType, _ := bridge["relationship_type"].(string)
	source, _ := bridge["source_label"].(string)
	target, _ := bridge["target_label"].(string)
	shape := bridgeShape{relType, source, target}
	if !allowedBridge(relType, source, target) {
		return shape, fmt.Errorf("kubernetes topology bridge %s (%s)->(%s) is not in the closed vocabulary", relType, source, target)
	}
	for _, key := range []string{"source_uid", "target_key", "resolution_method"} {
		value, _ := bridge[key].(string)
		if strings.TrimSpace(value) == "" {
			return shape, fmt.Errorf("kubernetes topology bridge %s requires a non-empty %s", relType, key)
		}
	}
	return shape, nil
}

// RetractStaleKubernetesTopologyBridges deletes, for every observed source uid
// (keyed by source label), each of this producer's bridges in scopeID whose
// type and target are not among the bridges desired now. A source with no
// desired bridge gets an empty keep list, so all of its bridges go. Sources
// that were not observed are left untouched. Retracts run through sequential
// Execute.
func (w *GraphWriter) RetractStaleKubernetesTopologyBridges(
	ctx context.Context,
	desired []map[string]any,
	sources map[string][]string,
	scopeID, evidenceSource string,
) error {
	for name, value := range map[string]string{"scope_id": scopeID, "evidence_source": evidenceSource} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("kubernetes topology bridge retract %s is required", name)
		}
	}
	sourceLabels := map[string]struct{}{}
	for _, label := range bridgeSourceLabels() {
		sourceLabels[label] = struct{}{}
	}
	for label := range sources {
		if _, ok := sourceLabels[label]; !ok {
			return fmt.Errorf("kubernetes topology bridge retract source label %q is not in the closed vocabulary", label)
		}
	}
	keep := map[string]map[string][]string{}
	keepInboundWorkload := map[string][]string{}
	for _, bridge := range desired {
		shape, err := screenBridge(bridge)
		if err != nil {
			return err
		}
		if keep[shape.source] == nil {
			keep[shape.source] = map[string][]string{}
		}
		sourceUID := bridge["source_uid"].(string)
		targetKey := bridge["target_key"].(string)
		keep[shape.source][sourceUID] = append(keep[shape.source][sourceUID],
			bridgeKeepKey(shape.relType, targetKey))
		if shape.target == WorkloadLabel {
			keepInboundWorkload[targetKey] = append(keepInboundWorkload[targetKey],
				bridgeKeepKey(shape.relType, sourceUID))
		}
	}
	for _, label := range bridgeSourceLabels() {
		uids := uniqueSorted(sources[label])
		if len(uids) == 0 {
			continue
		}
		rows := make([]map[string]any, 0, len(uids))
		for _, uid := range uids {
			kept := uniqueSorted(keep[label][uid])
			if kept == nil {
				kept = []string{}
			}
			rows = append(rows, map[string]any{"source_uid": uid, "keep_keys": kept})
		}
		for start := 0; start < len(rows); start += w.batchSize {
			batch := rows[start:min(start+w.batchSize, len(rows))]
			if err := w.executeRetract(ctx, bridgeDesiredSetRetractCypher(label), label, map[string]any{
				"rows": batch, "scope_id": scopeID, "evidence_source": evidenceSource,
			}, fmt.Sprintf("bridge=%s retract_desired_set source=%s sources=%d",
				bridgeAlternation(), label, len(batch))); err != nil {
				return err
			}
		}
	}
	if workloadUIDs := uniqueSorted(sources[WorkloadLabel]); len(workloadUIDs) > 0 {
		rows := make([]map[string]any, 0, len(workloadUIDs))
		for _, uid := range workloadUIDs {
			kept := uniqueSorted(keepInboundWorkload[uid])
			if kept == nil {
				kept = []string{}
			}
			rows = append(rows, map[string]any{"target_uid": uid, "keep_keys": kept})
		}
		for start := 0; start < len(rows); start += w.batchSize {
			batch := rows[start:min(start+w.batchSize, len(rows))]
			if err := w.executeRetract(ctx, bridgeInboundDesiredSetRetractCypher(), WorkloadLabel, map[string]any{
				"rows": batch, "scope_id": scopeID, "evidence_source": evidenceSource,
			}, fmt.Sprintf("bridge=%s retract_desired_set_inbound target=%s targets=%d",
				bridgeAlternation(), WorkloadLabel, len(batch))); err != nil {
				return err
			}
		}
	}
	return nil
}

// RetractStaleKubernetesTopologyBridgesInCluster deletes this producer's
// prior-generation bridges from every bridge source label in clusterID, plus
// inbound bridges targeting KubernetesWorkload nodes in clusterID. Use it
// only for a complete snapshot, after the current upserts.
func (w *GraphWriter) RetractStaleKubernetesTopologyBridgesInCluster(
	ctx context.Context,
	scopeID, clusterID, generationID, evidenceSource string,
) error {
	if err := requireArgs("bridge cluster sweep", scopeID, clusterID, generationID, evidenceSource); err != nil {
		return err
	}
	for _, label := range bridgeSourceLabels() {
		if err := w.executeRetract(ctx, bridgeClusterSweepCypher(label), label, map[string]any{
			"scope_id": scopeID, "cluster_id": clusterID,
			"generation_id": generationID, "evidence_source": evidenceSource,
		}, fmt.Sprintf("bridge=%s retract_stale source=%s", bridgeAlternation(), label)); err != nil {
			return err
		}
	}
	if err := w.executeRetract(ctx, bridgeInboundClusterSweepCypher(), WorkloadLabel, map[string]any{
		"scope_id": scopeID, "cluster_id": clusterID,
		"generation_id": generationID, "evidence_source": evidenceSource,
	}, fmt.Sprintf("bridge=%s retract_stale_inbound target=%s", bridgeAlternation(), WorkloadLabel)); err != nil {
		return err
	}
	return nil
}

func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
