// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"time"
)

// Domain name strings shared with storage packages that must not import
// go/internal/reducer or go/internal/reducer/contract directly.
const (
	DomainNameDeployableUnitCorrelation            = "deployable_unit_correlation"
	DomainNameWorkloadMaterialization              = "workload_materialization"
	DomainNameServiceCatalogCorrelation            = "service_catalog_correlation"
	DomainNameAWSCloudRuntimeDrift                 = "aws_cloud_runtime_drift"
	DomainNameContainerImageIdentity               = "container_image_identity"
	DomainNameKubernetesCorrelationMaterialization = "kubernetes_correlation_materialization"
	DomainNameKubernetesTopologyMaterialization    = "kubernetes_topology_materialization"
)

// Reducer readiness and shutdown failure classes shared between reducer
// handlers and storage queue/waiting predicates.
const (
	DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass       = "deployable_unit_correlation_canonical_nodes_not_ready"
	DeployableUnitCorrelationResolutionNotReadyFailureClass           = "deployable_unit_correlation_resolution_not_ready"
	WorkloadMaterializationResolutionNotReadyFailureClass             = "workload_materialization_resolution_not_ready"
	WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass = "workload_materialization_deployment_source_target_not_ready"
	AWSRelationshipEC2InstanceNodesNotReadyFailureClass               = "aws_relationship_ec2_instance_nodes_not_ready"
	AWSRelationshipTargetNotReadyFailureClass                         = "aws_relationship_target_not_ready"
	AWSRelationshipNodesNotReadyFailureClass                          = "aws_relationship_nodes_not_ready"
	AzureRelationshipNodesNotReadyFailureClass                        = "azure_relationship_nodes_not_ready"
	GCPRelationshipNodesNotReadyFailureClass                          = "gcp_relationship_nodes_not_ready"
	WorkloadCloudRelationshipNodesNotReadyFailureClass                = "workload_cloud_relationship_nodes_not_ready"
	HandlerAbandonedAtShutdownFailureClass                            = "reducer_handler_abandoned_at_shutdown"
	HandlerAbandonedAtShutdownBoundedFailureClass                     = "reducer_handler_abandoned_at_shutdown_bounded"
)

// AWSResourceRetractedNodesSignal is the change-signal token emitted when
// AWS resource materialization retracts canonical nodes.
const AWSResourceRetractedNodesSignal = "retracted_nodes"

// Repo-dependency readiness fence payload keys.
const (
	RepoDependencyReadinessFencePayloadKey  = "repo_dependency_readiness_fence"
	RepoDependencyReadinessRepoIDPayloadKey = "repo_dependency_readiness_repo_id"
)

const ecsBindingCensusCap = 50000

// ECSBindingCensusCap returns the default global declaration census row cap.
func ECSBindingCensusCap() int { return ecsBindingCensusCap }

// ECSBindingDeclaration is one active Terraform or Terragrunt declaration row
// read for ECS binding resolution.
type ECSBindingDeclaration struct {
	RepoID     string
	Path       string
	EntityType string
	EntityName string
	Metadata   map[string]any
}

// ECSBindingCensusResult is one bounded global declaration census read.
type ECSBindingCensusResult struct {
	Declarations []ECSBindingDeclaration
	Complete     bool
}

// ECSBindingDeclarationCensus lists active-generation Terraform and Terragrunt
// declarations corpus-wide.
type ECSBindingDeclarationCensus interface {
	ListECSBindingDeclarations(ctx context.Context) (ECSBindingCensusResult, error)
}

// WorkloadMaterializationReplayOutcome classifies one workload-materialization
// replay scheduling attempt.
type WorkloadMaterializationReplayOutcome string

const (
	// WorkloadMaterializationReplayScheduled means replayable work is active or scheduled.
	WorkloadMaterializationReplayScheduled WorkloadMaterializationReplayOutcome = "scheduled"
	// WorkloadMaterializationReplaySuperseded means the stable work item is terminally superseded.
	WorkloadMaterializationReplaySuperseded WorkloadMaterializationReplayOutcome = "superseded"
	// WorkloadMaterializationReplayDeadLettered means the stable work item is in dead_letter.
	WorkloadMaterializationReplayDeadLettered WorkloadMaterializationReplayOutcome = "dead_lettered"
	// WorkloadMaterializationReplayNotScheduled means no replay was scheduled.
	WorkloadMaterializationReplayNotScheduled WorkloadMaterializationReplayOutcome = "not_scheduled"
)

// WorkloadMaterializationDeadLetterChecker checks whether a workload
// materialization work item is dead-lettered.
type WorkloadMaterializationDeadLetterChecker interface {
	IsWorkloadMaterializationDeadLettered(
		ctx context.Context,
		scopeID string,
		generationID string,
		entityKey string,
	) (bool, error)
}

// RepoDependencyAcceptanceUnitGateKey identifies one acceptance-unit lock
// scope for repo-dependency shared-intent projection.
type RepoDependencyAcceptanceUnitGateKey struct {
	Domain           string
	AcceptanceUnitID string
	PartitionID      int
	PartitionCount   int
	LeaseOwner       string
}

// RepoDependencyProjectionIntentReader reads and completes repo-dependency
// shared intents, parameterized over the shared-intent Row type.
type RepoDependencyProjectionIntentReader[Row any] interface {
	ListPendingDomainIntents(ctx context.Context, domain string, limit int) ([]Row, error)
	ListAcceptanceUnitDomainIntents(ctx context.Context, acceptanceUnitID, domain string, limit int) ([]Row, error)
	MarkIntentsCompleted(ctx context.Context, intentIDs []string, completedAt time.Time) (int64, error)
}

// RepoScopeIdentity pairs a repository's active scope and generation IDs.
type RepoScopeIdentity struct {
	ScopeID      string
	GenerationID string
}

// DeploymentRepoScopeResolver resolves repository graph IDs to their active
// scope and generation identities.
type DeploymentRepoScopeResolver interface {
	ResolveRepoActiveGenerations(ctx context.Context, repoIDs []string) (map[string]RepoScopeIdentity, error)
}

// WorkSource claims one queued reducer intent at a time.
type WorkSource[I any] interface {
	Claim(context.Context) (I, bool, error)
}

// BatchWorkSource claims up to limit reducer intents in one round-trip.
type BatchWorkSource[I any] interface {
	ClaimBatch(ctx context.Context, limit int) ([]I, error)
}

// BatchWorkSink acknowledges multiple claimed reducer intents in one round-trip.
type BatchWorkSink[I any, R any] interface {
	AckBatch(ctx context.Context, intents []I, results []R) error
}
