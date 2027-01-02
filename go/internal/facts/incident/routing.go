// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// IncidentRoutingAppliedPagerDutyResourceFactKind identifies one PagerDuty
	// routing resource observed from applied Terraform state.
	IncidentRoutingAppliedPagerDutyResourceFactKind = "incident_routing.applied_pagerduty_resource"
	// IncidentRoutingAppliedAlertRouteFactKind identifies one alert route
	// resource observed from applied Terraform state.
	IncidentRoutingAppliedAlertRouteFactKind = "incident_routing.applied_alert_route"
	// IncidentRoutingObservedPagerDutyServiceFactKind identifies one live
	// PagerDuty service observed from the PagerDuty REST API.
	IncidentRoutingObservedPagerDutyServiceFactKind = "incident_routing.observed_pagerduty_service"
	// IncidentRoutingObservedPagerDutyIntegrationFactKind identifies one live
	// PagerDuty service integration observed from the PagerDuty REST API.
	IncidentRoutingObservedPagerDutyIntegrationFactKind = "incident_routing.observed_pagerduty_integration"
	// IncidentRoutingObservedPagerDutyEscalationPolicyFactKind identifies one
	// live PagerDuty escalation policy observed from the PagerDuty REST API.
	IncidentRoutingObservedPagerDutyEscalationPolicyFactKind = "incident_routing.observed_pagerduty_escalation_policy"
	// IncidentRoutingObservedPagerDutyScheduleFactKind identifies one live
	// PagerDuty on-call schedule observed from the PagerDuty REST API.
	IncidentRoutingObservedPagerDutyScheduleFactKind = "incident_routing.observed_pagerduty_schedule"
	// IncidentRoutingObservedPagerDutyServiceDependencyFactKind identifies one
	// live PagerDuty service dependency observed from the PagerDuty REST API.
	IncidentRoutingObservedPagerDutyServiceDependencyFactKind = "incident_routing.observed_pagerduty_service_dependency"
	// IncidentRoutingObservedServiceFactKind identifies one live service
	// observed from any incident-routing provider API (#13821).
	IncidentRoutingObservedServiceFactKind = "incident_routing.observed_service"
	// IncidentRoutingObservedIntegrationFactKind identifies one live service
	// integration observed from any incident-routing provider API (#13821).
	IncidentRoutingObservedIntegrationFactKind = "incident_routing.observed_integration"
	// IncidentRoutingObservedEscalationPolicyFactKind identifies one live
	// escalation policy observed from any incident-routing provider API (#13821).
	IncidentRoutingObservedEscalationPolicyFactKind = "incident_routing.observed_escalation_policy"
	// IncidentRoutingObservedScheduleFactKind identifies one live on-call
	// schedule observed from any incident-routing provider API (#13821).
	IncidentRoutingObservedScheduleFactKind = "incident_routing.observed_schedule"
	// IncidentRoutingObservedServiceDependencyFactKind identifies one live
	// service dependency observed from any incident-routing provider API (#13821).
	IncidentRoutingObservedServiceDependencyFactKind = "incident_routing.observed_service_dependency"
	// IncidentRoutingCoverageWarningFactKind identifies bounded coverage gaps
	// while collecting incident-routing evidence.
	IncidentRoutingCoverageWarningFactKind = "incident_routing.coverage_warning"

	// IncidentRoutingSchemaVersionV1 is the first incident-routing source fact
	// schema.
	IncidentRoutingSchemaVersionV1 = "1.0.0"
)

var incidentRoutingFactKinds = []string{
	IncidentRoutingAppliedPagerDutyResourceFactKind,
	IncidentRoutingAppliedAlertRouteFactKind,
	IncidentRoutingObservedPagerDutyServiceFactKind,
	IncidentRoutingObservedPagerDutyIntegrationFactKind,
	IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
	IncidentRoutingObservedPagerDutyScheduleFactKind,
	IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
	IncidentRoutingObservedServiceFactKind,
	IncidentRoutingObservedIntegrationFactKind,
	IncidentRoutingObservedEscalationPolicyFactKind,
	IncidentRoutingObservedScheduleFactKind,
	IncidentRoutingObservedServiceDependencyFactKind,
	IncidentRoutingCoverageWarningFactKind,
}

var incidentRoutingSchemaVersions = map[string]string{
	IncidentRoutingAppliedPagerDutyResourceFactKind:           IncidentRoutingSchemaVersionV1,
	IncidentRoutingAppliedAlertRouteFactKind:                  IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedPagerDutyServiceFactKind:           IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedPagerDutyIntegrationFactKind:       IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedPagerDutyEscalationPolicyFactKind:  IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedPagerDutyScheduleFactKind:          IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedPagerDutyServiceDependencyFactKind: IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedServiceFactKind:                    IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedIntegrationFactKind:                IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedEscalationPolicyFactKind:           IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedScheduleFactKind:                   IncidentRoutingSchemaVersionV1,
	IncidentRoutingObservedServiceDependencyFactKind:          IncidentRoutingSchemaVersionV1,
	IncidentRoutingCoverageWarningFactKind:                    IncidentRoutingSchemaVersionV1,
}

// IncidentRoutingFactKinds returns accepted incident-routing source fact kinds
// in source-contract order.
func IncidentRoutingFactKinds() []string {
	return slices.Clone(incidentRoutingFactKinds)
}

// IncidentRoutingSchemaVersion returns the schema version for an
// incident-routing source fact kind.
func IncidentRoutingSchemaVersion(factKind string) (string, bool) {
	version, ok := incidentRoutingSchemaVersions[factKind]
	return version, ok
}

// IncidentRoutingFamilyDeclaration is the typed fact-family contract declaration for the
// incident_routing family (issue #6629). It is build-time metadata: the
// fact-kind-registry generator discovers it statically and derives
// the registry, shards, and catalog from it.
var IncidentRoutingFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "incident_routing",
	FactDir:                "go/internal/facts/incident",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "incident_routing_materialization",
	ProjectionHook:         "incident_routing_materialization",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/incidents/{incident_id}/context",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{Kind: "incident_routing.applied_alert_route", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.applied_alert_route.v1.schema.json", Disposition: "unconsumed", NoReducerReason: "Round-2 verified no real consumer: searches for the kind constant and wire literal across reducer, projector, query, storage, and relationships trees returned no consumption.", NoReducerEvidence: "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"},
		{Kind: "incident_routing.applied_pagerduty_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.applied_pagerduty_resource.v1.schema.json"},
		{Kind: "incident_routing.coverage_warning", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.coverage_warning.v1.schema.json"},
		{Kind: "incident_routing.observed_escalation_policy", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_escalation_policy.v1.schema.json"},
		{Kind: "incident_routing.observed_integration", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_integration.v1.schema.json"},
		{Kind: "incident_routing.observed_pagerduty_escalation_policy", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_pagerduty_escalation_policy.v1.schema.json"},
		{Kind: "incident_routing.observed_pagerduty_integration", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_pagerduty_integration.v1.schema.json"},
		{Kind: "incident_routing.observed_pagerduty_schedule", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_pagerduty_schedule.v1.schema.json"},
		{Kind: "incident_routing.observed_pagerduty_service", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_pagerduty_service.v1.schema.json"},
		{Kind: "incident_routing.observed_pagerduty_service_dependency", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_pagerduty_service_dependency.v1.schema.json"},
		{Kind: "incident_routing.observed_schedule", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_schedule.v1.schema.json"},
		{Kind: "incident_routing.observed_service", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_service.v1.schema.json"},
		{Kind: "incident_routing.observed_service_dependency", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/incident_routing.observed_service_dependency.v1.schema.json"},
	},
	Producers: []contract.Producer{
		{ID: "collector-pagerduty", Repository: "eshu-hq/eshu-collector-pagerduty", Path: ".", PlannedRepository: "", AuthorityMode: "core_issued_grant", Kinds: []string{"incident_routing.coverage_warning", "incident_routing.observed_escalation_policy", "incident_routing.observed_integration", "incident_routing.observed_pagerduty_escalation_policy", "incident_routing.observed_pagerduty_integration", "incident_routing.observed_pagerduty_schedule", "incident_routing.observed_pagerduty_service", "incident_routing.observed_pagerduty_service_dependency", "incident_routing.observed_schedule", "incident_routing.observed_service", "incident_routing.observed_service_dependency"}},
		{ID: "collector-terraform-state", Repository: "eshu-hq/eshu-collector-terraform-state", Path: ".", PlannedRepository: "", AuthorityMode: "core_issued_grant", Kinds: []string{"incident_routing.applied_alert_route", "incident_routing.applied_pagerduty_resource", "incident_routing.coverage_warning"}},
	},
})
