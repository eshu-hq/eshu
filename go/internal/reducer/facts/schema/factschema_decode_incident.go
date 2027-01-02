// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
)

// DecodeIncidentRecord decodes one incident.record envelope into the typed
// incidentv1.IncidentRecord struct through the contracts seam, returning a
// self-classifying *factDecodeError when the payload is missing a required field
// (provider, provider_incident_id) or is otherwise malformed. It is the single
// reducer decode site for the incident.record kind: the incident-routing
// evidence builder decodes through here, and a missing required field is routed
// through partitionDecodeFailures so it dead-letters as a per-fact input_invalid
// quarantine rather than a silent empty-string incident identity.
func DecodeIncidentRecord(env facts.Envelope) (incidentv1.IncidentRecord, error) {
	record, err := factschema.DecodeIncidentRecord(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.IncidentRecord{}, decode.NewFactDecodeError(factschema.FactKindIncidentRecord, err)
	}
	return record, nil
}

// DecodeIncidentRoutingAppliedPagerDutyResource decodes one
// incident_routing.applied_pagerduty_resource envelope into the typed
// incidentv1.AppliedPagerDutyResource struct through the contracts seam,
// returning a self-classifying *factDecodeError when the payload is missing a
// required field (source_class, source_kind, outcome, resource_class,
// terraform_state_address, resource_type, resource_name, module_address,
// provider_address, scope_id, state_generation_id, state_lineage, backend_kind,
// locator_hash, declared_match_state, redaction_state). It is the single reducer
// decode site for this kind.
func DecodeIncidentRoutingAppliedPagerDutyResource(env facts.Envelope) (incidentv1.AppliedPagerDutyResource, error) {
	resource, err := factschema.DecodeIncidentRoutingAppliedPagerDutyResource(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.AppliedPagerDutyResource{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingAppliedPagerDutyResource, err)
	}
	return resource, nil
}

// DecodeIncidentRoutingObservedPagerDutyService decodes one
// incident_routing.observed_pagerduty_service envelope into the typed
// incidentv1.ObservedPagerDutyService struct through the contracts seam,
// returning a self-classifying *factDecodeError when the payload is missing a
// required field (provider, source_class, source_kind, outcome, resource_class,
// provider_object_id, scope_id, declared_match_state, redaction_state,
// service_id). It is the single reducer decode site for this kind.
func DecodeIncidentRoutingObservedPagerDutyService(env facts.Envelope) (incidentv1.ObservedPagerDutyService, error) {
	service, err := factschema.DecodeIncidentRoutingObservedPagerDutyService(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedPagerDutyService{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedPagerDutyService, err)
	}
	return service, nil
}

// DecodeIncidentRoutingCoverageWarning decodes one
// incident_routing.coverage_warning envelope into the typed
// incidentv1.CoverageWarning struct through the contracts seam, returning a
// self-classifying *factDecodeError when the payload is missing a required field
// (source_class, source_kind, outcome, resource_class, scope_id, reason,
// redaction_state, declared_match_state). It is the single reducer decode site
// for this kind.
func DecodeIncidentRoutingCoverageWarning(env facts.Envelope) (incidentv1.CoverageWarning, error) {
	warning, err := factschema.DecodeIncidentRoutingCoverageWarning(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.CoverageWarning{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingCoverageWarning, err)
	}
	return warning, nil
}

// DecodeIncidentRoutingObservedPagerDutyIntegration decodes one
// incident_routing.observed_pagerduty_integration envelope into the typed
// incidentv1.ObservedPagerDutyIntegration struct through the contracts seam.
func DecodeIncidentRoutingObservedPagerDutyIntegration(env facts.Envelope) (incidentv1.ObservedPagerDutyIntegration, error) {
	integration, err := factschema.DecodeIncidentRoutingObservedPagerDutyIntegration(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedPagerDutyIntegration{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedPagerDutyIntegration, err)
	}
	return integration, nil
}

// DecodeIncidentRoutingObservedPagerDutyEscalationPolicy decodes one
// incident_routing.observed_pagerduty_escalation_policy envelope into the typed
// incidentv1.ObservedPagerDutyEscalationPolicy struct through the contracts seam.
func DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env facts.Envelope) (incidentv1.ObservedPagerDutyEscalationPolicy, error) {
	policy, err := factschema.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedPagerDutyEscalationPolicy{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedPagerDutyEscalationPolicy, err)
	}
	return policy, nil
}

// DecodeIncidentRoutingObservedPagerDutySchedule decodes one
// incident_routing.observed_pagerduty_schedule envelope into the typed
// incidentv1.ObservedPagerDutySchedule struct through the contracts seam.
func DecodeIncidentRoutingObservedPagerDutySchedule(env facts.Envelope) (incidentv1.ObservedPagerDutySchedule, error) {
	schedule, err := factschema.DecodeIncidentRoutingObservedPagerDutySchedule(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedPagerDutySchedule{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedPagerDutySchedule, err)
	}
	return schedule, nil
}

// DecodeIncidentRoutingObservedPagerDutyServiceDependency decodes one
// incident_routing.observed_pagerduty_service_dependency envelope into the
// typed incidentv1.ObservedPagerDutyServiceDependency struct through the
// contracts seam.
func DecodeIncidentRoutingObservedPagerDutyServiceDependency(env facts.Envelope) (incidentv1.ObservedPagerDutyServiceDependency, error) {
	dep, err := factschema.DecodeIncidentRoutingObservedPagerDutyServiceDependency(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedPagerDutyServiceDependency{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedPagerDutyServiceDependency, err)
	}
	return dep, nil
}

// DecodeIncidentAlert decodes one incident.alert envelope into the typed
// incidentv1.IncidentAlert struct through the contracts seam.
func DecodeIncidentAlert(env facts.Envelope) (incidentv1.IncidentAlert, error) {
	alert, err := factschema.DecodeIncidentAlert(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.IncidentAlert{}, decode.NewFactDecodeError(factschema.FactKindIncidentAlert, err)
	}
	return alert, nil
}

// DecodeIncidentRoutingObservedService decodes one vendor-neutral
// incident_routing.observed_service envelope into the typed
// incidentv1.ObservedService struct through the contracts seam.
func DecodeIncidentRoutingObservedService(env facts.Envelope) (incidentv1.ObservedService, error) {
	service, err := factschema.DecodeIncidentRoutingObservedService(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedService{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedService, err)
	}
	return service, nil
}

// DecodeIncidentRoutingObservedIntegration decodes one vendor-neutral
// incident_routing.observed_integration envelope into the typed
// incidentv1.ObservedIntegration struct through the contracts seam.
func DecodeIncidentRoutingObservedIntegration(env facts.Envelope) (incidentv1.ObservedIntegration, error) {
	integration, err := factschema.DecodeIncidentRoutingObservedIntegration(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedIntegration{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedIntegration, err)
	}
	return integration, nil
}

// DecodeIncidentRoutingObservedEscalationPolicy decodes one vendor-neutral
// incident_routing.observed_escalation_policy envelope into the typed
// incidentv1.ObservedEscalationPolicy struct through the contracts seam.
func DecodeIncidentRoutingObservedEscalationPolicy(env facts.Envelope) (incidentv1.ObservedEscalationPolicy, error) {
	policy, err := factschema.DecodeIncidentRoutingObservedEscalationPolicy(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedEscalationPolicy{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedEscalationPolicy, err)
	}
	return policy, nil
}

// DecodeIncidentRoutingObservedSchedule decodes one vendor-neutral
// incident_routing.observed_schedule envelope into the typed
// incidentv1.ObservedSchedule struct through the contracts seam.
func DecodeIncidentRoutingObservedSchedule(env facts.Envelope) (incidentv1.ObservedSchedule, error) {
	schedule, err := factschema.DecodeIncidentRoutingObservedSchedule(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedSchedule{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedSchedule, err)
	}
	return schedule, nil
}

// DecodeIncidentRoutingObservedServiceDependency decodes one vendor-neutral
// incident_routing.observed_service_dependency envelope into the typed
// incidentv1.ObservedServiceDependency struct through the contracts seam.
func DecodeIncidentRoutingObservedServiceDependency(env facts.Envelope) (incidentv1.ObservedServiceDependency, error) {
	dep, err := factschema.DecodeIncidentRoutingObservedServiceDependency(FactschemaEnvelope(env))
	if err != nil {
		return incidentv1.ObservedServiceDependency{}, decode.NewFactDecodeError(factschema.FactKindIncidentRoutingObservedServiceDependency, err)
	}
	return dep, nil
}
