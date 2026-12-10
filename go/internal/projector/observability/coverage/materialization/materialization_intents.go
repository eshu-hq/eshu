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
// decisions into canonical COVERS graph edges (issue #391 PR3) and, since
// #12236, its observability topology into Neo4j. The intent fires when any
// observability aws_resource fact is present (the only way a COVERS edge can
// exist) or when any observability.* source fact is present (the only way a
// topology node or bridge can exist). It is anchored to the earliest trigger
// fact in input order so the reducer claim is stable across reprojections
// of the same generation.
//
// The entity key intentionally matches the AWS resource materialization intent
// ("aws_resource_materialization:<scope>") so the coverage edge handler's
// readiness gate resolves the exact GraphProjectionPhaseCanonicalNodesCommitted
// row that #805 PR1 publishes for the same acceptance unit — coverage edges
// never project before the CloudResource nodes commit. Topology writes do
// not need that phase (their foreign endpoints are MATCHed, never created),
// and observability-only scopes are also covered by the correlation
// handler's topology path, whose claim carries no canonical-nodes gate.
func BuildObservabilityCoverageMaterializationReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstMatchingKindPredicate(
		observabilityMaterializationCandidateFactKind,
		observabilityMaterializationTriggerFact,
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	reason := "observability source facts observed"
	if envelope.FactKind == cloud.AWSResourceFactKind {
		reason = "aws observability resource facts observed"
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainObservabilityCoverageMaterialization,
		EntityKey:    "aws_resource_materialization:" + scopeValue.ScopeID,
		Reason:       reason,
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// observabilityMaterializationCandidateFactKind reports whether kind can
// ever satisfy the trigger: an aws_resource (still decoded per envelope) or
// any observability.* kind, including source_instance — a lone source
// instance materializes an ObservabilitySource node even though it proves
// no coverage signal, unlike the sibling correlation trigger.
func observabilityMaterializationCandidateFactKind(kind string) bool {
	if kind == cloud.AWSResourceFactKind {
		return true
	}
	_, ok := facts.ObservabilitySchemaVersion(kind)
	return ok
}

// observabilityMaterializationTriggerFact is the final per-envelope accept
// check: the AWS branch requires a closed-set observability resource type;
// every observability.* fact triggers topology materialization.
func observabilityMaterializationTriggerFact(envelope facts.Envelope) bool {
	if envelope.FactKind == cloud.AWSResourceFactKind {
		_, ok := observabilityResourceTypes[awsResourceTypeForEnvelope(envelope)]
		return ok
	}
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
