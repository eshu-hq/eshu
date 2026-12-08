// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildCloudSecurityFindingMaterializationReducerIntent builds the single
// scope-generation work item that materializes normalized cloud security
// findings and their resource AFFECTS edges whenever at least one
// cloud_security_finding fact is present in the generation.
func BuildCloudSecurityFindingMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(alwaysTriggerSecurityFindingFact, cloud.SecurityFindingFactKind)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainCloudSecurityFindingMaterialization,
		EntityKey:    string(reducer.DomainCloudSecurityFindingMaterialization) + ":" + scopeID,
		Reason:       "cloud security finding facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

func alwaysTriggerSecurityFindingFact(facts.Envelope) bool {
	return true
}
