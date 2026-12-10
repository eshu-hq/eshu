// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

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
	topologyCloudResourceLabel    = "CloudResource"
	topologyK8sNamespaceLabel     = "KubernetesNamespace"
	topologyK8sWorkloadLabel      = "KubernetesWorkload"
	topologyRepositoryLabel       = "Repository"
	topologyWorkloadLabel         = "Workload"
	canonicalPhaseObsTopology     = "observability_topology"
	canonicalPhasePagerDutyTopo   = "pagerduty_topology"
	observabilityTopologyEdgeName = "OBSERVABILITY_TOPOLOGY"
	pagerDutyTopologyEdgeName     = "PAGERDUTY_TOPOLOGY"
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
	// topologyMatchRemoteURL resolves Repository by exact remote_url.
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
	string(edgetype.MonitorsCloudResource): {
		{AlertRuleLabel, topologyCloudResourceLabel, topologyMatchUID, topologyMatchUID},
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
}

var topologyEdgeDescriptions = map[string]string{
	string(edgetype.QueriesDatasource):     "dashboard or alert rule to queried datasource bridge (#12236)",
	string(edgetype.ObservesWorkload):      "dashboard to observed workload bridge (#12236)",
	string(edgetype.ObservesNamespace):     "dashboard or alert rule to observed namespace bridge (#12236)",
	string(edgetype.MonitorsWorkload):      "alert rule to monitored workload bridge (#12236)",
	string(edgetype.MonitorsCloudResource): "alert rule to monitored cloud resource bridge (#12236)",
	string(edgetype.DocumentedIn):          "alert rule to runbook repository bridge (#12236)",
	string(edgetype.LogsFor):               "Loki stream to workload bridge (#12236)",
	string(edgetype.TracesWorkload):        "Tempo service to traced workload bridge (#12236)",
	string(edgetype.ObservedCalls):         "runtime service-graph call edge (#12236)",
	string(edgetype.PagesService):          "alert rule to PagerDuty service bridge (#12236)",
	string(edgetype.EscalatesVia):          "PagerDuty service to escalation policy edge (#12236)",
	string(edgetype.RoutesToSchedule):      "escalation policy to on-call schedule edge (#12236)",
	string(edgetype.OwnedByRepo):           "PagerDuty service to owning repository bridge (#12236)",
	string(edgetype.SupportsWorkload):      "PagerDuty service to supported workload bridge (#12236)",
	string(edgetype.DependsOnService):      "PagerDuty service dependency edge (#12236)",
	string(edgetype.AffectsService):        "incident to affected PagerDuty service edge (#12236)",
	string(edgetype.TriggeredByRule):       "incident to triggering alert rule bridge (#12236)",
}

// ObservabilityTopologyRelationshipTypes returns the closed #12236 edge
// vocabulary keyed by type with a short reason, for registry consumers.
func ObservabilityTopologyRelationshipTypes() map[string]string {
	out := make(map[string]string, len(topologyEdgeDescriptions))
	for relType, desc := range topologyEdgeDescriptions {
		out[relType] = desc + " (edge/writer/observability_topology_vocabulary.go)"
	}
	return out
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
