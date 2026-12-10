// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// Additional incident and incident_routing v1 fact-kind identifiers
// (eshu-hq/eshu-sdk#109). Split into its own file because fact_kinds.go is
// near the 500-line file cap.
const (
	// FactKindIncidentRoutingObservedPagerDutyEscalationPolicy is the
	// "incident_routing.observed_pagerduty_escalation_policy" fact kind.
	FactKindIncidentRoutingObservedPagerDutyEscalationPolicy = "incident_routing.observed_pagerduty_escalation_policy"

	// FactKindIncidentRoutingObservedPagerDutySchedule is the
	// "incident_routing.observed_pagerduty_schedule" fact kind.
	FactKindIncidentRoutingObservedPagerDutySchedule = "incident_routing.observed_pagerduty_schedule"

	// FactKindIncidentRoutingObservedPagerDutyServiceDependency is the
	// "incident_routing.observed_pagerduty_service_dependency" fact kind.
	FactKindIncidentRoutingObservedPagerDutyServiceDependency = "incident_routing.observed_pagerduty_service_dependency"

	// FactKindIncidentAlert is the "incident.alert" fact kind: a
	// credential-redacted summary of an alert grouped under a PagerDuty
	// incident.
	FactKindIncidentAlert = "incident.alert"
)
