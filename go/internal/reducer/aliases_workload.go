// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import workload "github.com/eshu-hq/eshu/go/internal/reducer/workload"

// APIEndpointRow aliases [workload.APIEndpointRow].
type (
	APIEndpointRow = workload.APIEndpointRow
	// APIEndpointSignal aliases [workload.APIEndpointSignal].
	APIEndpointSignal = workload.APIEndpointSignal
)

// ApplyResolvedDeploymentSources aliases [workload.ApplyResolvedDeploymentSources].
var (
	ApplyResolvedDeploymentSources = workload.ApplyResolvedDeploymentSources
	// ApplyResolvedProvisioningSources aliases [workload.ApplyResolvedProvisioningSources].
	ApplyResolvedProvisioningSources = workload.ApplyResolvedProvisioningSources
	// BoundDeploymentSourceDeferral aliases [workload.BoundDeploymentSourceDeferral].
	BoundDeploymentSourceDeferral = workload.BoundDeploymentSourceDeferral
	// BoundSharedEdgeTargetDeferral aliases [workload.BoundSharedEdgeTargetDeferral].
	BoundSharedEdgeTargetDeferral = workload.BoundSharedEdgeTargetDeferral
	// BuildProjectionRows aliases [workload.BuildProjectionRows].
	BuildProjectionRows = workload.BuildProjectionRows
	// BuildProjectionRowsWithInfrastructurePlatforms aliases [workload.BuildProjectionRowsWithInfrastructurePlatforms].
	BuildProjectionRowsWithInfrastructurePlatforms = workload.BuildProjectionRowsWithInfrastructurePlatforms
	// BuildRepoDependencyIntentRows aliases [workload.BuildRepoDependencyIntentRows].
	BuildRepoDependencyIntentRows = workload.BuildRepoDependencyIntentRows
	// BuildRepoDependencyRows aliases [workload.BuildRepoDependencyRows].
	BuildRepoDependencyRows = workload.BuildRepoDependencyRows
	// BuildWorkloadDependencyIntentRows aliases [workload.BuildWorkloadDependencyIntentRows].
	BuildWorkloadDependencyIntentRows = workload.BuildWorkloadDependencyIntentRows
	// BuildWorkloadDependencyIntentRowsFromEdges aliases [workload.BuildWorkloadDependencyIntentRowsFromEdges].
	BuildWorkloadDependencyIntentRowsFromEdges = workload.BuildWorkloadDependencyIntentRowsFromEdges
	// BuildWorkloadDependencyRows aliases [workload.BuildWorkloadDependencyRows].
	BuildWorkloadDependencyRows = workload.BuildWorkloadDependencyRows
	// CandidateDeploymentRepoIDs aliases [workload.CandidateDeploymentRepoIDs].
	CandidateDeploymentRepoIDs = workload.CandidateDeploymentRepoIDs
)

// CandidateSelectionReason aliases [workload.CandidateSelectionReason].
type (
	CandidateSelectionReason = workload.CandidateSelectionReason
	// CandidateSelectionReport aliases [workload.CandidateSelectionReport].
	CandidateSelectionReport = workload.CandidateSelectionReport
)

// CandidateWorkloadName aliases [workload.CandidateWorkloadName].
var CandidateWorkloadName = workload.CandidateWorkloadName

// DefaultMaterializerBatchSize aliases [workload.DefaultMaterializerBatchSize].
const DefaultMaterializerBatchSize = workload.DefaultMaterializerBatchSize

// DefaultWorkloadSignalConfidence aliases [workload.DefaultWorkloadSignalConfidence].
var DefaultWorkloadSignalConfidence = workload.DefaultWorkloadSignalConfidence

// DeploymentRepoScopeResolver aliases [workload.DeploymentRepoScopeResolver].
type (
	DeploymentRepoScopeResolver = workload.DeploymentRepoScopeResolver
	// DeploymentSourceRow aliases [workload.DeploymentSourceRow].
	DeploymentSourceRow = workload.DeploymentSourceRow
)

// ECSBindingCensusCap aliases [workload.ECSBindingCensusCap].
var ECSBindingCensusCap = workload.ECSBindingCensusCap

// ECSBindingCensusResult aliases [workload.ECSBindingCensusResult].
type (
	ECSBindingCensusResult = workload.ECSBindingCensusResult
	// ECSBindingDeclaration aliases [workload.ECSBindingDeclaration].
	ECSBindingDeclaration = workload.ECSBindingDeclaration
	// ECSBindingDeclarationCensus aliases [workload.ECSBindingDeclarationCensus].
	ECSBindingDeclarationCensus = workload.ECSBindingDeclarationCensus
	// ECSBindingInstanceLookup aliases [workload.ECSBindingInstanceLookup].
	ECSBindingInstanceLookup = workload.ECSBindingInstanceLookup
)

// EvidenceSourceWorkloads aliases [workload.EvidenceSourceWorkloads].
const EvidenceSourceWorkloads = workload.EvidenceSourceWorkloads

// ExistingRepoDependencyEdge aliases [workload.ExistingRepoDependencyEdge].
type (
	ExistingRepoDependencyEdge = workload.ExistingRepoDependencyEdge
	// ExistingWorkloadDependencyEdge aliases [workload.ExistingWorkloadDependencyEdge].
	ExistingWorkloadDependencyEdge = workload.ExistingWorkloadDependencyEdge
	// ExistingWorkloadInstance aliases [workload.ExistingWorkloadInstance].
	ExistingWorkloadInstance = workload.ExistingWorkloadInstance
)

// ExtractOverlayEnvironments aliases [workload.ExtractOverlayEnvironments].
var (
	ExtractOverlayEnvironments = workload.ExtractOverlayEnvironments
	// ExtractOverlayEnvironmentsFromEnvelopes aliases [workload.ExtractOverlayEnvironmentsFromEnvelopes].
	ExtractOverlayEnvironmentsFromEnvelopes = workload.ExtractOverlayEnvironmentsFromEnvelopes
	// ExtractWorkloadCandidates aliases [workload.ExtractWorkloadCandidates].
	ExtractWorkloadCandidates = workload.ExtractWorkloadCandidates
	// ExtractWorkloadCloudRelationshipRows aliases [workload.ExtractWorkloadCloudRelationshipRows].
	ExtractWorkloadCloudRelationshipRows = workload.ExtractWorkloadCloudRelationshipRows
	// ExtractWorkloadECSBindingRows aliases [workload.ExtractWorkloadECSBindingRows].
	ExtractWorkloadECSBindingRows = workload.ExtractWorkloadECSBindingRows
	// ExtractWorkloadECSBindingRowsWithTfstate aliases [workload.ExtractWorkloadECSBindingRowsWithTfstate].
	ExtractWorkloadECSBindingRowsWithTfstate = workload.ExtractWorkloadECSBindingRowsWithTfstate
)

// GenerationScopedResolvedRelationshipLoader aliases [workload.GenerationScopedResolvedRelationshipLoader].
type (
	GenerationScopedResolvedRelationshipLoader = workload.GenerationScopedResolvedRelationshipLoader
	// GraphExistenceProber aliases [workload.GraphExistenceProber].
	GraphExistenceProber = workload.GraphExistenceProber
)

// HasProvenance aliases [workload.HasProvenance].
var (
	HasProvenance = workload.HasProvenance
	// InferWorkloadClassification aliases [workload.InferWorkloadClassification].
	InferWorkloadClassification = workload.InferWorkloadClassification
	// InferWorkloadKind aliases [workload.InferWorkloadKind].
	InferWorkloadKind = workload.InferWorkloadKind
)

// InfrastructurePlatformLookup aliases [workload.InfrastructurePlatformLookup].
type (
	InfrastructurePlatformLookup = workload.InfrastructurePlatformLookup
	// InstanceRow aliases [workload.InstanceRow].
	InstanceRow = workload.InstanceRow
)

// LoadOverlayEnvironmentFileFacts aliases [workload.LoadOverlayEnvironmentFileFacts].
var (
	LoadOverlayEnvironmentFileFacts = workload.LoadOverlayEnvironmentFileFacts
	// LoadWorkloadCandidateFacts aliases [workload.LoadWorkloadCandidateFacts].
	LoadWorkloadCandidateFacts = workload.LoadWorkloadCandidateFacts
	// LogDeploymentSourceGuardStats aliases [workload.LogDeploymentSourceGuardStats].
	LogDeploymentSourceGuardStats = workload.LogDeploymentSourceGuardStats
)

// MaterializeResult aliases [workload.MaterializeResult].
type MaterializeResult = workload.MaterializeResult

// NewWorkloadMaterializer aliases [workload.NewWorkloadMaterializer].
var (
	NewWorkloadMaterializer = workload.NewWorkloadMaterializer
	// NormalizedCandidateConfidence aliases [workload.NormalizedCandidateConfidence].
	NormalizedCandidateConfidence = workload.NormalizedCandidateConfidence
)

// PostgresWorkloadIdentityWriter aliases [workload.PostgresWorkloadIdentityWriter].
type (
	PostgresWorkloadIdentityWriter = workload.PostgresWorkloadIdentityWriter
	// ProjectionResult aliases [workload.ProjectionResult].
	ProjectionResult = workload.ProjectionResult
	// ProjectionStats aliases [workload.ProjectionStats].
	ProjectionStats = workload.ProjectionStats
)

// PublishAPIEndpointRepoPathPresence aliases [workload.PublishAPIEndpointRepoPathPresence].
var (
	PublishAPIEndpointRepoPathPresence = workload.PublishAPIEndpointRepoPathPresence
	// PublishRepoWorkloadPresence aliases [workload.PublishRepoWorkloadPresence].
	PublishRepoWorkloadPresence = workload.PublishRepoWorkloadPresence
	// ReconcileWorkloadDependencyEdges aliases [workload.ReconcileWorkloadDependencyEdges].
	ReconcileWorkloadDependencyEdges = workload.ReconcileWorkloadDependencyEdges
	// ReconcileWorkloadInstanceRetraction aliases [workload.ReconcileWorkloadInstanceRetraction].
	ReconcileWorkloadInstanceRetraction = workload.ReconcileWorkloadInstanceRetraction
	// RecordWorkloadIdentityRejections aliases [workload.RecordWorkloadIdentityRejections].
	RecordWorkloadIdentityRejections = workload.RecordWorkloadIdentityRejections
)

// RepoDependencyEdge aliases [workload.RepoDependencyEdge].
type (
	RepoDependencyEdge = workload.RepoDependencyEdge
	// RepoDependencyRow aliases [workload.RepoDependencyRow].
	RepoDependencyRow = workload.RepoDependencyRow
	// RepoDescriptor aliases [workload.RepoDescriptor].
	RepoDescriptor = workload.RepoDescriptor
	// RepoScopeIdentity aliases [workload.RepoScopeIdentity].
	RepoScopeIdentity = workload.RepoScopeIdentity
	// RepoWorkload aliases [workload.RepoWorkload].
	RepoWorkload = workload.RepoWorkload
	// RepositoryScopedResolvedRelationshipLoader aliases [workload.RepositoryScopedResolvedRelationshipLoader].
	RepositoryScopedResolvedRelationshipLoader = workload.RepositoryScopedResolvedRelationshipLoader
)

// ResolveWorkloadCloudRelationshipRows aliases [workload.ResolveWorkloadCloudRelationshipRows].
var ResolveWorkloadCloudRelationshipRows = workload.ResolveWorkloadCloudRelationshipRows

// ResolvedRelationshipLoader aliases [workload.ResolvedRelationshipLoader].
type (
	ResolvedRelationshipLoader = workload.ResolvedRelationshipLoader
	// RuntimePlatformRow aliases [workload.RuntimePlatformRow].
	RuntimePlatformRow = workload.RuntimePlatformRow
	// ScopeOverlayEnvironmentFileFactLoader aliases [workload.ScopeOverlayEnvironmentFileFactLoader].
	ScopeOverlayEnvironmentFileFactLoader = workload.ScopeOverlayEnvironmentFileFactLoader
	// ScopeWorkloadCandidateFactLoader aliases [workload.ScopeWorkloadCandidateFactLoader].
	ScopeWorkloadCandidateFactLoader = workload.ScopeWorkloadCandidateFactLoader
	// ScopeWorkloadProjectionInputLoader aliases [workload.ScopeWorkloadProjectionInputLoader].
	ScopeWorkloadProjectionInputLoader = workload.ScopeWorkloadProjectionInputLoader
)

// SelectionForeignKeyExpected aliases [workload.SelectionForeignKeyExpected].
const (
	SelectionForeignKeyExpected = workload.SelectionForeignKeyExpected
	// SelectionKeyMatch aliases [workload.SelectionKeyMatch].
	SelectionKeyMatch = workload.SelectionKeyMatch
	// SelectionNoAdmittedCandidates aliases [workload.SelectionNoAdmittedCandidates].
	SelectionNoAdmittedCandidates = workload.SelectionNoAdmittedCandidates
	// SelectionNoKeyMatch aliases [workload.SelectionNoKeyMatch].
	SelectionNoKeyMatch = workload.SelectionNoKeyMatch
	// SelectionNoKeys aliases [workload.SelectionNoKeys].
	SelectionNoKeys = workload.SelectionNoKeys
)

// SharedDependencyProjectionMetrics aliases [workload.SharedDependencyProjectionMetrics].
var SharedDependencyProjectionMetrics = workload.SharedDependencyProjectionMetrics

// SharedEdgeTargetNotReadyFailureClass aliases [workload.SharedEdgeTargetNotReadyFailureClass].
const (
	SharedEdgeTargetNotReadyFailureClass = workload.SharedEdgeTargetNotReadyFailureClass
	// SignalArgoCDApplication aliases [workload.SignalArgoCDApplication].
	SignalArgoCDApplication = workload.SignalArgoCDApplication
	// SignalCloudFormationTemplate aliases [workload.SignalCloudFormationTemplate].
	SignalCloudFormationTemplate = workload.SignalCloudFormationTemplate
	// SignalDockerComposeRuntime aliases [workload.SignalDockerComposeRuntime].
	SignalDockerComposeRuntime = workload.SignalDockerComposeRuntime
	// SignalDockerfileRuntime aliases [workload.SignalDockerfileRuntime].
	SignalDockerfileRuntime = workload.SignalDockerfileRuntime
	// SignalGitHubActionsWorkflow aliases [workload.SignalGitHubActionsWorkflow].
	SignalGitHubActionsWorkflow = workload.SignalGitHubActionsWorkflow
	// SignalHelmChart aliases [workload.SignalHelmChart].
	SignalHelmChart = workload.SignalHelmChart
	// SignalJenkinsPipeline aliases [workload.SignalJenkinsPipeline].
	SignalJenkinsPipeline = workload.SignalJenkinsPipeline
	// SignalK8sResource aliases [workload.SignalK8sResource].
	SignalK8sResource = workload.SignalK8sResource
)

// WorkloadCandidate aliases [workload.WorkloadCandidate].
type (
	WorkloadCandidate = workload.WorkloadCandidate
	// WorkloadCloudRelationshipEdgeWriter aliases [workload.WorkloadCloudRelationshipEdgeWriter].
	WorkloadCloudRelationshipEdgeWriter = workload.WorkloadCloudRelationshipEdgeWriter
)

// WorkloadCloudRelationshipMaterializationDomainDefinition aliases [workload.WorkloadCloudRelationshipMaterializationDomainDefinition].
var WorkloadCloudRelationshipMaterializationDomainDefinition = workload.WorkloadCloudRelationshipMaterializationDomainDefinition

// WorkloadCloudRelationshipMaterializationHandler aliases [workload.WorkloadCloudRelationshipMaterializationHandler].
type WorkloadCloudRelationshipMaterializationHandler = workload.WorkloadCloudRelationshipMaterializationHandler

// WorkloadCloudRelationshipNodesNotReadyFailureClass aliases [workload.WorkloadCloudRelationshipNodesNotReadyFailureClass].
const WorkloadCloudRelationshipNodesNotReadyFailureClass = workload.WorkloadCloudRelationshipNodesNotReadyFailureClass

// WorkloadDependencyEdgeRow aliases [workload.WorkloadDependencyEdgeRow].
type (
	WorkloadDependencyEdgeRow = workload.WorkloadDependencyEdgeRow
	// WorkloadDependencyGraphLookup aliases [workload.WorkloadDependencyGraphLookup].
	WorkloadDependencyGraphLookup = workload.WorkloadDependencyGraphLookup
	// WorkloadDependencyRow aliases [workload.WorkloadDependencyRow].
	WorkloadDependencyRow = workload.WorkloadDependencyRow
	// WorkloadIdentityHandler aliases [workload.WorkloadIdentityHandler].
	WorkloadIdentityHandler = workload.WorkloadIdentityHandler
	// WorkloadIdentityWrite aliases [workload.WorkloadIdentityWrite].
	WorkloadIdentityWrite = workload.WorkloadIdentityWrite
	// WorkloadIdentityWriteResult aliases [workload.WorkloadIdentityWriteResult].
	WorkloadIdentityWriteResult = workload.WorkloadIdentityWriteResult
	// WorkloadIdentityWriter aliases [workload.WorkloadIdentityWriter].
	WorkloadIdentityWriter = workload.WorkloadIdentityWriter
	// WorkloadInstanceRetractionLookup aliases [workload.WorkloadInstanceRetractionLookup].
	WorkloadInstanceRetractionLookup = workload.WorkloadInstanceRetractionLookup
)

// WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass aliases [workload.WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass].
const WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass = workload.WorkloadMaterializationDeploymentSourceTargetNotReadyFailureClass

// WorkloadMaterializer aliases [workload.WorkloadMaterializer].
type (
	WorkloadMaterializer = workload.WorkloadMaterializer
	// WorkloadProjectionInputLoader aliases [workload.WorkloadProjectionInputLoader].
	WorkloadProjectionInputLoader = workload.WorkloadProjectionInputLoader
	// WorkloadProjectionInputs aliases [workload.WorkloadProjectionInputs].
	WorkloadProjectionInputs = workload.WorkloadProjectionInputs
	// WorkloadRow aliases [workload.WorkloadRow].
	WorkloadRow = workload.WorkloadRow
	// WorkloadSibling aliases [workload.WorkloadSibling].
	WorkloadSibling = workload.WorkloadSibling
	// WorkloadSiblingLookup aliases [workload.WorkloadSiblingLookup].
	WorkloadSiblingLookup = workload.WorkloadSiblingLookup
	// WorkloadSignalConfidenceRegistry aliases [workload.WorkloadSignalConfidenceRegistry].
	WorkloadSignalConfidenceRegistry = workload.WorkloadSignalConfidenceRegistry
	// WorkloadSignalEntry aliases [workload.WorkloadSignalEntry].
	WorkloadSignalEntry = workload.WorkloadSignalEntry
	// WorkloadSignalKind aliases [workload.WorkloadSignalKind].
	WorkloadSignalKind = workload.WorkloadSignalKind
	// WorkloadSignalTier aliases [workload.WorkloadSignalTier].
	WorkloadSignalTier = workload.WorkloadSignalTier
)

// WorkloadTierCIProvenance aliases [workload.WorkloadTierCIProvenance].
const (
	WorkloadTierCIProvenance = workload.WorkloadTierCIProvenance
	// WorkloadTierLocalRuntime aliases [workload.WorkloadTierLocalRuntime].
	WorkloadTierLocalRuntime = workload.WorkloadTierLocalRuntime
	// WorkloadTierOrchestratedRuntime aliases [workload.WorkloadTierOrchestratedRuntime].
	WorkloadTierOrchestratedRuntime = workload.WorkloadTierOrchestratedRuntime
	// WorkloadTierPackagedRuntime aliases [workload.WorkloadTierPackagedRuntime].
	WorkloadTierPackagedRuntime = workload.WorkloadTierPackagedRuntime
	// WorkloadTierTemplate aliases [workload.WorkloadTierTemplate].
	WorkloadTierTemplate = workload.WorkloadTierTemplate
)
