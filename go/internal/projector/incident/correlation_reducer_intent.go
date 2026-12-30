// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	projectordecode "github.com/eshu-hq/eshu/go/internal/projector/decode"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildReducerIntent enqueues one DomainIncidentRepositoryCorrelation reducer
// intent when a scope generation carries PagerDuty incident-routing evidence
// (including applied_pagerduty_resource emitted from Terraform state) or a
// terraform_state_resource fact describing a PagerDuty resource. Non-PagerDuty
// Terraform state resources do not trigger the intent. The intent is anchored
// to the earliest matching candidate fact in original input order so the
// reducer claim stays stable across reprojections.
func BuildIncidentCorrelationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstMatchingKindPredicate(isCandidateKind, isTriggerFact)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainIncidentRepositoryCorrelation,
		EntityKey:    "incident_repository_correlation:" + scopeID,
		Reason:       "terraform state or pagerduty routing evidence observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

func isCandidateKind(kind string) bool {
	if kind == cloud.TerraformStateResourceFactKind {
		return true
	}
	_, ok := factsincident.IncidentRoutingSchemaVersion(kind)
	return ok
}

func isTriggerFact(envelope facts.Envelope) bool {
	if envelope.FactKind == cloud.TerraformStateResourceFactKind {
		return isPagerDutyTerraformStateResource(envelope)
	}
	_, ok := factsincident.IncidentRoutingSchemaVersion(envelope.FactKind)
	return ok
}

func isPagerDutyTerraformStateResource(envelope facts.Envelope) bool {
	resource, err := projectordecode.TerraformStateResource(envelope)
	if err != nil {
		return false
	}
	if resource.ResourceType != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(*resource.ResourceType)), "pagerduty_") {
		return true
	}
	if resource.Provider != nil && strings.Contains(strings.ToLower(strings.TrimSpace(*resource.Provider)), "pagerduty") {
		return true
	}
	return false
}
