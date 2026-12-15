// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

// Observability and PagerDuty topology relationship types (#12236). These
// connect the live observability node labels (GrafanaDashboard,
// ObservabilitySource, AlertRule, LokiLogStream, TempoService) and the
// PagerDuty node labels (PagerDutyService, EscalationPolicy, OnCallSchedule,
// Incident) to each other and, through exact corroborated join keys only, to
// KubernetesWorkload, KubernetesNamespace, Workload, and Repository nodes
// owned by other writers.
const (
	// QueriesDatasource is the "QUERIES_DATASOURCE" graph relationship type
	// from a GrafanaDashboard or AlertRule to the ObservabilitySource
	// (datasource) it queries, by exact datasource UID.
	QueriesDatasource EdgeType = "QUERIES_DATASOURCE"
	// ObservesWorkload is the "OBSERVES_WORKLOAD" graph relationship type
	// from a GrafanaDashboard to the KubernetesWorkload or Workload it
	// observes, by exact cluster/namespace/name or unique workload name.
	ObservesWorkload EdgeType = "OBSERVES_WORKLOAD"
	// ObservesNamespace is the "OBSERVES_NAMESPACE" graph relationship type
	// from a GrafanaDashboard or AlertRule to the KubernetesNamespace it
	// observes, by exact cluster and namespace.
	ObservesNamespace EdgeType = "OBSERVES_NAMESPACE"
	// MonitorsWorkload is the "MONITORS_WORKLOAD" graph relationship type
	// from an AlertRule to the KubernetesWorkload or Workload it monitors.
	MonitorsWorkload EdgeType = "MONITORS_WORKLOAD"
	// MonitorsCloudResource is the "MONITORS_CLOUD_RESOURCE" graph
	// relationship type reserved for an AlertRule to the CloudResource it
	// monitors. No current observed-rule fact carries an exact
	// CloudResource uid or ARN join key, so no extractor or writer emits
	// it yet (#12236).
	MonitorsCloudResource EdgeType = "MONITORS_CLOUD_RESOURCE"
	// DocumentedIn is the "DOCUMENTED_IN" graph relationship type from an
	// AlertRule to the Repository its exact runbook_url names.
	DocumentedIn EdgeType = "DOCUMENTED_IN"
	// LogsFor is the "LOGS_FOR" graph relationship type from a LokiLogStream
	// to the KubernetesWorkload or Workload whose logs it carries.
	LogsFor EdgeType = "LOGS_FOR"
	// TracesWorkload is the "TRACES_WORKLOAD" graph relationship type from a
	// TempoService to the KubernetesWorkload or Workload it traces.
	TracesWorkload EdgeType = "TRACES_WORKLOAD"
	// ObservedCalls is the "OBSERVED_CALLS" graph relationship type between
	// two TempoService nodes a runtime service-graph fact observed calling
	// each other.
	ObservedCalls EdgeType = "OBSERVED_CALLS"
	// PagesService is the "PAGES_SERVICE" graph relationship type from an
	// AlertRule to the PagerDutyService an incident record proves it paged.
	PagesService EdgeType = "PAGES_SERVICE"
	// EscalatesVia is the "ESCALATES_VIA" graph relationship type from a
	// PagerDutyService to its EscalationPolicy, by exact policy ID.
	EscalatesVia EdgeType = "ESCALATES_VIA"
	// RoutesToSchedule is the "ROUTES_TO_SCHEDULE" graph relationship type
	// from an EscalationPolicy to an OnCallSchedule that names it.
	RoutesToSchedule EdgeType = "ROUTES_TO_SCHEDULE"
	// OwnedByRepo is the "OWNED_BY_REPO" graph relationship type from a
	// PagerDutyService to the Repository exact declared/applied/observed
	// routing convergence resolved as its owner.
	OwnedByRepo EdgeType = "OWNED_BY_REPO"
	// SupportsWorkload is the "SUPPORTS_WORKLOAD" graph relationship type
	// from a PagerDutyService to the Workload in its owning repository that
	// carries the service's exact name.
	SupportsWorkload EdgeType = "SUPPORTS_WORKLOAD"
	// DependsOnService is the "DEPENDS_ON_SERVICE" graph relationship type
	// from a dependent PagerDutyService to its supporting PagerDutyService,
	// by exact service IDs.
	DependsOnService EdgeType = "DEPENDS_ON_SERVICE"
	// AffectsService is the "AFFECTS_SERVICE" graph relationship type from
	// an Incident to the PagerDutyService it was opened on, by exact
	// service ID.
	AffectsService EdgeType = "AFFECTS_SERVICE"
	// TriggeredByRule is the "TRIGGERED_BY_RULE" graph relationship type
	// from an Incident to the uniquely named AlertRule that triggered it.
	TriggeredByRule EdgeType = "TRIGGERED_BY_RULE"
	// TriggeredByFinding is the "TRIGGERED_BY_FINDING" graph relationship
	// type from an Incident to the CloudSecurityFinding that triggered it
	// (#12857). The incident owns the edge because the matching evidence
	// (alert_key, summary, title) lives on the incident side.
	TriggeredByFinding EdgeType = "TRIGGERED_BY_FINDING"
	// CorrelatedChange is the "CORRELATED_CHANGE" graph relationship type
	// reserved for an Incident correlated to an exact change record. No
	// current fact kind carries an exact change join key, so no writer
	// emits it yet (#12236).
	CorrelatedChange EdgeType = "CORRELATED_CHANGE"
)
