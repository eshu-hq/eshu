// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

// Observability and PagerDuty topology labels (#12236). Every label here is
// sole-created by the topology writers in this file's sibling, MERGEd by uid
// under the uid uniqueness constraints registered in
// go/internal/graph/schema_tables.go.
const (
	// GrafanaDashboardLabel labels live Grafana dashboard nodes.
	GrafanaDashboardLabel = "GrafanaDashboard"
	// ObservabilitySourceLabel labels datasource/source-instance nodes.
	ObservabilitySourceLabel = "ObservabilitySource"
	// AlertRuleLabel labels Grafana/Mimir alert rule nodes.
	AlertRuleLabel = "AlertRule"
	// LokiLogStreamLabel labels live Loki log stream nodes.
	LokiLogStreamLabel = "LokiLogStream"
	// TempoServiceLabel labels traced runtime service nodes.
	TempoServiceLabel = "TempoService"
	// PagerDutyServiceLabel labels live PagerDuty service nodes.
	PagerDutyServiceLabel = "PagerDutyService"
	// EscalationPolicyLabel labels PagerDuty escalation policy nodes.
	EscalationPolicyLabel = "EscalationPolicy"
	// OnCallScheduleLabel labels PagerDuty on-call schedule nodes.
	OnCallScheduleLabel = "OnCallSchedule"
	// IncidentLabel labels provider incident record nodes.
	IncidentLabel = "Incident"
)

// Foreign labels the topology bridges MATCH but never create.
const (
	topologyK8sNamespaceLabel         = "KubernetesNamespace"
	topologyK8sWorkloadLabel          = "KubernetesWorkload"
	topologyRepositoryLabel           = "Repository"
	topologyWorkloadLabel             = "Workload"
	topologyCloudSecurityFindingLabel = "CloudSecurityFinding"
	canonicalPhaseObsTopology         = "observability_topology"
	// PhasePagerDutyTopology is the statement metadata phase for PagerDuty topology writes.
	PhasePagerDutyTopology        = "pagerduty_topology"
	observabilityTopologyEdgeName = "OBSERVABILITY_TOPOLOGY"
	// PagerDutyTopologyEdgeName is the statement metadata entity label for PagerDuty topology writes.
	PagerDutyTopologyEdgeName = "PAGERDUTY_TOPOLOGY"
)

// topologyNodeCommonProperties are carried by every topology node row. The
// set is closed on purpose: it is the redaction fence that keeps log bodies,
// trace payloads, credentials, routing keys, and private contact data out of
// Neo4j properties (#12236). A row key outside the common set plus its
// label's extras is rejected, never written.
var topologyNodeCommonProperties = []string{
	"uid", "id", "name", "provider", "source_instance_id", "provider_uid",
	"provider_id", "source_fact_id", "scope_id", "generation_id", "evidence_source",
}

// topologyNodeLabels maps each topology label to its label-specific
// allowlisted properties. Only sanitized structural identifiers belong here:
// titles, names, allowlisted labels, and sanitized or runbook URLs.
var topologyNodeLabels = map[string][]string{
	GrafanaDashboardLabel:    {"title", "folder_title", "sanitized_url", "cluster", "namespace", "service_name"},
	ObservabilitySourceLabel: {"datasource_type", "source_kind", "sanitized_url"},
	AlertRuleLabel:           {"title", "rule_group", "severity", "state", "sanitized_url", "runbook_url", "cluster", "namespace", "service_name"},
	LokiLogStreamLabel:       {"cluster", "namespace", "service_name", "app"},
	TempoServiceLabel:        {"service_name", "cluster", "namespace", "environment"},
	PagerDutyServiceLabel:    {"status", "service_type", "sanitized_url"},
	EscalationPolicyLabel:    {"sanitized_url"},
	OnCallScheduleLabel:      {"sanitized_url", "time_zone"},
	IncidentLabel:            {"title", "status", "severity", "urgency", "sanitized_url", "service_id"},
}

// topologyNodeLabelsSorted returns the topology node labels in sorted order.
func topologyNodeLabelsSorted() []string {
	out := make([]string, 0, len(topologyNodeLabels))
	for label := range topologyNodeLabels {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// topologyDeclaredProperties returns the closed property set of label.
func topologyDeclaredProperties(label string) ([]string, bool) {
	extra, ok := topologyNodeLabels[label]
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(topologyNodeCommonProperties)+len(extra))
	out = append(out, topologyNodeCommonProperties...)
	return append(out, extra...), true
}

// topologyMatchKind names how one edge endpoint is resolved in Cypher. Every
// kind except the two unique-constraint kinds resolves through a collect +
// size(targets) = 1 guard, so an ambiguous exact key writes no edge.
type topologyMatchKind string

const (
	// topologyMatchUID resolves by the uid uniqueness constraint.
	topologyMatchUID topologyMatchKind = "uid"
	// topologyMatchRepositoryID resolves Repository by its id constraint.
	topologyMatchRepositoryID topologyMatchKind = "repository_id"
	// topologyMatchProviderID resolves by exact provider_id, uniquely.
	topologyMatchProviderID topologyMatchKind = "provider_id"
	// topologyMatchName resolves by exact name, uniquely.
	topologyMatchName topologyMatchKind = "name"
	// topologyMatchK8sWorkload resolves by exact cluster/namespace/name.
	topologyMatchK8sWorkload topologyMatchKind = "k8s_workload"
	// topologyMatchK8sNamespace resolves by exact cluster/namespace.
	topologyMatchK8sNamespace topologyMatchKind = "k8s_namespace"
	// topologyMatchWorkloadNameRepo resolves Workload by exact name+repo_id.
	topologyMatchWorkloadNameRepo topologyMatchKind = "workload_name_repo"
	// topologyMatchRemoteURL resolves Repository by exact
	// normalized_remote_url: the bridge's target key is a normalized HTTPS
	// URL, while the raw remote_url keeps the collector's .git or SCP form.
	topologyMatchRemoteURL topologyMatchKind = "remote_url"
)

// topologyEdgeShape is one allowed (source, target, source match, target
// match) combination for an edge type.
type topologyEdgeShape struct {
	source, target         string
	sourceKind, targetKind topologyMatchKind
}

// topologyEdgeVocabulary is the closed #12236 edge vocabulary. Labels and
// relationship types are interpolated into Cypher text, so a row outside
// this vocabulary is rejected before any statement is built.
var topologyEdgeVocabulary = map[string][]topologyEdgeShape{
	string(edgetype.QueriesDatasource): {
		{GrafanaDashboardLabel, ObservabilitySourceLabel, topologyMatchUID, topologyMatchUID},
		{AlertRuleLabel, ObservabilitySourceLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.ObservesWorkload): {
		{GrafanaDashboardLabel, topologyK8sWorkloadLabel, topologyMatchUID, topologyMatchK8sWorkload},
		{GrafanaDashboardLabel, topologyWorkloadLabel, topologyMatchUID, topologyMatchName},
	},
	string(edgetype.ObservesNamespace): {
		{GrafanaDashboardLabel, topologyK8sNamespaceLabel, topologyMatchUID, topologyMatchK8sNamespace},
		{AlertRuleLabel, topologyK8sNamespaceLabel, topologyMatchUID, topologyMatchK8sNamespace},
	},
	string(edgetype.MonitorsWorkload): {
		{AlertRuleLabel, topologyK8sWorkloadLabel, topologyMatchUID, topologyMatchK8sWorkload},
		{AlertRuleLabel, topologyWorkloadLabel, topologyMatchUID, topologyMatchName},
	},
	string(edgetype.DocumentedIn): {
		{AlertRuleLabel, topologyRepositoryLabel, topologyMatchUID, topologyMatchRemoteURL},
	},
	string(edgetype.LogsFor): {
		{LokiLogStreamLabel, topologyK8sWorkloadLabel, topologyMatchUID, topologyMatchK8sWorkload},
		{LokiLogStreamLabel, topologyWorkloadLabel, topologyMatchUID, topologyMatchName},
	},
	string(edgetype.TracesWorkload): {
		{TempoServiceLabel, topologyK8sWorkloadLabel, topologyMatchUID, topologyMatchK8sWorkload},
		{TempoServiceLabel, topologyWorkloadLabel, topologyMatchUID, topologyMatchName},
	},
	string(edgetype.ObservedCalls): {
		{TempoServiceLabel, TempoServiceLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.PagesService): {
		{AlertRuleLabel, PagerDutyServiceLabel, topologyMatchUID, topologyMatchProviderID},
		{AlertRuleLabel, PagerDutyServiceLabel, topologyMatchName, topologyMatchProviderID},
	},
	string(edgetype.EscalatesVia): {
		{PagerDutyServiceLabel, EscalationPolicyLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.RoutesToSchedule): {
		{EscalationPolicyLabel, OnCallScheduleLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.OwnedByRepo): {
		{PagerDutyServiceLabel, topologyRepositoryLabel, topologyMatchUID, topologyMatchRepositoryID},
	},
	string(edgetype.SupportsWorkload): {
		{PagerDutyServiceLabel, topologyWorkloadLabel, topologyMatchUID, topologyMatchWorkloadNameRepo},
	},
	string(edgetype.DependsOnService): {
		{PagerDutyServiceLabel, PagerDutyServiceLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.AffectsService): {
		{IncidentLabel, PagerDutyServiceLabel, topologyMatchUID, topologyMatchUID},
	},
	string(edgetype.TriggeredByRule): {
		{IncidentLabel, AlertRuleLabel, topologyMatchUID, topologyMatchName},
	},
	string(edgetype.TriggeredByFinding): {
		{IncidentLabel, topologyCloudSecurityFindingLabel, topologyMatchUID, topologyMatchUID},
	},
}

// topologyAllowedShape resolves the unique vocabulary shape for a row's
// (type, source label, target label, source kind) or reports none. When a
// type allows the same label pair under two source kinds (PAGES_SERVICE),
// the row's explicit source_match_kind disambiguates.
func topologyAllowedShape(relType, source, target, sourceKind string) (topologyEdgeShape, bool) {
	for _, shape := range topologyEdgeVocabulary[relType] {
		if shape.source == source && shape.target == target && (sourceKind == "" || string(shape.sourceKind) == sourceKind) {
			return shape, true
		}
	}
	return topologyEdgeShape{}, false
}

// topologySourceLabels returns every label that sources a topology edge.
func topologySourceLabels() []string {
	seen := map[string]struct{}{}
	for _, shapes := range topologyEdgeVocabulary {
		for _, shape := range shapes {
			seen[shape.source] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for label := range seen {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// topologyAlternationForSource is the sorted type alternation one source
// label can emit, used by the scoped retracts.
func topologyAlternationForSource(label string) string {
	set := map[string]struct{}{}
	for relType, shapes := range topologyEdgeVocabulary {
		for _, shape := range shapes {
			if shape.source == label {
				set[relType] = struct{}{}
			}
		}
	}
	types := make([]string, 0, len(set))
	for relType := range set {
		types = append(types, relType)
	}
	sort.Strings(types)
	return strings.Join(types, "|")
}

// topologyTargetLabelsForSource returns the sorted label disjunction of every
// target the vocabulary allows from label. The retracts name it so they can
// only reach this writer's own target labels: an AlertRule's
// DOCUMENTED_IN edge to a DocumentationDocument belongs to the documentation
// writer and is never in this set (#12263).
func topologyTargetLabelsForSource(label string) string {
	set := map[string]struct{}{}
	for _, shapes := range topologyEdgeVocabulary {
		for _, shape := range shapes {
			if shape.source == label {
				set[shape.target] = struct{}{}
			}
		}
	}
	labels := make([]string, 0, len(set))
	for target := range set {
		labels = append(labels, target)
	}
	sort.Strings(labels)
	return strings.Join(labels, "|")
}
