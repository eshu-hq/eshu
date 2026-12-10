// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"fmt"
	"strings"
)

// topologyNodeUpsertCypherByLabel holds one static Cypher upsert template
// per topology label. Static templates (rather than a generated SET list)
// keep the write literals parseable by the index-key guard and the Ifá port
// scan, mirroring the kubernetes/topology writer. MERGE identity is uid
// alone; every declared property is SET from the row, and the writer fills
// a missing key with nil so a lost property is cleared, not left stale.
var topologyNodeUpsertCypherByLabel = map[string]string{
	GrafanaDashboardLabel: `UNWIND $rows AS row
MERGE (n:GrafanaDashboard {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.title = row.title,
    n.folder_title = row.folder_title,
    n.sanitized_url = row.sanitized_url,
    n.cluster = row.cluster,
    n.namespace = row.namespace,
    n.service_name = row.service_name`,
	ObservabilitySourceLabel: `UNWIND $rows AS row
MERGE (n:ObservabilitySource {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.datasource_type = row.datasource_type,
    n.source_kind = row.source_kind,
    n.sanitized_url = row.sanitized_url`,
	AlertRuleLabel: `UNWIND $rows AS row
MERGE (n:AlertRule {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.title = row.title,
    n.rule_group = row.rule_group,
    n.severity = row.severity,
    n.state = row.state,
    n.sanitized_url = row.sanitized_url,
    n.runbook_url = row.runbook_url,
    n.cluster = row.cluster,
    n.namespace = row.namespace,
    n.service_name = row.service_name`,
	LokiLogStreamLabel: `UNWIND $rows AS row
MERGE (n:LokiLogStream {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.cluster = row.cluster,
    n.namespace = row.namespace,
    n.service_name = row.service_name,
    n.app = row.app`,
	TempoServiceLabel: `UNWIND $rows AS row
MERGE (n:TempoService {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.service_name = row.service_name,
    n.cluster = row.cluster,
    n.namespace = row.namespace,
    n.environment = row.environment`,
	PagerDutyServiceLabel: `UNWIND $rows AS row
MERGE (n:PagerDutyService {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.status = row.status,
    n.service_type = row.service_type,
    n.sanitized_url = row.sanitized_url`,
	EscalationPolicyLabel: `UNWIND $rows AS row
MERGE (n:EscalationPolicy {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.sanitized_url = row.sanitized_url`,
	OnCallScheduleLabel: `UNWIND $rows AS row
MERGE (n:OnCallSchedule {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.sanitized_url = row.sanitized_url,
    n.time_zone = row.time_zone`,
	IncidentLabel: `UNWIND $rows AS row
MERGE (n:Incident {uid: row.uid})
SET n.id = row.id,
    n.name = row.name,
    n.provider = row.provider,
    n.source_instance_id = row.source_instance_id,
    n.provider_uid = row.provider_uid,
    n.provider_id = row.provider_id,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.title = row.title,
    n.status = row.status,
    n.severity = row.severity,
    n.urgency = row.urgency,
    n.sanitized_url = row.sanitized_url,
    n.service_id = row.service_id`,
}

// topologyNodeUpsertCypher returns the static upsert template for label.
func topologyNodeUpsertCypher(label string) string {
	return topologyNodeUpsertCypherByLabel[label]
}

// topologyEdgeUpsertCypher builds the batched edge upsert for one shape. Both
// endpoints are MATCHed, never MERGEd, so a missing endpoint writes nothing.
// Endpoints resolved by a non-unique exact key go through a collect +
// size(...) = 1 guard: zero matches (absent) and multiple matches
// (ambiguous) both write no edge — the fail-closed correlation contract.
func topologyEdgeUpsertCypher(relType string, shape topologyEdgeShape) string {
	var b strings.Builder
	b.WriteString("UNWIND $rows AS row\n")
	b.WriteString(topologyEndpointSegment("source", shape.source, shape.sourceKind, "row, "))
	b.WriteString(topologyEndpointSegment("target", shape.target, shape.targetKind, "row, source, "))
	fmt.Fprintf(&b, "MERGE (source)-[rel:%s]->(target)\n", relType)
	b.WriteString(`SET rel.resolution_method = row.resolution_method,
    rel.target_key = row.target_key,
    rel.keep_key = row.keep_key,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`)
	return b.String()
}

// topologyEndpointSegment renders one endpoint's MATCH (plus the uniqueness
// guard when the match kind needs it). carry lists the WITH variables bound
// before this segment ("row, " for the source, "row, source, " for the
// target).
func topologyEndpointSegment(variable, label string, kind topologyMatchKind, carry string) string {
	plural := variable + "s"
	switch kind {
	case topologyMatchUID:
		key := "row.target_key"
		if variable == "source" {
			key = "row.source_uid"
		}
		return fmt.Sprintf("MATCH (%s:%s {uid: %s})\n", variable, label, key)
	case topologyMatchRepositoryID:
		return fmt.Sprintf("MATCH (%s:%s {id: row.target_key})\n", variable, label)
	case topologyMatchProviderID, topologyMatchName, topologyMatchK8sWorkload,
		topologyMatchK8sNamespace, topologyMatchWorkloadNameRepo, topologyMatchRemoteURL:
		// Guarded kinds continue to the predicate segment below.
	}
	predicates := topologyMatchPredicates(variable, kind)
	key := "row.target_key"
	if variable == "source" {
		key = "row.source_key"
	}
	predicates = strings.ReplaceAll(predicates, "row.target_key", key)
	return fmt.Sprintf("MATCH (%s:%s)\nWHERE %s\nWITH %scollect(%s) AS %s\nWHERE size(%s) = 1\nWITH %s%s[0] AS %s\n",
		variable, label, predicates, carry, variable, plural, plural, carry, plural, variable)
}

// topologyMatchPredicates returns the exact-equality WHERE body for one
// guarded match kind. Property names are fixed here per kind, never taken
// from row data; only parameter values come from the row.
func topologyMatchPredicates(variable string, kind topologyMatchKind) string {
	switch kind {
	case topologyMatchProviderID:
		return variable + ".provider_id = row.target_key"
	case topologyMatchName:
		return variable + ".name = row.target_key"
	case topologyMatchK8sWorkload:
		return variable + ".cluster_id = row.cluster AND " +
			variable + ".namespace = row.namespace AND " +
			variable + ".name = row.target_key"
	case topologyMatchK8sNamespace:
		return variable + ".cluster_id = row.cluster AND " +
			variable + ".namespace = row.target_key"
	case topologyMatchWorkloadNameRepo:
		return variable + ".name = row.target_key AND " +
			variable + ".repo_id = row.repo_id"
	case topologyMatchRemoteURL:
		return variable + ".remote_url = row.target_key"
	default:
		return "false"
	}
}

// topologyDesiredSetRetractCypher deletes this writer's edges from one named
// source whose keep_key the current generation no longer supports. Like the
// generation sweeps it runs only for a complete generation: a delta
// generation does not enumerate a source's full fact set, so a keep_key
// absent from the delta is not evidence the edge is gone.
func topologyDesiredSetRetractCypher(label string) string {
	return fmt.Sprintf(`UNWIND $rows AS row
MATCH (source:%s {uid: row.source_uid})-[rel:%s]->()
WHERE rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND NOT rel.keep_key IN row.keep_keys
DELETE rel`, label, topologyAlternationForSource(label))
}

// topologyStaleEdgeSweepCypher deletes this writer's prior-generation edges
// from every source of one label in the scope. It runs only for a complete
// generation: a delta generation does not enumerate the full source set, so
// a missing edge there is not evidence the edge is gone.
func topologyStaleEdgeSweepCypher(label string) string {
	return fmt.Sprintf(`MATCH (source:%s)-[rel:%s]->()
WHERE rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`, label, topologyAlternationForSource(label))
}

// topologyStaleNodeSweepCypher removes this writer's prior-generation nodes
// of one sole-created label in the scope, edges cascading. Complete
// generations only, for the same reason as the edge sweep.
func topologyStaleNodeSweepCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s)
WHERE n.scope_id = $scope_id
  AND n.evidence_source = $evidence_source
  AND coalesce(n.generation_id, '') <> $generation_id
DETACH DELETE n`, label)
}

// ObservabilityTopologyRetractVariants returns every held topology retract
// statement, for registry consumers in the materialized-edge contract.
func ObservabilityTopologyRetractVariants() []string {
	var out []string
	for _, label := range topologySourceLabels() {
		out = append(out, topologyDesiredSetRetractCypher(label), topologyStaleEdgeSweepCypher(label))
	}
	for _, label := range topologyNodeLabelsSorted() {
		out = append(out, topologyStaleNodeSweepCypher(label))
	}
	return out
}
