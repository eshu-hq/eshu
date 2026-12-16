// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialization

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// observabilityResourceTypes is the closed set of AWS-native observability
// object resource types (issue #391). An intent to materialize COVERS edges is
// only worth enqueuing when at least one of these is present in the generation:
// without an observability object there can be no coverage edge. It mirrors the
// reducer's observabilityResourceSignals map so the trigger and the classifier
// agree on what counts as an observability object.
var observabilityResourceTypes = map[string]struct{}{
	"aws_cloudwatch_alarm":           {},
	"aws_cloudwatch_composite_alarm": {},
	"aws_cloudwatch_dashboard":       {},
	"aws_cloudwatch_logs_log_group":  {},
	"aws_xray_sampling_rule":         {},
	"aws_xray_group":                 {},
}

// BuildObservabilityCoverageMaterializationReducerIntent enqueues one reducer
// intent that projects the scope generation's exact observability coverage
// decisions into canonical COVERS graph edges (issue #391) and, since
// #12236, its observability topology into Neo4j. The intent fires when any
// observability aws_resource fact is present (the only way a COVERS edge can
// exist) or when any observability.* source fact is present (the only way a
// topology node or bridge can exist).
//
// AWS observability aws_resource facts are checked first so hybrid scopes
// carrying both aws_resource observability objects and observability.* facts
// emit Reason "aws observability resource facts observed" and EntityKey
// "aws_resource_materialization:<scope>", waiting on the
// GraphProjectionPhaseCanonicalNodesCommitted row that #805 PR1 publishes for
// the same acceptance unit so coverage edges never project before CloudResource
// nodes commit.
//
// Observability-only scopes (only observability.* facts, zero AWS
// observability aws_resource facts) emit Reason
// "observability source facts observed" and EntityKey
// "observability_topology:<scope>", bypassing the CloudResource readiness gate
// because no AWS resource phase ever publishes for them (#12876).
func BuildObservabilityCoverageMaterializationReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if envelope, ok := lookup.FirstOfKindMatching(
		cloud.AWSResourceFactKind,
		awsObservabilityResourceTriggerFact,
	); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeValue.ScopeID,
			GenerationID: generation.GenerationID,
			Domain:       reducer.DomainObservabilityCoverageMaterialization,
			EntityKey:    "aws_resource_materialization:" + scopeValue.ScopeID,
			Reason:       "aws observability resource facts observed",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	envelope, ok := lookup.FirstMatchingKindPredicate(
		observabilitySourceCandidateFactKind,
		observabilitySourceTriggerFact,
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainObservabilityCoverageMaterialization,
		EntityKey:    "observability_topology:" + scopeValue.ScopeID,
		Reason:       "observability source facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// awsObservabilityResourceTriggerFact reports whether an aws_resource envelope
// is one of the closed-set AWS-native observability object resource types.
func awsObservabilityResourceTriggerFact(envelope facts.Envelope) bool {
	if envelope.FactKind != cloud.AWSResourceFactKind {
		return false
	}
	_, ok := observabilityResourceTypes[awsResourceTypeForEnvelope(envelope)]
	return ok
}

// observabilitySourceCandidateFactKind reports whether kind is any
// observability.* fact kind, including source_instance — a lone source
// instance materializes an ObservabilitySource node even though it proves
// no coverage signal, unlike the sibling correlation trigger.
func observabilitySourceCandidateFactKind(kind string) bool {
	_, ok := facts.ObservabilitySchemaVersion(kind)
	return ok
}

// observabilitySourceTriggerFact accepts any observability.* envelope to
// trigger topology materialization.
func observabilitySourceTriggerFact(envelope facts.Envelope) bool {
	_, ok := facts.ObservabilitySchemaVersion(envelope.FactKind)
	return ok
}

// awsResourceTypeForEnvelope returns the resource_type string from an
// aws_resource fact payload, or empty when absent.
func awsResourceTypeForEnvelope(envelope facts.Envelope) string {
	resource, err := decodeAWSResource(envelope)
	if err != nil {
		return ""
	}
	return resource.ResourceType
}
