// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// IncidentRoutingReadModelBinding declares this package's verified reducer
// consumption of incident_routing kinds projected into
// pagerduty_entities_current (#12235). Build-time metadata only.
var IncidentRoutingReadModelBinding = contract.Bind(contract.Binding{
	ID:         "readmodel/project_routing",
	FamilyID:   "incident_routing",
	ReducerDir: "go/internal/reducer/incident/readmodel",
	Symbol:     "Projector",
	Kinds: []string{
		"incident_routing.applied_pagerduty_resource",
		"incident_routing.coverage_warning",
		"incident_routing.observed_escalation_policy",
		"incident_routing.observed_integration",
		"incident_routing.observed_pagerduty_escalation_policy",
		"incident_routing.observed_pagerduty_integration",
		"incident_routing.observed_pagerduty_schedule",
		"incident_routing.observed_pagerduty_service",
		"incident_routing.observed_pagerduty_service_dependency",
		"incident_routing.observed_schedule",
		"incident_routing.observed_service",
		"incident_routing.observed_service_dependency",
	},
})

// IncidentContextReadModelBinding declares this package's verified reducer
// consumption of incident_context kinds projected into incidents_current
// (#12235). Build-time metadata only.
var IncidentContextReadModelBinding = contract.Bind(contract.Binding{
	ID:         "readmodel/project_context",
	FamilyID:   "incident_context",
	ReducerDir: "go/internal/reducer/incident/readmodel",
	Symbol:     "Projector",
	Kinds: []string{
		"incident.alert",
		"incident.record",
	},
})
