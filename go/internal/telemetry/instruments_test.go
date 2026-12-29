// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // 814-line test table for all Attr* helpers and instrument registrations; splitting would break the per-helper coverage table invariant.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewInstrumentsNoError(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	inst, err := NewInstruments(meter)

	require.NoError(t, err, "NewInstruments should succeed with noop meter")
	require.NotNil(t, inst, "Instruments should not be nil")

	// Verify all counter fields are non-nil
	assert.NotNil(t, inst.FactsEmitted, "FactsEmitted counter should be registered")
	assert.NotNil(t, inst.KubernetesTopologyWrites, "KubernetesTopologyWrites counter should be registered")
	assert.NotNil(t, inst.KubernetesTopologyRefsSkipped, "KubernetesTopologyRefsSkipped counter should be registered")
	assert.NotNil(t, inst.KubernetesTopologyCrossplaneAWSBridge, "KubernetesTopologyCrossplaneAWSBridge counter should be registered")
	assert.NotNil(t, inst.KubernetesTopologyOwnership, "KubernetesTopologyOwnership counter should be registered")
	assert.NotNil(t, inst.FactsCommitted, "FactsCommitted counter should be registered")
	assert.NotNil(t, inst.ProjectionsCompleted, "ProjectionsCompleted counter should be registered")
	assert.NotNil(t, inst.ReducerIntentsEnqueued, "ReducerIntentsEnqueued counter should be registered")
	assert.NotNil(t, inst.ReducerAdmissionDeferrals, "ReducerAdmissionDeferrals counter should be registered")
	assert.NotNil(t, inst.ReducerExecutions, "ReducerExecutions counter should be registered")
	assert.NotNil(t, inst.CanonicalWrites, "CanonicalWrites counter should be registered")
	assert.NotNil(t, inst.SharedProjectionCycles, "SharedProjectionCycles counter should be registered")
	assert.NotNil(t, inst.SharedAcceptanceUpserts, "SharedAcceptanceUpserts counter should be registered")
	assert.NotNil(t, inst.SharedAcceptanceLookupErrors, "SharedAcceptanceLookupErrors counter should be registered")
	assert.NotNil(t, inst.SharedAcceptanceStaleWrites, "SharedAcceptanceStaleWrites counter should be registered")
	assert.NotNil(t, inst.SharedProjectionStaleIntents, "SharedProjectionStaleIntents counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionPruned, "GenerationRetentionPruned counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionPrunedByClass, "GenerationRetentionPrunedByClass counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionSupportsPredrainRows, "GenerationRetentionSupportsPredrainRows counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionSupportsPredrainBatchDuration, "GenerationRetentionSupportsPredrainBatchDuration histogram should be registered")
	assert.NotNil(t, inst.GenerationRetentionRowsPruned, "GenerationRetentionRowsPruned counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionFailures, "GenerationRetentionFailures counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionSkipped, "GenerationRetentionSkipped counter should be registered")
	assert.NotNil(t, inst.GenerationRetentionExpiredBlocked, "GenerationRetentionExpiredBlocked counter should be registered")
	assert.NotNil(t, inst.GitRepoSyncFailures, "GitRepoSyncFailures counter should be registered")
	assert.NotNil(t, inst.GitCommandDeadlineExceeded, "GitCommandDeadlineExceeded counter should be registered")
	assert.NotNil(t, inst.GitResolveCacheLookups, "GitResolveCacheLookups counter should be registered")
	assert.NotNil(t, inst.GitResolveCacheRefreshRequests, "GitResolveCacheRefreshRequests counter should be registered")
	assert.NotNil(t, inst.GitResolveCacheFallback, "GitResolveCacheFallback counter should be registered")
	assert.NotNil(t, inst.GitResolveCacheLookupDuration, "GitResolveCacheLookupDuration histogram should be registered")
	assert.NotNil(t, inst.GraphOversizedIndexKeysSkipped, "GraphOversizedIndexKeysSkipped counter should be registered")
	assert.NotNil(t, inst.GraphIndexKeyGuardUnanalyzed, "GraphIndexKeyGuardUnanalyzed counter should be registered")
	assert.NotNil(t, inst.DeltaBaselineFallbacks, "DeltaBaselineFallbacks counter should be registered")
	assert.NotNil(t, inst.ReconciliationFullSnapshots, "ReconciliationFullSnapshots counter should be registered")
	assert.NotNil(t, inst.ReconciliationSuppressed, "ReconciliationSuppressed counter should be registered")
	assert.NotNil(t, inst.ReconciliationDueUnvisited, "ReconciliationDueUnvisited gauge should be registered")
	assert.NotNil(t, inst.ReconciliationDriftRetractions, "ReconciliationDriftRetractions counter should be registered")
	assert.NotNil(t, inst.ReconciliationConvergence, "ReconciliationConvergence counter should be registered")
	assert.NotNil(t, inst.DocumentationEntityMentions, "DocumentationEntityMentions counter should be registered")
	assert.NotNil(t, inst.DocumentationClaimCandidates, "DocumentationClaimCandidates counter should be registered")
	assert.NotNil(t, inst.DocumentationClaimsSuppressed, "DocumentationClaimsSuppressed counter should be registered")
	assert.NotNil(t, inst.DocumentationDriftFindings, "DocumentationDriftFindings counter should be registered")
	assert.NotNil(t, inst.IaCReachabilityRows, "IaCReachabilityRows counter should be registered")
	assert.NotNil(t, inst.TerraformStateSnapshotsObserved, "TerraformStateSnapshotsObserved counter should be registered")
	assert.NotNil(t, inst.TerraformStateResourcesEmitted, "TerraformStateResourcesEmitted counter should be registered")
	assert.NotNil(t, inst.TerraformStateOutputsEmitted, "TerraformStateOutputsEmitted counter should be registered")
	assert.NotNil(t, inst.TerraformStateModulesEmitted, "TerraformStateModulesEmitted counter should be registered")
	assert.NotNil(t, inst.TerraformStateWarningsEmitted, "TerraformStateWarningsEmitted counter should be registered")
	assert.NotNil(t, inst.TerraformStateRedactionsApplied, "TerraformStateRedactionsApplied counter should be registered")
	assert.NotNil(t, inst.TerraformStateS3ConditionalGetNotModified, "TerraformStateS3ConditionalGetNotModified counter should be registered")
	assert.NotNil(t, inst.PackageRegistryRequests, "PackageRegistryRequests counter should be registered")
	assert.NotNil(t, inst.PackageRegistryFactsEmitted, "PackageRegistryFactsEmitted counter should be registered")
	assert.NotNil(t, inst.PackageRegistryRateLimited, "PackageRegistryRateLimited counter should be registered")
	assert.NotNil(t, inst.PackageRegistryParseFailures, "PackageRegistryParseFailures counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceObservations, "VulnerabilityIntelligenceObservations counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceFactsEmitted, "VulnerabilityIntelligenceFactsEmitted counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceRateLimited, "VulnerabilityIntelligenceRateLimited counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceAffectedEntriesSkipped, "VulnerabilityIntelligenceAffectedEntriesSkipped counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceRecordsSkipped, "VulnerabilityIntelligenceRecordsSkipped counter should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceIdentityEdgesEmitted, "VulnerabilityIntelligenceIdentityEdgesEmitted counter should be registered")
	assert.NotNil(t, inst.VulnerabilitySourceStateStaleWritesSkipped, "VulnerabilitySourceStateStaleWritesSkipped counter should be registered")
	assert.NotNil(t, inst.VulnerabilitySourceStateWriteFailures, "VulnerabilitySourceStateWriteFailures counter should be registered")
	assert.NotNil(t, inst.VulnerabilitySourceStateLastSuccessClamped, "VulnerabilitySourceStateLastSuccessClamped counter should be registered")
	assert.NotNil(t, inst.VulnerabilitySourceStateRefusedCommits, "VulnerabilitySourceStateRefusedCommits counter should be registered")
	assert.NotNil(t, inst.WorkflowClaimCommitObserverFailures, "WorkflowClaimCommitObserverFailures counter should be registered")
	assert.NotNil(t, inst.SecurityAlertProviderRequests, "SecurityAlertProviderRequests counter should be registered")
	assert.NotNil(t, inst.SecurityAlertFactsEmitted, "SecurityAlertFactsEmitted counter should be registered")
	assert.NotNil(t, inst.SecurityAlertRateLimited, "SecurityAlertRateLimited counter should be registered")
	assert.NotNil(t, inst.CICDRunProviderRequests, "CICDRunProviderRequests counter should be registered")
	assert.NotNil(t, inst.CICDRunFactsEmitted, "CICDRunFactsEmitted counter should be registered")
	assert.NotNil(t, inst.CICDRunRateLimited, "CICDRunRateLimited counter should be registered")
	assert.NotNil(t, inst.CICDRunPartialGenerations, "CICDRunPartialGenerations counter should be registered")
	assert.NotNil(t, inst.PagerDutyProviderRequests, "PagerDutyProviderRequests counter should be registered")
	assert.NotNil(t, inst.PagerDutyFactsEmitted, "PagerDutyFactsEmitted counter should be registered")
	assert.NotNil(t, inst.PagerDutyRateLimited, "PagerDutyRateLimited counter should be registered")
	assert.NotNil(t, inst.PagerDutyConfigResourcesObserved, "PagerDutyConfigResourcesObserved counter should be registered")
	assert.NotNil(t, inst.PagerDutyConfigDriftCandidates, "PagerDutyConfigDriftCandidates counter should be registered")
	assert.NotNil(t, inst.PagerDutyConfigPartialFailures, "PagerDutyConfigPartialFailures counter should be registered")
	assert.NotNil(t, inst.PagerDutyConfigRedactions, "PagerDutyConfigRedactions counter should be registered")
	assert.NotNil(t, inst.JiraProviderRequests, "JiraProviderRequests counter should be registered")
	assert.NotNil(t, inst.JiraFactsEmitted, "JiraFactsEmitted counter should be registered")
	assert.NotNil(t, inst.JiraRateLimited, "JiraRateLimited counter should be registered")
	assert.NotNil(t, inst.GrafanaProviderRequests, "GrafanaProviderRequests counter should be registered")
	assert.NotNil(t, inst.GrafanaFactsEmitted, "GrafanaFactsEmitted counter should be registered")
	assert.NotNil(t, inst.GrafanaRateLimited, "GrafanaRateLimited counter should be registered")
	assert.NotNil(t, inst.GrafanaRetries, "GrafanaRetries counter should be registered")
	assert.NotNil(t, inst.GrafanaRedactions, "GrafanaRedactions counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirProviderRequests, "PrometheusMimirProviderRequests counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirFactsEmitted, "PrometheusMimirFactsEmitted counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirRateLimited, "PrometheusMimirRateLimited counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirRetries, "PrometheusMimirRetries counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirRedactions, "PrometheusMimirRedactions counter should be registered")
	assert.NotNil(t, inst.PrometheusMimirStale, "PrometheusMimirStale counter should be registered")
	assert.NotNil(t, inst.LokiProviderRequests, "LokiProviderRequests counter should be registered")
	assert.NotNil(t, inst.LokiFactsEmitted, "LokiFactsEmitted counter should be registered")
	assert.NotNil(t, inst.LokiRateLimited, "LokiRateLimited counter should be registered")
	assert.NotNil(t, inst.LokiRetries, "LokiRetries counter should be registered")
	assert.NotNil(t, inst.LokiRedactions, "LokiRedactions counter should be registered")
	assert.NotNil(t, inst.LokiHighCardinalityRejected, "LokiHighCardinalityRejected counter should be registered")
	assert.NotNil(t, inst.LokiStale, "LokiStale counter should be registered")
	assert.NotNil(t, inst.TempoProviderRequests, "TempoProviderRequests counter should be registered")
	assert.NotNil(t, inst.TempoFactsEmitted, "TempoFactsEmitted counter should be registered")
	assert.NotNil(t, inst.TempoRateLimited, "TempoRateLimited counter should be registered")
	assert.NotNil(t, inst.TempoRetries, "TempoRetries counter should be registered")
	assert.NotNil(t, inst.TempoRedactions, "TempoRedactions counter should be registered")
	assert.NotNil(t, inst.TempoHighCardinalityRejected, "TempoHighCardinalityRejected counter should be registered")
	assert.NotNil(t, inst.TempoStale, "TempoStale counter should be registered")
	assert.NotNil(t, inst.ScannerWorkerClaims, "ScannerWorkerClaims counter should be registered")
	assert.NotNil(t, inst.ScannerWorkerRetries, "ScannerWorkerRetries counter should be registered")
	assert.NotNil(t, inst.ScannerWorkerDeadLetters, "ScannerWorkerDeadLetters counter should be registered")
	assert.NotNil(t, inst.ScannerWorkerFactsEmitted, "ScannerWorkerFactsEmitted counter should be registered")
	assert.NotNil(t, inst.PackageSourceCorrelations, "PackageSourceCorrelations counter should be registered")
	assert.NotNil(t, inst.ContainerImageIdentityDecisions, "ContainerImageIdentityDecisions counter should be registered")
	assert.NotNil(t, inst.ContainerImageIdentityRetirements, "ContainerImageIdentityRetirements counter should be registered")
	assert.NotNil(t, inst.CICDRunCorrelations, "CICDRunCorrelations counter should be registered")
	assert.NotNil(t, inst.ServiceCatalogCorrelations, "ServiceCatalogCorrelations counter should be registered")
	assert.NotNil(t, inst.ServiceCatalogCorrelationGuardrails, "ServiceCatalogCorrelationGuardrails counter should be registered")
	assert.NotNil(t, inst.SearchDecayPolicyApplications, "SearchDecayPolicyApplications counter should be registered")
	assert.NotNil(t, inst.ObservabilityCoverageCorrelations, "ObservabilityCoverageCorrelations counter should be registered")
	assert.NotNil(t, inst.ObservabilityCoverageEdges, "ObservabilityCoverageEdges counter should be registered")
	assert.NotNil(t, inst.IAMCanPerformConditioned, "IAMCanPerformConditioned counter should be registered")
	assert.NotNil(t, inst.IncidentRoutingEvidence, "IncidentRoutingEvidence counter should be registered")
	assert.NotNil(t, inst.KubernetesCorrelations, "KubernetesCorrelations counter should be registered")
	assert.NotNil(t, inst.SBOMAttestationAttachments, "SBOMAttestationAttachments counter should be registered")
	assert.NotNil(t, inst.SupplyChainImpactFindings, "SupplyChainImpactFindings counter should be registered")
	assert.NotNil(t, inst.SupplyChainImpactWinnersScopePairs, "SupplyChainImpactWinnersScopePairs counter should be registered")
	assert.NotNil(t, inst.SupplyChainImpactWinnersShardScopePairsDeferred, "SupplyChainImpactWinnersShardScopePairsDeferred counter should be registered")
	assert.NotNil(t, inst.ConfluenceHTTPRequests, "ConfluenceHTTPRequests counter should be registered")
	assert.NotNil(t, inst.ConfluencePermissionDeniedPages, "ConfluencePermissionDeniedPages counter should be registered")
	assert.NotNil(t, inst.ConfluenceDocumentsObserved, "ConfluenceDocumentsObserved counter should be registered")
	assert.NotNil(t, inst.ConfluenceSectionsEmitted, "ConfluenceSectionsEmitted counter should be registered")
	assert.NotNil(t, inst.ConfluenceLinksEmitted, "ConfluenceLinksEmitted counter should be registered")
	assert.NotNil(t, inst.ConfluenceSyncFailures, "ConfluenceSyncFailures counter should be registered")
	assert.NotNil(t, inst.CorrelationDriftIntentsEnqueued, "CorrelationDriftIntentsEnqueued counter should be registered")
	assert.NotNil(t, inst.ConfigStateDriftRuntimeTriggerFailures, "ConfigStateDriftRuntimeTriggerFailures counter should be registered")
	assert.NotNil(t, inst.ConfigStateDriftRepoReopenOutcomes, "ConfigStateDriftRepoReopenOutcomes counter should be registered")
	assert.NotNil(t, inst.CorrelationOrphanDetected, "CorrelationOrphanDetected counter should be registered")
	assert.NotNil(t, inst.CorrelationUnmanagedDetected, "CorrelationUnmanagedDetected counter should be registered")
	assert.NotNil(t, inst.WebhookRequests, "WebhookRequests counter should be registered")
	assert.NotNil(t, inst.WebhookTriggerDecisions, "WebhookTriggerDecisions counter should be registered")
	assert.NotNil(t, inst.WebhookStoreOperations, "WebhookStoreOperations counter should be registered")
	assert.NotNil(t, inst.WebhookTriggerClaimWait, "WebhookTriggerClaimWait histogram should be registered")
	assert.NotNil(t, inst.CollectorSweepYields, "CollectorSweepYields counter should be registered")
	assert.NotNil(t, inst.AWSAPICalls, "AWSAPICalls counter should be registered")
	assert.NotNil(t, inst.AWSThrottles, "AWSThrottles counter should be registered")
	assert.NotNil(t, inst.AWSAssumeRoleFailed, "AWSAssumeRoleFailed counter should be registered")
	assert.NotNil(t, inst.AWSBudgetExhausted, "AWSBudgetExhausted counter should be registered")
	assert.NotNil(t, inst.AWSCheckpointEvents, "AWSCheckpointEvents counter should be registered")
	assert.NotNil(t, inst.AWSResourcesEmitted, "AWSResourcesEmitted counter should be registered")
	assert.NotNil(t, inst.AWSRelationshipsEmitted, "AWSRelationshipsEmitted counter should be registered")
	assert.NotNil(t, inst.AWSTagObservationsEmitted, "AWSTagObservationsEmitted counter should be registered")
	assert.NotNil(t, inst.AWSFreshnessEvents, "AWSFreshnessEvents counter should be registered")
	assert.NotNil(t, inst.AWSOrgAccessSkipped, "AWSOrgAccessSkipped counter should be registered")
	assert.NotNil(t, inst.GCPMaterializationFacts, "GCPMaterializationFacts counter should be registered")
	assert.NotNil(t, inst.GCPMaterializationGraphWrites, "GCPMaterializationGraphWrites counter should be registered")
	assert.NotNil(t, inst.GCPFreshnessEvents, "GCPFreshnessEvents counter should be registered")
	assert.NotNil(t, inst.AWSScanStatusStaleFence, "AWSScanStatusStaleFence counter should be registered")
	assert.NotNil(t, inst.WorkflowClaimAttemptBudgetExhausted, "WorkflowClaimAttemptBudgetExhausted counter should be registered")
	assert.NotNil(t, inst.WorkflowClaimQuotaExceeded, "WorkflowClaimQuotaExceeded counter should be registered")
	assert.NotNil(t, inst.WorkflowClaimQuotaUnreadableFallback, "WorkflowClaimQuotaUnreadableFallback counter should be registered")
	assert.NotNil(t, inst.LockOnlyGateLockedRows, "LockOnlyGateLockedRows counter should be registered")

	// Verify all histogram fields are non-nil
	assert.NotNil(t, inst.LockOnlyGateLockWaitDuration, "LockOnlyGateLockWaitDuration histogram should be registered")
	assert.NotNil(t, inst.CollectorObserveDuration, "CollectorObserveDuration histogram should be registered")
	assert.NotNil(t, inst.WorkflowClaimWaitDuration, "WorkflowClaimWaitDuration histogram should be registered")
	assert.NotNil(t, inst.TerraformStateClaimWaitDuration, "TerraformStateClaimWaitDuration histogram should be registered")
	assert.NotNil(t, inst.ScopeAssignDuration, "ScopeAssignDuration histogram should be registered")
	assert.NotNil(t, inst.FactEmitDuration, "FactEmitDuration histogram should be registered")
	assert.NotNil(t, inst.ProjectorRunDuration, "ProjectorRunDuration histogram should be registered")
	assert.NotNil(t, inst.ProjectorStageDuration, "ProjectorStageDuration histogram should be registered")
	assert.NotNil(t, inst.ProjectorDeltaProjectionDuration, "ProjectorDeltaProjectionDuration histogram should be registered")
	assert.NotNil(t, inst.CodeReachabilityDeltaLoads, "CodeReachabilityDeltaLoads counter should be registered")
	assert.NotNil(t, inst.ReducerRunDuration, "ReducerRunDuration histogram should be registered")
	assert.NotNil(t, inst.GCPMaterializationDuration, "GCPMaterializationDuration histogram should be registered")
	assert.NotNil(t, inst.GenerationRetentionDuration, "GenerationRetentionDuration histogram should be registered")
	assert.NotNil(t, inst.GenerationRetentionBatchSize, "GenerationRetentionBatchSize histogram should be registered")
	assert.NotNil(t, inst.GenerationRetentionOldestEligibleAge, "GenerationRetentionOldestEligibleAge histogram should be registered")
	assert.NotNil(t, inst.GenerationRetentionExpiredReportDuration, "GenerationRetentionExpiredReportDuration histogram should be registered")
	assert.NotNil(t, inst.CanonicalWriteDuration, "CanonicalWriteDuration histogram should be registered")
	assert.NotNil(t, inst.QueueClaimDuration, "QueueClaimDuration histogram should be registered")
	assert.NotNil(t, inst.QueueClaimConflictRetries, "QueueClaimConflictRetries counter should be registered")
	assert.NotNil(t, inst.QueueDeadLetters, "QueueDeadLetters counter should be registered")
	assert.NotNil(t, inst.BatchClaimSize, "BatchClaimSize histogram should be registered")
	assert.NotNil(t, inst.BatchBufferDepth, "BatchBufferDepth counter should be registered")
	assert.NotNil(t, inst.BatchBufferDwell, "BatchBufferDwell histogram should be registered")
	assert.NotNil(t, inst.BatchBufferHoldHeartbeatFailed, "BatchBufferHoldHeartbeatFailed counter should be registered")
	assert.NotNil(t, inst.PostgresQueryDuration, "PostgresQueryDuration histogram should be registered")
	assert.NotNil(t, inst.Neo4jQueryDuration, "Neo4jQueryDuration histogram should be registered")
	assert.NotNil(t, inst.SharedEdgeWriteGroups, "SharedEdgeWriteGroups counter should be registered")
	assert.NotNil(t, inst.SharedEdgeWriteGroupDuration, "SharedEdgeWriteGroupDuration histogram should be registered")
	assert.NotNil(t, inst.SharedEdgeWriteGroupStatementCount, "SharedEdgeWriteGroupStatementCount histogram should be registered")
	assert.NotNil(t, inst.CodeCallEdgeBatches, "CodeCallEdgeBatches counter should be registered")
	assert.NotNil(t, inst.CodeCallEdgeDuration, "CodeCallEdgeDuration histogram should be registered")
	assert.NotNil(t, inst.SharedAcceptanceUpsertDuration, "SharedAcceptanceUpsertDuration histogram should be registered")
	assert.NotNil(t, inst.SharedAcceptanceLookupDuration, "SharedAcceptanceLookupDuration histogram should be registered")
	assert.NotNil(t, inst.SharedProjectionIntentWaitDuration, "SharedProjectionIntentWaitDuration histogram should be registered")
	assert.NotNil(t, inst.SharedProjectionProcessingDuration, "SharedProjectionProcessingDuration histogram should be registered")
	assert.NotNil(t, inst.SharedProjectionStepDuration, "SharedProjectionStepDuration histogram should be registered")
	assert.NotNil(t, inst.DocumentationDriftGenerationDuration, "DocumentationDriftGenerationDuration histogram should be registered")
	assert.NotNil(t, inst.IaCReachabilityMaterializationDuration, "IaCReachabilityMaterializationDuration histogram should be registered")
	assert.NotNil(t, inst.TerraformStateParseDuration, "TerraformStateParseDuration histogram should be registered")
	assert.NotNil(t, inst.ActivationObligations, "ActivationObligations should be registered")
	assert.NotNil(t, inst.ActivationObligationOldestOpenAge, "ActivationObligationOldestOpenAge should be registered")
	assert.NotNil(t, inst.ActivationObligationClaimAge, "ActivationObligationClaimAge should be registered")
	assert.NotNil(t, inst.ActivationObligationFinalizes, "ActivationObligationFinalizes should be registered")
	assert.NotNil(t, inst.ActivationObligationWoken, "ActivationObligationWoken should be registered")
	assert.NotNil(t, inst.ActivationObligationMaintenanceDuration, "ActivationObligationMaintenanceDuration should be registered")
	assert.NotNil(t, inst.ActivationObligationCatchUpInserted, "ActivationObligationCatchUpInserted should be registered")
	assert.NotNil(t, inst.ActivationObligationPruned, "ActivationObligationPruned should be registered")
	assert.NotNil(t, inst.ActivationObligationFailures, "ActivationObligationFailures should be registered")
	assert.NotNil(t, inst.PackageRegistryObserveDuration, "PackageRegistryObserveDuration histogram should be registered")
	assert.NotNil(t, inst.PackageRegistryGenerationLag, "PackageRegistryGenerationLag histogram should be registered")
	assert.NotNil(t, inst.VulnerabilityIntelligenceFetchDuration, "VulnerabilityIntelligenceFetchDuration histogram should be registered")
	assert.NotNil(t, inst.SecurityAlertFetchDuration, "SecurityAlertFetchDuration histogram should be registered")
	assert.NotNil(t, inst.CICDRunFetchDuration, "CICDRunFetchDuration histogram should be registered")
	assert.NotNil(t, inst.PagerDutyFetchDuration, "PagerDutyFetchDuration histogram should be registered")
	assert.NotNil(t, inst.PagerDutyGenerationLag, "PagerDutyGenerationLag histogram should be registered")
	assert.NotNil(t, inst.JiraFetchDuration, "JiraFetchDuration histogram should be registered")
	assert.NotNil(t, inst.GrafanaFetchDuration, "GrafanaFetchDuration histogram should be registered")
	assert.NotNil(t, inst.PrometheusMimirFetchDuration, "PrometheusMimirFetchDuration histogram should be registered")
	assert.NotNil(t, inst.LokiFetchDuration, "LokiFetchDuration histogram should be registered")
	assert.NotNil(t, inst.TempoFetchDuration, "TempoFetchDuration histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerQueueWaitDuration, "ScannerWorkerQueueWaitDuration histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerScanDuration, "ScannerWorkerScanDuration histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerTargetCount, "ScannerWorkerTargetCount histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerResultCount, "ScannerWorkerResultCount histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerCPUSeconds, "ScannerWorkerCPUSeconds histogram should be registered")
	assert.NotNil(t, inst.ScannerWorkerMemoryBytes, "ScannerWorkerMemoryBytes histogram should be registered")
	assert.NotNil(t, inst.ConfluenceFetchDuration, "ConfluenceFetchDuration histogram should be registered")
	assert.NotNil(t, inst.WebhookRequestDuration, "WebhookRequestDuration histogram should be registered")
	assert.NotNil(t, inst.WebhookStoreDuration, "WebhookStoreDuration histogram should be registered")
	assert.NotNil(t, inst.AWSScanDuration, "AWSScanDuration histogram should be registered")
	assert.NotNil(t, inst.ConfigArtifactDerives, "ConfigArtifactDerives counter should be registered")
	assert.NotNil(t, inst.ConfigArtifactDeriveDuration, "ConfigArtifactDeriveDuration histogram should be registered")
	assert.NotNil(t, inst.OperatorRepositoryRetirementsPurged, "OperatorRepositoryRetirementsPurged counter should be registered")
	assert.NotNil(t, inst.OperatorRepositoryRetirements, "OperatorRepositoryRetirements counter should be registered")
	assert.NotNil(t, inst.DerivedScopesPurged, "DerivedScopesPurged counter should be registered")
	assert.NotNil(t, inst.DerivedScopeCommitsRefused, "DerivedScopeCommitsRefused counter should be registered")
	assert.NotNil(t, inst.CollectorTerminalFailureAcknowledgements, "CollectorTerminalFailureAcknowledgements counter should be registered")
	assert.NotNil(t, inst.CollectorGenerationQuarantined, "CollectorGenerationQuarantined counter should be registered")
	assert.NotNil(t, inst.AdminReplayLedgerOutcomes, "AdminReplayLedgerOutcomes counter should be registered")
	assert.NotNil(t, inst.AdminReplayLedgerStrandedInProgress, "AdminReplayLedgerStrandedInProgress gauge should be registered")
	assert.NotNil(t, inst.RuntimeDeclarationQueryDuration, "RuntimeDeclarationQueryDuration histogram should be registered")
	assert.NotNil(t, inst.RuntimeDeclarationQueryExcluded, "RuntimeDeclarationQueryExcluded counter should be registered")
	assert.NotNil(t, inst.RelationshipIncrementalTriggerDuration, "RelationshipIncrementalTriggerDuration histogram should be registered")
	assert.NotNil(t, inst.RelationshipBackstopDrift, "RelationshipBackstopDrift counter should be registered")
	assert.NotNil(t, inst.RelationshipBackstopShardDuration, "RelationshipBackstopShardDuration histogram should be registered")
	assert.NotNil(t, inst.TerraformStateCloudEdges, "TerraformStateCloudEdges counter should be registered")
	assert.NotNil(t, inst.TerraformStateCrossStackEdges, "TerraformStateCrossStackEdges counter should be registered")
	assert.NotNil(t, inst.TerraformStateTagCorrelations, "TerraformStateTagCorrelations counter should be registered")
	assert.NotNil(t, inst.DNSRecordMaterializationRecords, "DNSRecordMaterializationRecords counter should be registered")
	assert.NotNil(t, inst.KubernetesLiveObjectRows, "KubernetesLiveObjectRows counter should be registered")
	assert.NotNil(t, inst.SupplyChainReadModelRows, "SupplyChainReadModelRows counter should be registered")
	assert.NotNil(t, inst.CurrentStateReadModelRows, "CurrentStateReadModelRows counter should be registered")
	assert.NotNil(t, inst.ObservabilityAssetRows, "ObservabilityAssetRows counter should be registered")
	assert.NotNil(t, inst.PagerDutyEntityRows, "PagerDutyEntityRows counter should be registered")
	assert.NotNil(t, inst.IncidentsCurrentRows, "IncidentsCurrentRows counter should be registered")
	assert.NotNil(t, inst.DNSRecordMaterializationEdges, "DNSRecordMaterializationEdges counter should be registered")
	assert.NotNil(t, inst.TerraformCatalogDeclarationsProjected, "TerraformCatalogDeclarationsProjected counter should be registered")
	assert.NotNil(t, inst.CloudflareMatchedOrigins, "CloudflareMatchedOrigins counter should be registered")
	assert.NotNil(t, inst.CloudflareUnresolvedOriginTargets, "CloudflareUnresolvedOriginTargets counter should be registered")
	assert.NotNil(t, inst.CloudflareOriginBypassFindings, "CloudflareOriginBypassFindings counter should be registered")
}

func TestNewInstrumentsNilMeterError(t *testing.T) {
	inst, err := NewInstruments(nil)

	require.Error(t, err, "NewInstruments should fail with nil meter")
	assert.Nil(t, inst, "Instruments should be nil on error")
	assert.Contains(t, err.Error(), "meter is required", "Error should mention meter requirement")
}

func TestAttrHelpers(t *testing.T) {
	tests := []struct {
		name     string
		attrFunc func(string) string
		wantKey  string
	}{
		{
			name:     "AttrScopeID",
			attrFunc: func(v string) string { return string(AttrScopeID(v).Key) },
			wantKey:  LogKeyScopeID,
		},
		{
			name:     "AttrScopeKind",
			attrFunc: func(v string) string { return string(AttrScopeKind(v).Key) },
			wantKey:  MetricDimensionScopeKind,
		},
		{
			name:     "AttrSource",
			attrFunc: func(v string) string { return string(AttrSource(v).Key) },
			wantKey:  MetricDimensionSource,
		},
		{
			name:     "AttrSourceClass",
			attrFunc: func(v string) string { return string(AttrSourceClass(v).Key) },
			wantKey:  MetricDimensionSourceClass,
		},
		{
			name:     "AttrSourceSystem",
			attrFunc: func(v string) string { return string(AttrSourceSystem(v).Key) },
			wantKey:  MetricDimensionSourceSystem,
		},
		{
			name:     "AttrGenerationID",
			attrFunc: func(v string) string { return string(AttrGenerationID(v).Key) },
			wantKey:  LogKeyGenerationID,
		},
		{
			name:     "AttrCollectorKind",
			attrFunc: func(v string) string { return string(AttrCollectorKind(v).Key) },
			wantKey:  MetricDimensionCollectorKind,
		},
		{
			name:     "AttrAnalyzer",
			attrFunc: func(v string) string { return string(AttrAnalyzer(v).Key) },
			wantKey:  MetricDimensionAnalyzer,
		},
		{
			name:     "AttrTargetKind",
			attrFunc: func(v string) string { return string(AttrTargetKind(v).Key) },
			wantKey:  MetricDimensionTargetKind,
		},
		{
			name:     "AttrLimitKind",
			attrFunc: func(v string) string { return string(AttrLimitKind(v).Key) },
			wantKey:  MetricDimensionLimitKind,
		},
		{
			name:     "AttrDomain",
			attrFunc: func(v string) string { return string(AttrDomain(v).Key) },
			wantKey:  MetricDimensionDomain,
		},
		{
			name:     "AttrPartitionKey",
			attrFunc: func(v string) string { return string(AttrPartitionKey(v).Key) },
			wantKey:  MetricDimensionPartitionKey,
		},
		{
			name:     "AttrRunner",
			attrFunc: func(v string) string { return string(AttrRunner(v).Key) },
			wantKey:  MetricDimensionRunner,
		},
		{
			name:     "AttrLookupResult",
			attrFunc: func(v string) string { return string(AttrLookupResult(v).Key) },
			wantKey:  MetricDimensionLookupResult,
		},
		{
			name:     "AttrErrorType",
			attrFunc: func(v string) string { return string(AttrErrorType(v).Key) },
			wantKey:  MetricDimensionErrorType,
		},
		{
			name:     "AttrOutcome",
			attrFunc: func(v string) string { return string(AttrOutcome(v).Key) },
			wantKey:  MetricDimensionOutcome,
		},
		{
			name:     "AttrGuardrail",
			attrFunc: func(v string) string { return string(AttrGuardrail(v).Key) },
			wantKey:  MetricDimensionGuardrail,
		},
		{
			name:     "AttrPolicyID",
			attrFunc: func(v string) string { return string(AttrPolicyID(v).Key) },
			wantKey:  MetricDimensionPolicyID,
		},
		{
			name:     "AttrEvidenceClass",
			attrFunc: func(v string) string { return string(AttrEvidenceClass(v).Key) },
			wantKey:  MetricDimensionEvidenceClass,
		},
		{
			name:     "AttrBackendKind",
			attrFunc: func(v string) string { return string(AttrBackendKind(v).Key) },
			wantKey:  MetricDimensionBackendKind,
		},
		{
			name:     "AttrConfidence",
			attrFunc: func(v string) string { return string(AttrConfidence(v).Key) },
			wantKey:  MetricDimensionConfidence,
		},
		{
			name:     "AttrRiskType",
			attrFunc: func(v string) string { return string(AttrRiskType(v).Key) },
			wantKey:  MetricDimensionRiskType,
		},
		{
			name:     "AttrSeverity",
			attrFunc: func(v string) string { return string(AttrSeverity(v).Key) },
			wantKey:  MetricDimensionSeverity,
		},
		{
			name:     "AttrResult",
			attrFunc: func(v string) string { return string(AttrResult(v).Key) },
			wantKey:  MetricDimensionResult,
		},
		{
			name:     "AttrReason",
			attrFunc: func(v string) string { return string(AttrReason(v).Key) },
			wantKey:  MetricDimensionReason,
		},
		{
			name:     "AttrKind",
			attrFunc: func(v string) string { return string(AttrKind(v).Key) },
			wantKey:  MetricDimensionKind,
		},
		{
			name:     "AttrAction",
			attrFunc: func(v string) string { return string(AttrAction(v).Key) },
			wantKey:  MetricDimensionAction,
		},
		{
			name:     "AttrProvider",
			attrFunc: func(v string) string { return string(AttrProvider(v).Key) },
			wantKey:  MetricDimensionProvider,
		},
		{
			name:     "AttrProviderKind",
			attrFunc: func(v string) string { return string(AttrProviderKind(v).Key) },
			wantKey:  MetricDimensionProviderKind,
		},
		{
			name:     "AttrProviderProfileClass",
			attrFunc: func(v string) string { return string(AttrProviderProfileClass(v).Key) },
			wantKey:  MetricDimensionProviderProfileClass,
		},
		{
			name:     "AttrEventKind",
			attrFunc: func(v string) string { return string(AttrEventKind(v).Key) },
			wantKey:  MetricDimensionEventKind,
		},
		{
			name:     "AttrDecision",
			attrFunc: func(v string) string { return string(AttrDecision(v).Key) },
			wantKey:  MetricDimensionDecision,
		},
		{
			name:     "AttrStatus",
			attrFunc: func(v string) string { return string(AttrStatus(v).Key) },
			wantKey:  MetricDimensionStatus,
		},
		{
			name:     "AttrFailureClass",
			attrFunc: func(v string) string { return string(AttrFailureClass(v).Key) },
			wantKey:  MetricDimensionFailureClass,
		},
		{
			name:     "AttrStatusClass",
			attrFunc: func(v string) string { return string(AttrStatusClass(v).Key) },
			wantKey:  MetricDimensionStatusClass,
		},
		{
			name:     "AttrService",
			attrFunc: func(v string) string { return string(AttrService(v).Key) },
			wantKey:  MetricDimensionService,
		},
		{
			name:     "AttrAccount",
			attrFunc: func(v string) string { return string(AttrAccount(v).Key) },
			wantKey:  MetricDimensionAccount,
		},
		{
			name:     "AttrRegion",
			attrFunc: func(v string) string { return string(AttrRegion(v).Key) },
			wantKey:  MetricDimensionRegion,
		},
		{
			name:     "AttrSafeLocatorHash",
			attrFunc: func(v string) string { return string(AttrSafeLocatorHash(v).Key) },
			wantKey:  MetricDimensionSafeLocatorHash,
		},
		{
			name:     "AttrWarningKind",
			attrFunc: func(v string) string { return string(AttrWarningKind(v).Key) },
			wantKey:  MetricDimensionWarningKind,
		},
		{
			name:     "AttrResourceType",
			attrFunc: func(v string) string { return string(AttrResourceType(v).Key) },
			wantKey:  MetricDimensionResourceType,
		},
		{
			name:     "AttrBudgetState",
			attrFunc: func(v string) string { return string(AttrBudgetState(v).Key) },
			wantKey:  MetricDimensionBudgetState,
		},
		{
			name:     "AttrBudgetReason",
			attrFunc: func(v string) string { return string(AttrBudgetReason(v).Key) },
			wantKey:  MetricDimensionBudgetReason,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotKey := tt.attrFunc("test-value")
			assert.Equal(t, tt.wantKey, gotKey,
				"Attribute key should match contract constant")
		})
	}
}

// TestAttrPartitionID proves that AttrPartitionID returns the correct dimension
// key and preserves the integer value. It is kept separate from TestAttrHelpers
// because AttrPartitionID takes int, not string.
func TestAttrPartitionID(t *testing.T) {
	t.Parallel()

	kv := AttrPartitionID(3)
	if got := string(kv.Key); got != MetricDimensionPartitionID {
		t.Fatalf("AttrPartitionID key = %q, want %q", got, MetricDimensionPartitionID)
	}
	if got := kv.Value.AsInt64(); got != 3 {
		t.Fatalf("AttrPartitionID value = %d, want 3", got)
	}
}

func TestRegisterObservableGauges_NilInstruments(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	err := RegisterObservableGauges(nil, meter, nil, nil)
	if err == nil {
		t.Fatal("expected error for nil instruments")
	}
}

func TestRegisterObservableGauges_NilMeter(t *testing.T) {
	inst := &Instruments{}
	err := RegisterObservableGauges(inst, nil, nil, nil)
	if err == nil {
		t.Fatal("expected error for nil meter")
	}
}

func TestRegisterObservableGauges_NilObservers(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}
	err := RegisterObservableGauges(inst, meter, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error with nil observers: %v", err)
	}
}

func TestRegisterObservableGauges_WithObservers(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}

	queueObs := &fakeQueueObserver{
		depths: map[string]map[string]int64{
			"projector": {"pending": 5, "in_flight": 2},
		},
		ages: map[string]float64{
			"projector": 30.5,
		},
		sourceDepths: map[string]map[string]map[string]int64{
			"projector": {
				"git": {"pending": 5, "in_flight": 2},
			},
		},
		sourceAges: map[string]map[string]float64{
			"projector": {
				"git": 30.5,
			},
		},
	}
	workerObs := &fakeWorkerObserver{
		counts: map[string]int64{
			"collector": 3,
			"projector": 2,
		},
	}

	err := RegisterObservableGauges(inst, meter, queueObs, workerObs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inst.QueueDepth == nil {
		t.Error("expected QueueDepth gauge to be set")
	}
	if inst.QueueOldestAge == nil {
		t.Error("expected QueueOldestAge gauge to be set")
	}
	if inst.SourceQueueDepth == nil {
		t.Error("expected SourceQueueDepth gauge to be set")
	}
	if inst.SourceQueueOldestAge == nil {
		t.Error("expected SourceQueueOldestAge gauge to be set")
	}
	if inst.WorkerPoolActive == nil {
		t.Error("expected WorkerPoolActive gauge to be set")
	}
}

func TestRegisterAWSClaimConcurrencyGauge(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}

	err := RegisterAWSClaimConcurrencyGauge(inst, meter, &fakeAWSClaimConcurrencyObserver{
		counts: map[string]int64{"123456789012": 2},
	})
	if err != nil {
		t.Fatalf("RegisterAWSClaimConcurrencyGauge() error = %v", err)
	}
	if inst.AWSClaimConcurrency == nil {
		t.Fatalf("AWSClaimConcurrency gauge was not registered")
	}
}

func TestRegisterAcceptanceObservableGauges_NilInputs(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}

	if err := RegisterAcceptanceObservableGauges(nil, meter, nil); err == nil {
		t.Fatal("expected error for nil instruments")
	}
	if err := RegisterAcceptanceObservableGauges(inst, nil, nil); err == nil {
		t.Fatal("expected error for nil meter")
	}
}

func TestRegisterAcceptanceObservableGauges_WithObserver(t *testing.T) {
	meter := sdkmetric.NewMeterProvider().Meter("test")
	inst := &Instruments{}
	observer := &fakeAcceptanceObserver{rows: 42}

	if err := RegisterAcceptanceObservableGauges(inst, meter, observer); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inst.SharedAcceptanceRows == nil {
		t.Fatal("expected SharedAcceptanceRows gauge to be set")
	}
}

func TestRegisterGraphOrphanObservableGauge_WithObserver(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeGraphOrphanObserver{
		counts: map[string]int64{
			"Repository": 3,
			"Platform":   1,
		},
	}

	if err := RegisterGraphOrphanObservableGauge(inst, provider.Meter("test"), observer); err != nil {
		t.Fatalf("RegisterGraphOrphanObservableGauge() error = %v", err)
	}
	if inst.GraphOrphanNodes == nil {
		t.Fatal("GraphOrphanNodes gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_graph_orphan_nodes", map[string]string{"node_label": "Repository"}); got != 3 {
		t.Fatalf("Repository orphan gauge = %d, want 3", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_graph_orphan_nodes", map[string]string{"node_label": "Platform"}); got != 1 {
		t.Fatalf("Platform orphan gauge = %d, want 1", got)
	}
}

type fakeWorkflowFamilyQueueObserver struct {
	depths map[string]map[string]map[string]int64
}

func (f *fakeWorkflowFamilyQueueObserver) WorkflowFamilyQueueDepths(_ context.Context) (map[string]map[string]map[string]int64, error) {
	return f.depths, nil
}

func TestRegisterWorkflowFamilyQueueDepthObservableGauge_NilObserver(t *testing.T) {
	inst := &Instruments{}
	meter := sdkmetric.NewMeterProvider().Meter("test")
	if err := RegisterWorkflowFamilyQueueDepthObservableGauge(inst, meter, nil); err != nil {
		t.Fatalf("RegisterWorkflowFamilyQueueDepthObservableGauge(nil observer) error = %v", err)
	}
	if inst.WorkflowFamilyQueueDepth != nil {
		t.Fatal("gauge should not be registered for a nil observer")
	}
}

func TestRegisterWorkflowFamilyQueueDepthObservableGauge_WithObserver(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeWorkflowFamilyQueueObserver{
		depths: map[string]map[string]map[string]int64{
			"git": {"github": {"pending": 3, "claimed": 1}},
			"aws": {"aws": {"failed_retryable": 2}},
		},
	}

	if err := RegisterWorkflowFamilyQueueDepthObservableGauge(inst, provider.Meter("test"), observer); err != nil {
		t.Fatalf("RegisterWorkflowFamilyQueueDepthObservableGauge() error = %v", err)
	}
	if inst.WorkflowFamilyQueueDepth == nil {
		t.Fatal("WorkflowFamilyQueueDepth gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_workflow_family_queue_depth", map[string]string{
		"collector_kind": "git", "source_system": "github", "status": "pending",
	}); got != 3 {
		t.Fatalf("git/github/pending gauge = %d, want 3", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_workflow_family_queue_depth", map[string]string{
		"collector_kind": "git", "source_system": "github", "status": "claimed",
	}); got != 1 {
		t.Fatalf("git/github/claimed gauge = %d, want 1", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_workflow_family_queue_depth", map[string]string{
		"collector_kind": "aws", "source_system": "aws", "status": "failed_retryable",
	}); got != 2 {
		t.Fatalf("aws/aws/failed_retryable gauge = %d, want 2", got)
	}
}

type fakeEdgesBySourceToolObserver struct {
	counts map[string]int64
}

func (f *fakeEdgesBySourceToolObserver) EdgesBySourceTool(_ context.Context) (map[string]int64, error) {
	return f.counts, nil
}

type fakeFilesByLanguageObserver struct {
	counts map[string]int64
}

func (f *fakeFilesByLanguageObserver) FilesByLanguage(_ context.Context) (map[string]int64, error) {
	return f.counts, nil
}

func testIsValidSourceTool(tool string) bool {
	return tool == "terraform" || tool == "ansible" || tool == "unknown"
}

func TestRegisterEdgesBySourceToolObservableGauge_NilObserver(t *testing.T) {
	t.Parallel()
	inst := &Instruments{}
	meter := sdkmetric.NewMeterProvider().Meter("test")
	if err := RegisterEdgesBySourceToolObservableGauge(inst, meter, nil, testIsValidSourceTool); err != nil {
		t.Fatalf("RegisterEdgesBySourceToolObservableGauge(nil observer) error = %v", err)
	}
	if inst.EdgesBySourceTool != nil {
		t.Fatal("gauge should not be registered for a nil observer")
	}
}

func TestRegisterEdgesBySourceToolObservableGauge_WithObserver(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeEdgesBySourceToolObserver{
		counts: map[string]int64{
			"terraform": 50,
			"ansible":   12,
		},
	}

	if err := RegisterEdgesBySourceToolObservableGauge(inst, provider.Meter("test"), observer, testIsValidSourceTool); err != nil {
		t.Fatalf("RegisterEdgesBySourceToolObservableGauge() error = %v", err)
	}
	if inst.EdgesBySourceTool == nil {
		t.Fatal("EdgesBySourceTool gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "terraform"}); got != 50 {
		t.Fatalf("terraform edge gauge = %d, want 50", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "ansible"}); got != 12 {
		t.Fatalf("ansible edge gauge = %d, want 12", got)
	}
}

func TestRegisterEdgesBySourceToolObservableGauge_UnknownCoercion(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	// "notavalid_tool" is not in sourcetool.Canonical and must be coerced to
	// "unknown" before the label reaches the metric.
	observer := &fakeEdgesBySourceToolObserver{
		counts: map[string]int64{
			"notavalid_tool": 7,
		},
	}

	if err := RegisterEdgesBySourceToolObservableGauge(inst, provider.Meter("test"), observer, testIsValidSourceTool); err != nil {
		t.Fatalf("RegisterEdgesBySourceToolObservableGauge() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	// The out-of-vocabulary token must be coerced to "unknown".
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "unknown"}); got != 7 {
		t.Fatalf("unknown coercion gauge = %d, want 7", got)
	}
}

// TestRegisterEdgesBySourceToolObservableGauge_UnknownCoalesced proves multiple
// out-of-vocabulary tokens (plus a real "unknown") sum into a single "unknown"
// observation — an observable gauge must emit one datapoint per distinct label
// set per callback, so duplicate coerced labels must be coalesced first.
func TestRegisterEdgesBySourceToolObservableGauge_UnknownCoalesced(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeEdgesBySourceToolObserver{
		counts: map[string]int64{
			"stale_tool_a": 3,
			"stale_tool_b": 4,
			"unknown":      5,
			"terraform":    10,
		},
	}

	if err := RegisterEdgesBySourceToolObservableGauge(inst, provider.Meter("test"), observer, testIsValidSourceTool); err != nil {
		t.Fatalf("RegisterEdgesBySourceToolObservableGauge() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	// 3 + 4 + 5 must coalesce into a single unknown=12 datapoint.
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "unknown"}); got != 12 {
		t.Fatalf("coalesced unknown gauge = %d, want 12", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "terraform"}); got != 10 {
		t.Fatalf("terraform gauge = %d, want 10", got)
	}
}

func TestRegisterEdgesBySourceToolObservableGauge_NilValidatorFailsClosed(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeEdgesBySourceToolObserver{
		counts: map[string]int64{
			"terraform": 4,
			"ansible":   6,
		},
	}

	if err := RegisterEdgesBySourceToolObservableGauge(inst, provider.Meter("test"), observer, nil); err != nil {
		t.Fatalf("RegisterEdgesBySourceToolObservableGauge() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_edges_by_source_tool", map[string]string{"source_tool": "unknown"}); got != 10 {
		t.Fatalf("nil-validator coalesced unknown gauge = %d, want 10", got)
	}
}

func TestRegisterFilesByLanguageObservableGauge_NilObserver(t *testing.T) {
	t.Parallel()
	inst := &Instruments{}
	meter := sdkmetric.NewMeterProvider().Meter("test")
	if err := RegisterFilesByLanguageObservableGauge(inst, meter, nil); err != nil {
		t.Fatalf("RegisterFilesByLanguageObservableGauge(nil observer) error = %v", err)
	}
	if inst.FilesByLanguage != nil {
		t.Fatal("gauge should not be registered for a nil observer")
	}
}

func TestRegisterFilesByLanguageObservableGauge_WithObserver(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst := &Instruments{}
	observer := &fakeFilesByLanguageObserver{
		counts: map[string]int64{
			"go":     200,
			"python": 45,
		},
	}

	if err := RegisterFilesByLanguageObservableGauge(inst, provider.Meter("test"), observer); err != nil {
		t.Fatalf("RegisterFilesByLanguageObservableGauge() error = %v", err)
	}
	if inst.FilesByLanguage == nil {
		t.Fatal("FilesByLanguage gauge was not registered")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_files_by_language", map[string]string{"language": "go"}); got != 200 {
		t.Fatalf("go file gauge = %d, want 200", got)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_files_by_language", map[string]string{"language": "python"}); got != 45 {
		t.Fatalf("python file gauge = %d, want 45", got)
	}
}

func TestReconciliationDriftRetractionsCounterRecordsBoundedLabels(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	require.NoError(t, err)

	inst.ReconciliationDriftRetractions.Add(
		context.Background(), 3,
		metric.WithAttributes(
			AttrDomain("canonical_graph"),
			AttrWritePhase("retract"),
			AttrKind("node"),
		),
	)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := int64CounterValue(t, rm, "eshu_dp_reconciliation_drift_retractions_total", map[string]string{
		"domain":      "canonical_graph",
		"write_phase": "retract",
		"kind":        "node",
	}); got != 3 {
		t.Fatalf("reconciliation drift counter = %d, want 3", got)
	}
}

type fakeQueueObserver struct {
	depths       map[string]map[string]int64
	ages         map[string]float64
	sourceDepths map[string]map[string]map[string]int64
	sourceAges   map[string]map[string]float64
}

func (f *fakeQueueObserver) QueueDepths(_ context.Context) (map[string]map[string]int64, error) {
	return f.depths, nil
}

func (f *fakeQueueObserver) QueueOldestAge(_ context.Context) (map[string]float64, error) {
	return f.ages, nil
}

func (f *fakeQueueObserver) SourceQueueDepths(_ context.Context) (map[string]map[string]map[string]int64, error) {
	return f.sourceDepths, nil
}

func (f *fakeQueueObserver) SourceQueueOldestAge(_ context.Context) (map[string]map[string]float64, error) {
	return f.sourceAges, nil
}

type fakeWorkerObserver struct {
	counts map[string]int64
}

func (f *fakeWorkerObserver) ActiveWorkers(_ context.Context) (map[string]int64, error) {
	return f.counts, nil
}

type fakeAWSClaimConcurrencyObserver struct {
	counts map[string]int64
}

func (f *fakeAWSClaimConcurrencyObserver) AWSClaimConcurrency(context.Context) (map[string]int64, error) {
	return f.counts, nil
}

type fakeGraphOrphanObserver struct {
	counts map[string]int64
}

func (f *fakeGraphOrphanObserver) GraphOrphanNodeCounts(context.Context) (map[string]int64, error) {
	return f.counts, nil
}

type fakeAcceptanceObserver struct {
	rows int64
}

func (f *fakeAcceptanceObserver) AcceptanceRowCount(_ context.Context) (int64, error) {
	return f.rows, nil
}

func observableInt64GaugeValue(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	name string,
	wantAttrs map[string]string,
) int64 {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			gauge, ok := metric.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s data type = %T, want Int64 gauge", name, metric.Data)
			}
			for _, point := range gauge.DataPoints {
				attrs := point.Attributes.ToSlice()
				matched := true
				for wantKey, wantValue := range wantAttrs {
					found := false
					for _, attr := range attrs {
						if string(attr.Key) == wantKey && attr.Value.AsString() == wantValue {
							found = true
							break
						}
					}
					if !found {
						matched = false
						break
					}
				}
				if matched {
					return point.Value
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %#v not found", name, wantAttrs)
	return 0
}

func int64CounterValue(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	name string,
	wantAttrs map[string]string,
) int64 {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data type = %T, want Int64 sum", name, metric.Data)
			}
			for _, point := range sum.DataPoints {
				attrs := point.Attributes.ToSlice()
				matched := true
				for wantKey, wantValue := range wantAttrs {
					found := false
					for _, attr := range attrs {
						if string(attr.Key) == wantKey && attr.Value.AsString() == wantValue {
							found = true
							break
						}
					}
					if !found {
						matched = false
						break
					}
				}
				if matched {
					return point.Value
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %#v not found", name, wantAttrs)
	return 0
}

func TestAttrOwnershipFamilyIndirectExposure(t *testing.T) {
	t.Parallel()

	attr := AttrOwnershipFamily("indirect_exposure")
	if string(attr.Key) != MetricDimensionOwnershipFamily {
		t.Fatalf("AttrOwnershipFamily key = %q, want %q", attr.Key, MetricDimensionOwnershipFamily)
	}
	if got := attr.Value.AsString(); got != "indirect_exposure" {
		t.Fatalf("AttrOwnershipFamily value = %q, want %q", got, "indirect_exposure")
	}
}

func TestKubernetesCorrelationEdgesMetricDescription(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	inst, err := NewInstruments(provider.Meter("test"))
	require.NoError(t, err)
	inst.KubernetesCorrelationEdges.Add(context.Background(), 1)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))

	const wantName = "eshu_dp_kubernetes_correlation_edges_total"
	const wantDesc = "Total canonical RUNS_IMAGE live-workload edges committed by resolution_mode (digest, owned_pod_cri_digest)"
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == wantName {
				assert.Equal(t, wantDesc, m.Description)
				return
			}
		}
	}
	t.Fatalf("metric %s not collected", wantName)
}

func TestCrossplaneRedriveMetricsDescriptionsIncludeComposition(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	inst, err := NewInstruments(provider.Meter("test"))
	require.NoError(t, err)
	inst.CrossplaneRedriveTargetsEnqueued.Add(context.Background(), 1)
	inst.CrossplaneRedrivePagesProcessed.Add(context.Background(), 1)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))

	want := map[string]string{
		"eshu_dp_crossplane_redrive_targets_enqueued_total": "Total distinct target Claim or Composition scopes the cross-scope Crossplane re-drive sweep enqueued or reopened a SATISFIED_BY intent for, by read (active, delta_base, or composition discovery leg)",
		"eshu_dp_crossplane_redrive_pages_processed_total":  "Total keyset-paginated pages the cross-scope Crossplane re-drive sweep's target-discovery legs processed, by read (active, delta_base, or composition)",
	}
	seen := make(map[string]bool, len(want))
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if wantDesc, ok := want[m.Name]; ok {
				assert.Equal(t, wantDesc, m.Description)
				seen[m.Name] = true
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Fatalf("metric %s not collected", name)
		}
	}
}
