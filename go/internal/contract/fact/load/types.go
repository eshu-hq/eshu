// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package load

import "context"

// Fact-kind names the scoped loader filters on.
const (
	FactKindContentEntity       = "content_entity"
	FactKindFile                = "file"
	FactKindParsedFile          = "parsed_file_data"
	FactKindRepository          = "repository"
	FactKindCodeownersOwnership = "codeowners.ownership"
	FactKindSubmodulePin        = "submodule.pin"
)

// FactLoader loads fact envelopes for one scope generation.
type FactLoader[E any] interface {
	ListFacts(ctx context.Context, scopeID, generationID string) ([]E, error)
}

// ScopeGenerationPair names one scope generation a batched fact-kind read
// covers. An empty GenerationID is a real generation key: stores match it by
// empty-string equality, never by dropping the pair.
type ScopeGenerationPair struct {
	ScopeID      string
	GenerationID string
}

// ScopeGenerationFactKindLoader is an optional fast path for handlers that
// need one fact kind from many scope generations at once.
type ScopeGenerationFactKindLoader[E any] interface {
	ListFactsByKindForScopeGenerations(
		ctx context.Context,
		pairs []ScopeGenerationPair,
		factKind string,
	) ([]E, error)
}

// WorkloadCandidateSignalKeys names the parsed_file_data keys that can feed
// workload-candidate signals in workload extraction.
var WorkloadCandidateSignalKeys = []string{
	"k8s_resources",
	"argocd_applications",
	"argocd_applicationsets",
	"chart_type",
	"dockerfile_stages",
	"pipeline_calls",
	"artifact_type",
	"docker_compose_services",
	"cloudformation_resources",
	"cloudformation_parameters",
	"cloudformation_outputs",
	"cloudformation_cross_stack_imports",
	"cloudformation_cross_stack_exports",
}

// WorkloadCandidateArrayBucketKeys are the signal keys extraction reads as
// a list and counts only when it is non-empty.
var WorkloadCandidateArrayBucketKeys = []string{
	"k8s_resources",
	"argocd_applications",
	"argocd_applicationsets",
	"dockerfile_stages",
	"pipeline_calls",
	"docker_compose_services",
	"cloudformation_resources",
	"cloudformation_parameters",
	"cloudformation_outputs",
	"cloudformation_cross_stack_imports",
	"cloudformation_cross_stack_exports",
}

// WorkloadCandidatePresenceKeys are the signal keys extraction counts when
// the value renders to a non-blank string other than the nil marker.
var WorkloadCandidatePresenceKeys = []string{"chart_type"}

// WorkloadCandidateTokenKeys are the signal keys extraction counts only when
// the trimmed string value equals a known artifact type.
var WorkloadCandidateTokenKeys = []string{"artifact_type"}

// WorkloadCandidateProbe is an optional fast path for loaders that can tell
// cheaply whether one scope generation may hold workload candidates.
type WorkloadCandidateProbe interface {
	ScopeMayHoldWorkloadCandidates(ctx context.Context, scopeID, generationID string) (bool, error)
}
