// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// Observability topology node labels (#12236). They mirror the writer
// vocabulary in go/internal/storage/cypher/edge/writer; the duplication is
// intentional because the reducer must not depend on storage internals.
const (
	topologyLabelGrafanaDashboard   = "GrafanaDashboard"
	topologyLabelObservabilitySrc   = "ObservabilitySource"
	topologyLabelAlertRule          = "AlertRule"
	topologyLabelLokiLogStream      = "LokiLogStream"
	topologyLabelTempoService       = "TempoService"
	topologyEvidenceSourceObs       = "reducer/observability-topology"
	topologyResolutionExactLabelSet = "exact_cluster_namespace_name"
)

// ObservabilityTopologyEvidenceSource returns the evidence-source string for
// reducer-owned observability topology nodes and bridges.
func ObservabilityTopologyEvidenceSource() string { return topologyEvidenceSourceObs }

// observabilityTopologyTally counts extracted nodes and edges by label/type
// plus the fail-closed outcomes, for the handler completion log.
type observabilityTopologyTally struct {
	nodes     map[string]int
	edges     map[string]int
	ambiguous int
	skipped   int
}

func newObservabilityTopologyTally() observabilityTopologyTally {
	return observabilityTopologyTally{nodes: map[string]int{}, edges: map[string]int{}}
}

// topologyNodeAccumulator dedupes nodes by uid and fails closed on conflict:
// two facts that name the same provider object with contradictory non-empty
// properties (display name, or any bridge-relevant key such as service_name
// or cluster) prove neither identity, so the node (and later its edges) is
// dropped. An empty value never conflicts with a set one — complementary
// fact kinds (a trace signal and a service-graph endpoint naming the same
// TempoService with different field coverage) still converge.
type topologyNodeAccumulator struct {
	byUID    map[string]map[string]any
	conflict map[string]struct{}
}

func newTopologyNodeAccumulator() *topologyNodeAccumulator {
	return &topologyNodeAccumulator{byUID: map[string]map[string]any{}, conflict: map[string]struct{}{}}
}

// add records one node row. It returns false when the uid is conflicted.
func (a *topologyNodeAccumulator) add(row map[string]any, tally *observabilityTopologyTally) bool {
	uid, _ := row["uid"].(string)
	if uid == "" {
		tally.skipped++
		return false
	}
	if _, bad := a.conflict[uid]; bad {
		return false
	}
	if existing, ok := a.byUID[uid]; ok {
		if topologyRowsConflict(existing, row) {
			delete(a.byUID, uid)
			a.conflict[uid] = struct{}{}
			tally.ambiguous++
			return false
		}
		return true
	}
	a.byUID[uid] = row
	return true
}

// topologyRowsConflict reports whether two rows for one uid contradict each
// other on any shared property. source_fact_id is per-fact provenance, not
// identity, so it never conflicts. Empty string values are absence, not a
// claim, and never conflict with a set value.
func topologyRowsConflict(a, b map[string]any) bool {
	for key, av := range a {
		if key == "source_fact_id" {
			continue
		}
		bv, present := b[key]
		if !present {
			continue
		}
		as, aok := av.(string)
		bs, bok := bv.(string)
		if aok && bok {
			if as != "" && bs != "" && as != bs {
				return true
			}
			continue
		}
		if av != bv {
			return true
		}
	}
	return false
}

func (a *topologyNodeAccumulator) has(uid string) bool {
	_, ok := a.byUID[uid]
	return ok
}

// observabilityNodeUID derives the stable graph uid for one topology node:
// sha256 over the label, the collector source instance, and the provider
// object identity. The same provider object in the same source instance
// converges on one node across generations and retries.
func observabilityNodeUID(label, sourceInstanceID, providerIdentity string) string {
	sum := sha256.Sum256([]byte(label + "|" + strings.TrimSpace(sourceInstanceID) + "|" + strings.TrimSpace(providerIdentity)))
	return hex.EncodeToString(sum[:])
}

// topologyFirstNonBlank returns the first non-blank trimmed value.
func topologyFirstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// ExtractObservabilityTopologyRows builds the #12236 Neo4j topology node and
// bridge rows for one scope generation from its observability.* facts. It is
// pure and deterministic. Correlation is exact-only: a bridge is emitted
// only when its full join key is present on the fact (exact datasource UID,
// exact single-value cluster/namespace/service label set, exact runbook
// repository URL, exact service-graph endpoint names). A label set with
// more than one distinct value is ambiguous and emits no bridge; a partial
// key emits no bridge; tombstoned facts emit nothing. Malformed facts are
// quarantined per-fact, matching the sibling extractors.
func ExtractObservabilityTopologyRows(
	envelopes []facts.Envelope,
) ([]map[string]any, []map[string]any, observabilityTopologyTally, []factdecode.QuarantinedFact, error) {
	tally := newObservabilityTopologyTally()
	acc := newTopologyNodeAccumulator()
	var candidateEdges []map[string]any
	var quarantined []factdecode.QuarantinedFact

	quarantine := func(env facts.Envelope, err error) error {
		q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
		if fatal != nil {
			return fatal
		}
		if isQuarantined {
			quarantined = append(quarantined, q)
		}
		return nil
	}

	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		var err error
		switch env.FactKind {
		case facts.ObservabilityObservedDashboardFactKind:
			err = extractTopologyDashboard(env, acc, &candidateEdges, &tally)
		case facts.ObservabilitySourceInstanceFactKind:
			err = extractTopologySourceInstance(env, acc, &tally)
		case facts.ObservabilityObservedRuleFactKind:
			err = extractTopologyRule(env, acc, &candidateEdges, &tally)
		case facts.ObservabilityObservedLogSignalFactKind:
			err = extractTopologyLogSignal(env, acc, &candidateEdges, &tally)
		case facts.ObservabilityObservedTraceSignalFactKind:
			err = extractTopologyTraceSignal(env, acc, &candidateEdges, &tally)
		case facts.ObservabilityServiceGraphEdgeFactKind:
			err = extractTopologyServiceGraph(env, acc, &candidateEdges, &tally)
		case facts.ObservabilityDeclaredDashboardFactKind,
			facts.ObservabilityDeclaredDatasourceFactKind,
			facts.ObservabilityDeclaredAlertRuleFactKind:
			err = extractTopologyDeclared(env, acc, &candidateEdges, &tally)
		default:
			continue
		}
		if err != nil {
			if qerr := quarantine(env, err); qerr != nil {
				return nil, nil, tally, nil, qerr
			}
		}
	}

	nodes := make([]map[string]any, 0, len(acc.byUID))
	for _, row := range acc.byUID {
		nodes = append(nodes, row)
		tally.nodes[row["label"].(string)]++
	}
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i]["uid"].(string) < nodes[j]["uid"].(string)
	})

	// An edge whose topology-owned endpoint lost the identity conflict (or
	// was never materialized) fails closed here; foreign endpoints are
	// MATCHed by the writer and need no extraction-side check.
	edges := make([]map[string]any, 0, len(candidateEdges))
	seen := map[string]struct{}{}
	for _, edge := range candidateEdges {
		if sourceUID, ok := edge["source_uid"].(string); ok && sourceUID != "" && !acc.has(sourceUID) {
			tally.skipped++
			continue
		}
		if topologyOwnedTarget(edge["target_label"]) {
			if targetKey, _ := edge["target_key"].(string); !acc.has(targetKey) {
				tally.skipped++
				continue
			}
		}
		dedupe := edgeDedupeKey(edge)
		if _, dup := seen[dedupe]; dup {
			continue
		}
		seen[dedupe] = struct{}{}
		edges = append(edges, edge)
		tally.edges[edge["relationship_type"].(string)]++
	}
	sort.Slice(edges, func(i, j int) bool { return edgeDedupeKey(edges[i]) < edgeDedupeKey(edges[j]) })
	return nodes, edges, tally, quarantined, nil
}

// topologyOwnedTarget reports whether a target label is one this extractor
// materializes, so a uid-keyed edge to it can be checked locally.
func topologyOwnedTarget(label any) bool {
	switch label {
	case topologyLabelObservabilitySrc, topologyLabelTempoService:
		return true
	default:
		return false
	}
}

// edgeDedupeKey renders one edge row's full identity for dedupe and sorting.
func edgeDedupeKey(edge map[string]any) string {
	parts := []string{"relationship_type", "source_label", "target_label", "source_uid", "source_key", "target_key", "cluster", "namespace", "repo_id"}
	out := make([]string, 0, len(parts))
	for _, key := range parts {
		value, _ := edge[key].(string)
		out = append(out, value)
	}
	return strings.Join(out, "|")
}

// extractTopologyDashboard handles one observed_dashboard fact: a dashboard
// node (or a datasource node for the datasource variant), its datasource
// edges, and its exact-label workload/namespace bridges.
func extractTopologyDashboard(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilityObservedDashboard(env)
	if err != nil {
		return err
	}
	resourceClass := strings.ToLower(topologyFirstNonBlank(derefOr(v.ObservabilityResourceClass), derefOr(v.ResourceClass)))
	if resourceClass == "folder" {
		tally.skipped++
		return nil
	}
	if resourceClass == "datasource" || derefOr(v.DatasourceType) != "" {
		uid := topologyFirstNonBlank(v.ProviderObjectUID, derefOr(v.DatasourceUID))
		if uid == "" {
			// A blank datasource identity would fabricate one shared
			// ObservabilitySource node keyed on the empty string for every
			// distinct blank datasource in the instance.
			tally.skipped++
			return nil
		}
		acc.add(sourceNodeRow(env, v.SourceInstanceID, uid, topologyFirstNonBlank(derefOr(v.Title), uid), topologyFirstNonBlank(derefOr(v.Provider), "grafana"), derefOr(v.DatasourceType), derefOr(v.SourceKind), derefOr(v.SanitizedURL)), tally)
		return nil
	}
	providerUID := topologyFirstNonBlank(v.ProviderObjectUID, derefOr(v.DashboardUID))
	if providerUID == "" {
		tally.skipped++
		return nil
	}
	uid := observabilityNodeUID(topologyLabelGrafanaDashboard, v.SourceInstanceID, providerUID)
	cluster := singleLabelValue(v.ReferencedLabels, "cluster")
	namespace := singleLabelValue(v.ReferencedLabels, "namespace")
	service := topologyFirstNonBlank(derefOr(v.ServiceRef), singleLabelValue(v.ReferencedLabels, "service", "app", "service_name"))
	row := map[string]any{
		"label": topologyLabelGrafanaDashboard, "uid": uid,
		"name": topologyFirstNonBlank(derefOr(v.Title), providerUID), "title": derefOr(v.Title),
		"provider":           topologyFirstNonBlank(derefOr(v.Provider), "grafana"),
		"source_instance_id": strings.TrimSpace(v.SourceInstanceID), "provider_uid": providerUID,
		"folder_title": derefOr(v.FolderTitle), "sanitized_url": derefOr(v.SanitizedURL),
		"cluster": cluster, "namespace": namespace, "service_name": service,
		"source_fact_id": env.FactID,
	}
	if !acc.add(row, tally) {
		return nil
	}
	for _, datasourceUID := range v.DatasourceUIDs {
		addDatasourceEdge(edges, topologyLabelGrafanaDashboard, uid, v.SourceInstanceID, datasourceUID)
	}
	addWorkloadBridges(edges, "OBSERVES_WORKLOAD", topologyLabelGrafanaDashboard, uid, cluster, namespace, service)
	addNamespaceBridge(edges, "OBSERVES_NAMESPACE", topologyLabelGrafanaDashboard, uid, cluster, namespace)
	return nil
}

// sourceNodeRow builds one ObservabilitySource node row.
func sourceNodeRow(env facts.Envelope, sourceInstanceID, providerUID, name, provider, datasourceType, sourceKind, sanitizedURL string) map[string]any {
	return map[string]any{
		"label": topologyLabelObservabilitySrc,
		"uid":   observabilityNodeUID(topologyLabelObservabilitySrc, sourceInstanceID, providerUID),
		"name":  name, "provider": provider,
		"source_instance_id": strings.TrimSpace(sourceInstanceID), "provider_uid": providerUID,
		"datasource_type": datasourceType, "source_kind": sourceKind, "sanitized_url": sanitizedURL,
		"source_fact_id": env.FactID,
	}
}

// extractTopologySourceInstance handles one source_instance fact.
func extractTopologySourceInstance(env facts.Envelope, acc *topologyNodeAccumulator, tally *observabilityTopologyTally) error {
	v, err := schemadecode.DecodeObservabilitySourceInstance(env)
	if err != nil {
		return err
	}
	providerUID := topologyFirstNonBlank(derefOr(v.ProviderObjectUID), derefOr(v.DatasourceUID))
	if providerUID == "" {
		tally.skipped++
		return nil
	}
	acc.add(sourceNodeRow(env, v.SourceInstanceID, providerUID,
		topologyFirstNonBlank(derefOr(v.Name), derefOr(v.ResourceName), providerUID),
		topologyFirstNonBlank(derefOr(v.Provider), derefOr(v.SourceKind), "observability"),
		derefOr(v.DatasourceType), derefOr(v.SourceKind), derefOr(v.SanitizedURL)), tally)
	return nil
}

// extractTopologyDeclared handles the git-declared dashboard, datasource,
// and alert-rule kinds through the shared metadata view. Declared facts
// carry identity UIDs but rarely label sets, so only node identity and
// exact datasource edges are extracted from this lane.
func extractTopologyDeclared(env facts.Envelope, acc *topologyNodeAccumulator, edges *[]map[string]any, tally *observabilityTopologyTally) error {
	view, err := decodeObservabilityMetadataView(env)
	if err != nil {
		return err
	}
	// The metadata view does not carry source_instance_id; the declared
	// lane's instance identity is the envelope's stable source anchor, read
	// from the payload through the typed decode in the observed lane. Use
	// the provider object identity alone under a declared-lane prefix so a
	// declared object never collides with a live source instance's node.
	sourceInstance := "declared:" + strings.TrimSpace(env.ScopeID)
	switch env.FactKind {
	case facts.ObservabilityDeclaredDashboardFactKind:
		providerUID := topologyFirstNonBlank(view.dashboardUID, view.providerObjectUID)
		if providerUID == "" {
			tally.skipped++
			return nil
		}
		uid := observabilityNodeUID(topologyLabelGrafanaDashboard, sourceInstance, providerUID)
		if acc.add(map[string]any{
			"label": topologyLabelGrafanaDashboard, "uid": uid,
			"name":               topologyFirstNonBlank(view.resourceName, providerUID),
			"provider":           topologyFirstNonBlank(view.provider, "grafana"),
			"source_instance_id": sourceInstance, "provider_uid": providerUID,
			"source_fact_id": env.FactID,
		}, tally) && view.datasourceUID != "" {
			addDatasourceEdge(edges, topologyLabelGrafanaDashboard, uid, sourceInstance, view.datasourceUID)
		}
	case facts.ObservabilityDeclaredDatasourceFactKind:
		providerUID := topologyFirstNonBlank(view.datasourceUID, view.providerObjectUID)
		if providerUID == "" {
			tally.skipped++
			return nil
		}
		acc.add(sourceNodeRow(env, sourceInstance, providerUID, topologyFirstNonBlank(view.resourceName, providerUID), topologyFirstNonBlank(view.provider, "grafana"), "", view.sourceKind, ""), tally)
	case facts.ObservabilityDeclaredAlertRuleFactKind:
		providerUID := topologyFirstNonBlank(view.alertRuleUID, view.providerObjectUID)
		name := topologyFirstNonBlank(view.ruleName, view.resourceName)
		if providerUID == "" && name == "" {
			tally.skipped++
			return nil
		}
		identity := topologyFirstNonBlank(providerUID, name)
		uid := observabilityNodeUID(topologyLabelAlertRule, sourceInstance, identity)
		if acc.add(map[string]any{
			"label": topologyLabelAlertRule, "uid": uid,
			"name": topologyFirstNonBlank(name, identity), "rule_group": view.ruleGroup,
			"provider":           topologyFirstNonBlank(view.provider, view.backendKind, "grafana"),
			"source_instance_id": sourceInstance, "provider_uid": identity,
			"source_fact_id": env.FactID,
		}, tally) && view.datasourceUID != "" {
			addDatasourceEdge(edges, topologyLabelAlertRule, uid, sourceInstance, view.datasourceUID)
		}
	}
	return nil
}

// singleLabelValue returns the one distinct value of a label across the
// sets and across every alias name, or "" when the label is absent or the
// aliases together carry more than one distinct value (ambiguous — the
// caller must not bridge on it). Aliases are alternate spellings of one
// key, so service=checkout with app=billing is a conflict, not a fallback.
func singleLabelValue(sets []observabilityv1.LabelValueSet, names ...string) string {
	distinct := map[string]struct{}{}
	for _, set := range sets {
		matched := false
		for _, want := range names {
			if strings.EqualFold(strings.TrimSpace(set.Name), want) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, value := range set.Values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				distinct[trimmed] = struct{}{}
			}
		}
	}
	if len(distinct) != 1 {
		return ""
	}
	for value := range distinct {
		return value
	}
	return ""
}
