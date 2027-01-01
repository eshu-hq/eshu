// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated core test table for all Attr* helpers and instrument registrations (#13610); splitting would break the per-helper coverage table invariant.

import (
	"context"
	"errors"
	"math"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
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
	assert.NotNil(t, inst.ComponentExtensionFactQuotaAborts, "ComponentExtensionFactQuotaAborts counter should be registered")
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

// --- Consolidated from instruments_attrs_test.go (issue #13610). ---
// TestAttrHelpersCarryValue proves every uncovered Attr helper passes its
// argument through under its dimension key.
func TestAttrHelpersCarryValue(t *testing.T) {
	t.Parallel()

	strings := []struct {
		name string
		got  attribute.KeyValue
		key  attribute.Key
	}{
		{"field_class", AttrFieldClass("code"), MetricDimensionFieldClass},
		{"collector_instance", AttrCollectorInstanceID("i-1"), MetricDimensionCollectorInstanceID},
		{"claim_mode", AttrClaimMode("batch"), MetricDimensionClaimMode},
		{"constraint", AttrConstraint("mirror"), MetricDimensionConstraint},
		{"fairness_key", AttrFairnessKey("k"), LogKeyFairnessKey},
		{"pacing_signal", AttrPacingSignal("s"), MetricDimensionPacingSignal},
		{"execution_mode", AttrExecutionMode("m"), MetricDimensionExecutionMode},
		{"repo_size_tier", AttrRepoSizeTier("t"), MetricDimensionRepoSizeTier},
		{"skip_reason", AttrSkipReason("r"), MetricDimensionSkipReason},
		{"node_type", AttrNodeType("n"), MetricDimensionNodeType},
		{"edge_type", AttrEdgeType("e"), MetricDimensionEdgeType},
		{"relationship_type", AttrRelationshipType("r"), MetricDimensionRelationshipType},
		{"join_mode", AttrJoinMode("j"), MetricDimensionJoinMode},
		{"ownership_family", AttrOwnershipFamily("o"), MetricDimensionOwnershipFamily},
		{"coverage_signal", AttrCoverageSignal("c"), MetricDimensionCoverageSignal},
		{"resolution_mode", AttrResolutionMode("r"), MetricDimensionResolutionMode},
		{"principal_kind", AttrPrincipalKind("p"), MetricDimensionPrincipalKind},
		{"endpoint_kind", AttrEndpointKind("e"), MetricDimensionEndpointKind},
		{"drift_kind", AttrDriftKind("d"), MetricDimensionDriftKind},
		{"table", AttrTable("t"), MetricDimensionTable},
		{"read", AttrRead("r"), MetricDimensionRead},
		{"caller", AttrCaller("api"), MetricDimensionCaller},
		{"node_label", AttrNodeLabel("n"), MetricDimensionNodeLabel},
		{"property", AttrProperty("p"), MetricDimensionProperty},
		{"branch", AttrBranch("b"), MetricDimensionBranch},
		{"quota_kind", AttrQuotaKind("q"), MetricDimensionQuotaKind},
		{"auth_path", AttrAuthPath("a"), MetricDimensionAuthPath},
		{"gate", AttrGate("g"), MetricDimensionGate},
		{"resource_scope", AttrResourceScope("s"), MetricDimensionResourceScope},
		{"origin", AttrOrigin("nvd"), MetricDimensionOrigin},
		{"fact_kind", AttrFactKind("f"), MetricDimensionFactKind},
		{"route", AttrRoute("r"), MetricDimensionRoute},
		{"media_family", AttrMediaFamily("m"), MetricDimensionMediaFamily},
		{"artifact_family", AttrArtifactFamily("a"), MetricDimensionArtifactFamily},
		{"composite_skip", AttrCompositeSkipReason("c"), MetricDimensionCompositeSkipReason},
		{"phase", AttrPhase("preflight"), MetricDimensionPhase},
		{"stage", AttrStage("parse"), "stage"},
		{"resolved_by", AttrResolvedBy("r"), MetricDimensionResolvedBy},
		{"search_path", AttrSearchPath("p"), MetricDimensionSearchPath},
		{"metadata_path", AttrMetadataPath("p"), MetricDimensionMetadataPath},
		{"classification", AttrClassification("c"), MetricDimensionClassification},
		{"writer", AttrWriter("w"), MetricDimensionWriter},
		{"direction", AttrDirection("d"), MetricDimensionDirection},
		{"edge_class", AttrEdgeClass("e"), MetricDimensionEdgeClass},
		{"model_key", AttrModelKey("m"), MetricDimensionModelKey},
		{"summary_source", AttrSummarySource("s"), MetricDimensionSource},
		{"summary_reason", AttrSummaryReason("r"), MetricDimensionReason},
		{"coverage_state", AttrCoverageState("c"), MetricDimensionCoverageState},
		{"waiting_wake_site_winners", AttrWaitingWakeSite(WaitingWakeSiteWinnersPostCommit), MetricDimensionWaitingWakeSite},
		{"waiting_wake_site_relationship", AttrWaitingWakeSite(WaitingWakeSiteRelationshipPostCommit), MetricDimensionWaitingWakeSite},
		{"waiting_wake_site_phase_coarse", AttrWaitingWakeSite(WaitingWakeSitePhaseCoarsePostCommit), MetricDimensionWaitingWakeSite},
	}
	for _, tc := range strings {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.got.Key != tc.key {
				t.Fatalf("attr key = %q, want %q", tc.got.Key, tc.key)
			}
			if tc.got.Value.AsString() == "" {
				t.Fatalf("attr %q dropped its value: %#v", tc.name, tc.got.Value)
			}
		})
	}
	if got := AttrClaimPriority(3); got.Key != MetricDimensionClaimPriority || got.Value.AsInt64() != 3 {
		t.Fatalf("AttrClaimPriority = %#v, want claim_priority=3", got)
	}
	if kinds := SourceFileKinds(); !reflect.DeepEqual(kinds, []string{"code", "package_manifest", "config", "other"}) {
		t.Fatalf("SourceFileKinds = %#v, want the bounded ordered set", kinds)
	}
}

// TestAttrKeysAreRegistered proves every uncovered Attr helper's key is a
// member of the frozen dimension or log-key set, so dashboards and log
// queries can resolve what the helpers emit.
func TestAttrKeysAreRegistered(t *testing.T) {
	t.Parallel()

	dimensions := MetricDimensionKeys()
	logs := LogKeys()
	metricAttrs := []attribute.KeyValue{
		AttrFieldClass("x"), AttrCollectorInstanceID("x"), AttrPacingSignal("x"),
		AttrExecutionMode("x"), AttrRepoSizeTier("x"), AttrSkipReason("x"),
		AttrNodeType("x"), AttrEdgeType("x"), AttrRelationshipType("x"),
		AttrJoinMode("x"), AttrOwnershipFamily("x"), AttrCoverageSignal("x"),
		AttrResolutionMode("x"), AttrPrincipalKind("x"), AttrEndpointKind("x"),
		AttrDriftKind("x"), AttrTable("x"), AttrRead("x"), AttrNodeLabel("x"),
		AttrProperty("x"), AttrBranch("x"), AttrQuotaKind("x"), AttrAuthPath("x"),
		AttrGate("x"), AttrResourceScope("x"), AttrFactKind("x"), AttrRoute("x"), AttrOrigin("x"),
		AttrMediaFamily("x"), AttrArtifactFamily("x"), AttrCompositeSkipReason("x"),
		AttrPhase("x"), AttrResolvedBy("x"), AttrSearchPath("x"), AttrMetadataPath("x"),
		AttrClassification("x"), AttrWriter("x"), AttrDirection("x"), AttrEdgeClass("x"),
		AttrModelKey("x"), AttrSummarySource("x"), AttrSummaryReason("x"), AttrCoverageState("x"),
	}
	for _, attr := range metricAttrs {
		if !slices.Contains(dimensions, string(attr.Key)) {
			t.Errorf("dimension key %q has no registry member", attr.Key)
		}
	}
	if got := AttrClaimPriority(1); !slices.Contains(dimensions, string(got.Key)) {
		t.Errorf("dimension key %q has no registry member", got.Key)
	}
	if got := AttrFairnessKey("x"); !slices.Contains(logs, string(got.Key)) {
		t.Errorf("log key %q has no registry member", got.Key)
	}
}

// TestAttrResolvedByValues pins all bounded resolved_by outcomes used by
// eshu_dp_entity_context_resolution_total.
func TestAttrResolvedByValues(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"anchor", "fallback", "content", "none"} {
		got := AttrResolvedBy(value)
		if got.Key != MetricDimensionResolvedBy || got.Value.AsString() != value {
			t.Fatalf("AttrResolvedBy(%q) = %#v", value, got)
		}
	}
}

// --- Consolidated from instruments_gauges_test.go (issue #13610). ---
// stubGenerationAgeObserver reports canned active-generation age buckets.
type stubGenerationAgeObserver struct {
	counts map[string]int64
	err    error
}

func (s stubGenerationAgeObserver) ActiveGenerationsByAge(context.Context) (map[string]int64, error) {
	return s.counts, s.err
}

// stubPoisonObserver reports canned dead-letter class sizes.
type stubPoisonObserver struct {
	scopes int64
	items  int64
	oldest float64
	err    error
}

func (s stubPoisonObserver) PoisonDeadLetterCounts(context.Context) (int64, int64, float64, error) {
	return s.scopes, s.items, s.oldest, s.err
}

// stubFairnessDepthObserver reports canned fairness-key depths.
type stubFairnessDepthObserver struct {
	depths map[string]map[string]WorkflowFairnessFamilyDepth
	err    error
}

func (s stubFairnessDepthObserver) WorkflowFairnessKeyDepths(context.Context) (map[string]map[string]WorkflowFairnessFamilyDepth, error) {
	return s.depths, s.err
}

// gaugeTestMeter returns a meter backed by a manual reader for assertions.
func gaugeTestMeter() (metric.Meter, *sdkmetric.ManualReader) {
	reader := sdkmetric.NewManualReader()
	return sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"), reader
}

// errGaugeBoom is the sentinel registration failure the fake meters report.
var errGaugeBoom = errors.New("gauge boom")

// flakyGaugeMeter delegates to a real meter until its failOn-th gauge
// registration, which fails, so each registration error branch is reachable.
type flakyGaugeMeter struct {
	metric.Meter
	calls  int
	failOn int
}

func (m *flakyGaugeMeter) Int64ObservableGauge(name string, opts ...metric.Int64ObservableGaugeOption) (metric.Int64ObservableGauge, error) {
	m.calls++
	if m.calls == m.failOn {
		var gauge metric.Int64ObservableGauge
		return gauge, errGaugeBoom
	}
	return m.Meter.Int64ObservableGauge(name, opts...)
}

func (m *flakyGaugeMeter) Float64ObservableGauge(name string, opts ...metric.Float64ObservableGaugeOption) (metric.Float64ObservableGauge, error) {
	m.calls++
	if m.calls == m.failOn {
		var gauge metric.Float64ObservableGauge
		return gauge, errGaugeBoom
	}
	return m.Meter.Float64ObservableGauge(name, opts...)
}

func (m *flakyGaugeMeter) Int64Counter(name string, opts ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64Counter
		return inst, errGaugeBoom
	}
	return m.Meter.Int64Counter(name, opts...)
}

func (m *flakyGaugeMeter) Int64UpDownCounter(name string, opts ...metric.Int64UpDownCounterOption) (metric.Int64UpDownCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64UpDownCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Int64UpDownCounter(name, opts...)
}

func (m *flakyGaugeMeter) Int64Histogram(name string, opts ...metric.Int64HistogramOption) (metric.Int64Histogram, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64Histogram
		return inst, errGaugeBoom
	}
	return m.Meter.Int64Histogram(name, opts...)
}

func (m *flakyGaugeMeter) Int64Gauge(name string, opts ...metric.Int64GaugeOption) (metric.Int64Gauge, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64Gauge
		return inst, errGaugeBoom
	}
	return m.Meter.Int64Gauge(name, opts...)
}

func (m *flakyGaugeMeter) Int64ObservableCounter(name string, opts ...metric.Int64ObservableCounterOption) (metric.Int64ObservableCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64ObservableCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Int64ObservableCounter(name, opts...)
}

func (m *flakyGaugeMeter) Int64ObservableUpDownCounter(name string, opts ...metric.Int64ObservableUpDownCounterOption) (metric.Int64ObservableUpDownCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Int64ObservableUpDownCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Int64ObservableUpDownCounter(name, opts...)
}

func (m *flakyGaugeMeter) Float64Counter(name string, opts ...metric.Float64CounterOption) (metric.Float64Counter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64Counter
		return inst, errGaugeBoom
	}
	return m.Meter.Float64Counter(name, opts...)
}

func (m *flakyGaugeMeter) Float64UpDownCounter(name string, opts ...metric.Float64UpDownCounterOption) (metric.Float64UpDownCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64UpDownCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Float64UpDownCounter(name, opts...)
}

func (m *flakyGaugeMeter) Float64Histogram(name string, opts ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64Histogram
		return inst, errGaugeBoom
	}
	return m.Meter.Float64Histogram(name, opts...)
}

func (m *flakyGaugeMeter) Float64Gauge(name string, opts ...metric.Float64GaugeOption) (metric.Float64Gauge, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64Gauge
		return inst, errGaugeBoom
	}
	return m.Meter.Float64Gauge(name, opts...)
}

func (m *flakyGaugeMeter) Float64ObservableCounter(name string, opts ...metric.Float64ObservableCounterOption) (metric.Float64ObservableCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64ObservableCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Float64ObservableCounter(name, opts...)
}

func (m *flakyGaugeMeter) Float64ObservableUpDownCounter(name string, opts ...metric.Float64ObservableUpDownCounterOption) (metric.Float64ObservableUpDownCounter, error) {
	m.calls++
	if m.calls == m.failOn {
		var inst metric.Float64ObservableUpDownCounter
		return inst, errGaugeBoom
	}
	return m.Meter.Float64ObservableUpDownCounter(name, opts...)
}

// callbackFailMeter delegates to a real meter except RegisterCallback,
// which always fails, reaching the callback-registration error branches.
type callbackFailMeter struct {
	metric.Meter
}

func (m callbackFailMeter) RegisterCallback(_ metric.Callback, _ ...metric.Observable) (metric.Registration, error) {
	return nil, errGaugeBoom
}

// flakyTestMeter wraps gaugeTestMeter with failOn-th gauge failure.
func flakyTestMeter(failOn int) metric.Meter {
	meter, _ := gaugeTestMeter()
	return &flakyGaugeMeter{Meter: meter, failOn: failOn}
}

// collectIntGauges gathers int64 gauge values by metric name.
func collectIntGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if gauge, ok := m.Data.(metricdata.Gauge[int64]); ok {
				for _, dp := range gauge.DataPoints {
					got[m.Name] += dp.Value
				}
			}
		}
	}
	return got
}

// collectFloatGauges gathers float64 gauge values by metric name.
func collectFloatGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]float64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]float64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if gauge, ok := m.Data.(metricdata.Gauge[float64]); ok {
				for _, dp := range gauge.DataPoints {
					got[m.Name] += dp.Value
				}
			}
		}
	}
	return got
}

// TestRegisterActiveGenerationAgeGauge proves guards, reporting, and
// observer-error propagation.
func TestRegisterActiveGenerationAgeGauge(t *testing.T) {
	t.Parallel()

	meter, _ := gaugeTestMeter()
	if err := RegisterActiveGenerationAgeObservableGauge(nil, meter, stubGenerationAgeObserver{}); err == nil {
		t.Fatal("nil instruments registered without error, want a failure")
	}
	if err := RegisterActiveGenerationAgeObservableGauge(&Instruments{}, nil, stubGenerationAgeObserver{}); err == nil {
		t.Fatal("nil meter registered without error, want a failure")
	}
	if err := RegisterActiveGenerationAgeObservableGauge(&Instruments{}, meter, nil); err != nil {
		t.Fatalf("nil observer err = %v, want nil skip", err)
	}
	meter, reader := gaugeTestMeter()
	inst := &Instruments{}
	observer := stubGenerationAgeObserver{counts: map[string]int64{"fresh": 2, "stuck": 1}}
	if err := RegisterActiveGenerationAgeObservableGauge(inst, meter, observer); err != nil {
		t.Fatalf("register err = %v, want nil", err)
	}
	if inst.ActiveGenerationsByAge == nil {
		t.Fatal("ActiveGenerationsByAge gauge is nil after registration")
	}
	if got := collectIntGauges(t, reader)["eshu_dp_active_generations"]; got != 3 {
		t.Fatalf("active generations total = %d, want 3", got)
	}
	failingMeter, failingReader := gaugeTestMeter()
	if err := RegisterActiveGenerationAgeObservableGauge(&Instruments{}, failingMeter,
		stubGenerationAgeObserver{err: errors.New("store down")}); err != nil {
		t.Fatalf("register err = %v, want nil (errors surface at collect)", err)
	}
	var rm metricdata.ResourceMetrics
	if err := failingReader.Collect(context.Background(), &rm); err == nil {
		t.Fatal("Collect with a failing observer succeeded, want the observer error")
	}
	if err := RegisterActiveGenerationAgeObservableGauge(&Instruments{}, flakyTestMeter(1),
		stubGenerationAgeObserver{}); err == nil {
		t.Fatal("failing gauge registration succeeded, want the wrapped error")
	}
}

// TestRegisterPoisonLivenessGauges proves the one-query snapshot reports
// scopes, items, and oldest age together.
func TestRegisterPoisonLivenessGauges(t *testing.T) {
	t.Parallel()

	meter, _ := gaugeTestMeter()
	if err := RegisterPoisonLivenessObservableGauges(nil, meter, stubPoisonObserver{}); err == nil {
		t.Fatal("nil instruments registered without error, want a failure")
	}
	if err := RegisterPoisonLivenessObservableGauges(&Instruments{}, nil, stubPoisonObserver{}); err == nil {
		t.Fatal("nil meter registered without error, want a failure")
	}
	if err := RegisterPoisonLivenessObservableGauges(&Instruments{}, meter, nil); err != nil {
		t.Fatalf("nil observer err = %v, want nil skip", err)
	}
	meter, reader := gaugeTestMeter()
	inst := &Instruments{}
	observer := stubPoisonObserver{scopes: 2, items: 5, oldest: 3600}
	if err := RegisterPoisonLivenessObservableGauges(inst, meter, observer); err != nil {
		t.Fatalf("register err = %v, want nil", err)
	}
	if inst.PoisonDeadLetterScopes == nil || inst.PoisonDeadLetterItems == nil || inst.PoisonDeadLetterOldestAgeSeconds == nil {
		t.Fatalf("poison gauges not all registered: %+v", inst)
	}
	ints := collectIntGauges(t, reader)
	if ints["eshu_dp_poison_dead_letter_scopes"] != 2 || ints["eshu_dp_poison_dead_letter_items"] != 5 {
		t.Fatalf("poison counts = %#v, want scopes 2 and items 5", ints)
	}
	floats := collectFloatGauges(t, reader)
	if floats["eshu_dp_poison_dead_letter_oldest_age_seconds"] != 3600 {
		t.Fatalf("poison oldest age = %#v, want 3600", floats)
	}
	for failOn := 1; failOn <= 3; failOn++ {
		if err := RegisterPoisonLivenessObservableGauges(&Instruments{}, flakyTestMeter(failOn),
			stubPoisonObserver{}); err == nil {
			t.Fatalf("poison gauge %d failing registration succeeded, want the wrapped error", failOn)
		}
	}
	realMeter, _ := gaugeTestMeter()
	if err := RegisterPoisonLivenessObservableGauges(&Instruments{},
		callbackFailMeter{Meter: realMeter}, stubPoisonObserver{}); err == nil {
		t.Fatal("poison callback failing registration succeeded, want the wrapped error")
	}
}

// TestRegisterFairnessKeyDepthGauges proves depth and count series report
// with the top-keys bound enforced.
func TestRegisterFairnessKeyDepthGauges(t *testing.T) {
	t.Parallel()

	meter, _ := gaugeTestMeter()
	if err := RegisterWorkflowFairnessKeyDepthObservableGauges(nil, meter, stubFairnessDepthObserver{}); err == nil {
		t.Fatal("nil instruments registered without error, want a failure")
	}
	if err := RegisterWorkflowFairnessKeyDepthObservableGauges(&Instruments{}, nil, stubFairnessDepthObserver{}); err == nil {
		t.Fatal("nil meter registered without error, want a failure")
	}
	if err := RegisterWorkflowFairnessKeyDepthObservableGauges(&Instruments{}, meter, nil); err != nil {
		t.Fatalf("nil observer err = %v, want nil skip", err)
	}
	top := make([]WorkflowFairnessKeyPending, 0, WorkflowFairnessTopKeys+2)
	for i := 0; i < WorkflowFairnessTopKeys+2; i++ {
		top = append(top, WorkflowFairnessKeyPending{Key: "k-" + string(rune(int('a')+i)), Pending: 1})
	}
	meter, reader := gaugeTestMeter()
	inst := &Instruments{}
	observer := stubFairnessDepthObserver{depths: map[string]map[string]WorkflowFairnessFamilyDepth{
		"git": {"i-1": {DistinctKeys: 4, Top: top}},
	}}
	if err := RegisterWorkflowFairnessKeyDepthObservableGauges(inst, meter, observer); err != nil {
		t.Fatalf("register err = %v, want nil", err)
	}
	ints := collectIntGauges(t, reader)
	if ints["eshu_dp_workflow_fairness_key_depth"] != WorkflowFairnessTopKeys {
		t.Fatalf("fairness depth total = %d, want the top-keys bound %d", ints["eshu_dp_workflow_fairness_key_depth"], WorkflowFairnessTopKeys)
	}
	if ints["eshu_dp_workflow_fairness_key_count"] != 4 {
		t.Fatalf("fairness key count = %d, want 4", ints["eshu_dp_workflow_fairness_key_count"])
	}
	for failOn := 1; failOn <= 2; failOn++ {
		if err := RegisterWorkflowFairnessKeyDepthObservableGauges(&Instruments{}, flakyTestMeter(failOn),
			stubFairnessDepthObserver{}); err == nil {
			t.Fatalf("fairness gauge %d failing registration succeeded, want the wrapped error", failOn)
		}
	}
}

// TestRecordGOMEMLIMIT proves nil skipping, that the gauge reports the
// runtime's effective memory limit (including one set by the GOMEMLIMIT
// environment variable, which ConfigureMemoryLimit reports as 0; #9567), that
// no limit reads 0, and duplicate-registration failure. It changes the
// process-wide memory limit, so it does not run in parallel.
func TestRecordGOMEMLIMIT(t *testing.T) {
	previous := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(previous) })

	if err := RecordGOMEMLIMIT(nil); err != nil {
		t.Fatalf("nil meter err = %v, want nil skip", err)
	}
	meter, reader := gaugeTestMeter()
	if err := RecordGOMEMLIMIT(meter); err != nil {
		t.Fatalf("record err = %v, want nil", err)
	}
	debug.SetMemoryLimit(3 << 30)
	if got := collectIntGauges(t, reader)["eshu_dp_gomemlimit_bytes"]; got != 3<<30 {
		t.Fatalf("gomemlimit = %d, want %d (the live runtime limit)", got, int64(3<<30))
	}
	debug.SetMemoryLimit(math.MaxInt64)
	if got := collectIntGauges(t, reader)["eshu_dp_gomemlimit_bytes"]; got != 0 {
		t.Fatalf("gomemlimit with no limit = %d, want 0", got)
	}
	if err := RecordGOMEMLIMIT(flakyTestMeter(1)); err == nil {
		t.Fatal("failing registration succeeded, want the SDK error")
	}
}

// --- Consolidated from instruments_record_coverage_test.go (issue #13610). ---
// requeueCoverageObserver is a QueueObserver that also reports requeue reason
// depths so RegisterObservableGauges wires the requeue gauges.
type requeueCoverageObserver struct{}

func (requeueCoverageObserver) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	return map[string]map[string]int64{"reducer": {"pending": 3}}, nil
}

func (requeueCoverageObserver) QueueOldestAge(context.Context) (map[string]float64, error) {
	return map[string]float64{"reducer": 42}, nil
}

func (requeueCoverageObserver) RequeueReasonDepths(context.Context) (map[string]map[string]map[string]int64, error) {
	return map[string]map[string]map[string]int64{
		"reducer": {"pending": {"legacy_unclassified": 2}},
	}, nil
}

func (requeueCoverageObserver) RequeueReasonOldestAge(context.Context) (map[string]float64, error) {
	return map[string]float64{"legacy_unclassified": 7}, nil
}

// TestRecordFamilyHelpersRecordThroughRealMeter exercises the Record* helpers
// and observable-gauge registration whose incidental coverage came from the
// contract and logging statements that moved to the SDK in eshu-sdk#143 AC3.
// Every call goes through a real SDK meter; the collected metrics prove the
// helpers recorded instead of no-oping.
func TestRecordFamilyHelpersRecordThroughRealMeter(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")
	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if err := RegisterObservableGauges(inst, meter, requeueCoverageObserver{}, nil); err != nil {
		t.Fatalf("RegisterObservableGauges() error = %v, want nil", err)
	}
	if inst.RequeueReasonDepth == nil || inst.RequeueReasonOldestAge == nil {
		t.Fatal("requeue reason gauges not registered for a RequeueReasonObserver")
	}

	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	inst.RecordTerraformStateCloudEdgeOutcome(ctx, "materialized", 2)
	inst.RecordKubernetesLiveObjectRows(ctx, "projected", 3)
	inst.RecordSupplyChainReadModelRows(ctx, "winners", "projected", 1)
	inst.RecordCurrentStateReadModelRows(ctx, "winners", "projected", 1)
	inst.RecordObservabilityAssetRows(ctx, "projected", 1)
	inst.RecordPagerDutyEntityRows(ctx, "projected", 1)
	inst.RecordIncidentsCurrentRows(ctx, "projected", 1)
	inst.RecordDNSRecordMaterializationRecordOutcome(ctx, "cloudflare", "materialized", 1)
	inst.RecordDNSRecordMaterializationEdgeOutcome(ctx, "cloudflare", "materialized", 1)
	inst.RecordCloudflareMatchedOrigin(ctx, "cloudflare", "exact", 1)
	inst.RecordCloudflareUnresolvedOriginTarget(ctx, "no_origin", 1)
	inst.RecordCloudflareOriginBypassFinding(ctx, "found", "direct_ip", 1)
	inst.RecordGHSAWindowAdvance(ctx, "reviewed", GHSAWindowOutcomeAdvanced)
	RecordReducerRequeue(ctx, inst, RequeueReason("legacy_unclassified"), 2)

	inst.RecordEcosystemDependencyGraph(ctx, EcosystemDependencyGraphScopePlatform, EcosystemDependencyGraphOutcomeOK, time.Millisecond)
	inst.RecordEcosystemDependencyGraph(ctx, "bogus-scope", "bogus-outcome", time.Millisecond)

	inst.RecordSupplyChainImpactSupportsRows(ctx, "upsert", "writer", 2)
	inst.RecordSupplyChainImpactSupportsRead(ctx, "reader", "ok")
	inst.RecordSupplyChainImpactSupportsDrainRawRows(ctx, "reader", 5)
	inst.RecordSupplyChainImpactSupportsDrainDuration(ctx, "reader", time.Millisecond)
	inst.RecordSupplyChainImpactStaleCopyRepairs(ctx, SupplyChainImpactStaleCopyTransitionRetractedToActive, 1)

	inst.RecordSupplyChainImpactWinnersWatermark(now)
	end := inst.BeginSupplyChainImpactWinnersResweep(SupplyChainImpactWinnersPathFull)
	end()
	inst.RecordSupplyChainImpactWinnersCommit(SupplyChainImpactWinnersPathFull, now)
	inst.RecordSupplyChainImpactWinnersContract(1, 1)
	inst.RecordSupplyChainImpactWinnersFullResweep(ctx, "seed")
	inst.RecordSupplyChainImpactWinnersStandDown(ctx)
	inst.RecordSupplyChainImpactWinnersDirtyLog(4, time.Second)
	inst.RecordSupplyChainImpactWinnersTickPhase(ctx, "capture", time.Millisecond)
	inst.RecordSupplyChainImpactWinnersCapture(ctx, "writer", 2)
	inst.RecordSupplyChainImpactWinnersStaging(3, time.Second, true)
	inst.RecordSupplyChainImpactWinnersStagingCollapsed(ctx, 2)
	inst.RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx, 1)
	inst.RecordSupplyChainImpactWinnersSettleSkipped(ctx, SupplyChainImpactWinnersSettleSkipNotInChunk, 1)
	inst.RecordSupplyChainImpactWinnersSettleSkipped(ctx, "unknown_reason", 1)

	inst.RecordSupplyChainImpactWinnersFullSweepSkipped(ctx, SupplyChainImpactWinnersFullSweepSkipNoRunningSweep)
	inst.RecordSupplyChainImpactWinnersFullSweepAbort(ctx, "cause")
	inst.RecordSupplyChainImpactWinnersFullSweepHalving(ctx, "cause")
	inst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, true, 2, 10)
	inst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, false, 2, 10)
	inst.RecordSupplyChainImpactWinnersFullSweepBatch(ctx, time.Millisecond)
	inst.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, time.Millisecond, true)
	inst.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, time.Millisecond, false)
	inst.RecordSupplyChainImpactWinnersFullSweepStart(ctx, true)
	inst.RecordSupplyChainImpactWinnersFullSweepFinish(ctx)

	var nilInst *Instruments
	nilInst.RecordTerraformStateCloudEdgeOutcome(ctx, "materialized", 1)
	nilInst.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, true, 1, 1)
	RecordReducerRequeue(ctx, nil, RequeueReason("legacy_unclassified"), 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	metrics := 0
	for _, scope := range rm.ScopeMetrics {
		metrics += len(scope.Metrics)
	}
	if metrics < 20 {
		t.Fatalf("collected %d metrics, want the record helpers and gauges to produce at least 20", metrics)
	}
}

// TestClosedVocabularyHelpersPinTheirSets pins the closed-set helpers whose
// coverage also came from the moved contract statements.
func TestClosedVocabularyHelpersPinTheirSets(t *testing.T) {
	t.Parallel()

	if got := NormalizePreparseIdentityDropReason(PreparseDropFileReadFailed); got != PreparseDropFileReadFailed {
		t.Fatalf("NormalizePreparseIdentityDropReason(known) = %q, want it unchanged", got)
	}
	if got := NormalizePreparseIdentityDropReason("not_a_reason"); got != PreparseDropOther {
		t.Fatalf("NormalizePreparseIdentityDropReason(unknown) = %q, want %q", got, PreparseDropOther)
	}
	if reasons := PreparseIdentityDropReasons(); len(reasons) != 10 {
		t.Fatalf("PreparseIdentityDropReasons() = %d reasons, want 10", len(reasons))
	}
	if len(NVDBaselineOutcomes()) == 0 {
		t.Fatal("NVDBaselineOutcomes() is empty")
	}
	if len(NVDBaselineSeedRotationDirectionSet()) == 0 {
		t.Fatal("NVDBaselineSeedRotationDirectionSet() is empty")
	}
	if got := AttrTransition(SupplyChainImpactStaleCopyTransitionRetractedToActive); string(got.Key) != MetricDimensionTransition {
		t.Fatalf("AttrTransition key = %q, want %q", got.Key, MetricDimensionTransition)
	}
	if got := AttrFanOutReadSite(FanOutReadSiteRepository); string(got.Key) != MetricDimensionSite {
		t.Fatalf("AttrFanOutReadSite key = %q, want %q", got.Key, MetricDimensionSite)
	}
	if got := AttrFanOutReadKind(FanOutReadKindInFlightEarly); string(got.Key) != MetricDimensionKind {
		t.Fatalf("AttrFanOutReadKind key = %q, want %q", got.Key, MetricDimensionKind)
	}
}

// --- Consolidated from instruments_register_errors_test.go (issue #13610). ---
// stubAcceptanceObserver reports a canned shared-acceptance row count.
type stubAcceptanceObserver struct{ count int64 }

func (s stubAcceptanceObserver) AcceptanceRowCount(context.Context) (int64, error) {
	return s.count, nil
}

// stubAWSClaimObserver reports canned AWS claim counts by account.
type stubAWSClaimObserver struct{ counts map[string]int64 }

func (s stubAWSClaimObserver) AWSClaimConcurrency(context.Context) (map[string]int64, error) {
	return s.counts, nil
}

// stubEdgesObserver reports canned edge counts by source tool.
type stubEdgesObserver struct{ counts map[string]int64 }

func (s stubEdgesObserver) EdgesBySourceTool(context.Context) (map[string]int64, error) {
	return s.counts, nil
}

// stubFilesLangObserver reports canned file counts by language.
type stubFilesLangObserver struct{ counts map[string]int64 }

func (s stubFilesLangObserver) FilesByLanguage(context.Context) (map[string]int64, error) {
	return s.counts, nil
}

// stubFamilyDepthObserver reports canned family queue depths.
type stubFamilyDepthObserver struct {
	depths map[string]map[string]map[string]int64
}

func (s stubFamilyDepthObserver) WorkflowFamilyQueueDepths(context.Context) (map[string]map[string]map[string]int64, error) {
	return s.depths, nil
}

// stubOrphanObserver reports canned orphan node counts by label.
type stubOrphanObserver struct{ counts map[string]int64 }

func (s stubOrphanObserver) GraphOrphanNodeCounts(context.Context) (map[string]int64, error) {
	return s.counts, nil
}

// stubClaimInvariantObserver reports canned projector claim invariants.
type stubClaimInvariantObserver struct {
	leases  int64
	missing int64
}

func (s stubClaimInvariantObserver) ProjectorScopesWithMultipleLiveLeases(context.Context) (int64, error) {
	return s.leases, nil
}

func (s stubClaimInvariantObserver) ProjectorScopesMissingClaimFence(context.Context) (int64, error) {
	return s.missing, nil
}

// stubMarkedWriteObserver reports a canned marked-write age.
type stubMarkedWriteObserver struct{ age float64 }

func (s stubMarkedWriteObserver) ProjectorMarkedWriteOldestAge(context.Context) (float64, error) {
	return s.age, nil
}

// stubRawRowsObserver reports a canned raw-row count.
type stubRawRowsObserver struct{ count int64 }

func (s stubRawRowsObserver) ContentPolicyRawRows(context.Context) (int64, error) {
	return s.count, nil
}

// TestRegisterInstrumentsFailLoud proves every meter/inst registration
// helper propagates a failing meter as a "register ..." error, so startup
// cannot silently run blind.
func TestRegisterInstrumentsFailLoud(t *testing.T) {
	t.Parallel()

	calls := []struct {
		name string
		call func(metric.Meter) error
	}{
		{"activation_obligation", func(m metric.Meter) error { return registerActivationObligationInstruments(m, &Instruments{}) }},
		{"relationship_maintenance", func(m metric.Meter) error { return registerRelationshipMaintenanceInstruments(m, &Instruments{}) }},
		{"changed_since", func(m metric.Meter) error { return registerChangedSinceLinkInstruments(m, &Instruments{}) }},
		{"cicd_webhook", func(m metric.Meter) error { return registerCICDRunWebhookInstruments(m, &Instruments{}) }},
		{"collector_terminal_failure", func(m metric.Meter) error { return registerCollectorTerminalFailureAcknowledgements(m, &Instruments{}) }},
		{"collector_generation_quarantine", func(m metric.Meter) error { return registerCollectorGenerationQuarantine(m, &Instruments{}) }},
		{"collector_instance_projection", func(m metric.Meter) error { return registerCollectorInstanceProjectionRepair(m, &Instruments{}) }},
		{"completion_wake", func(m metric.Meter) error { return registerCompletionWakeInstruments(m, &Instruments{}) }},
		{"cross_scope_completion", func(m metric.Meter) error { return registerCrossScopeCompletionInstruments(m, &Instruments{}) }},
		{"reducer_admission_depth", func(m metric.Meter) error { return registerReducerAdmissionDepthInstruments(m, &Instruments{}) }},
		{"component_extension", func(m metric.Meter) error { return registerComponentExtensionInstruments(m, &Instruments{}) }},
		{"config_artifact_candidates", func(m metric.Meter) error { return registerConfigArtifactCandidates(m, &Instruments{}) }},
		{"config_artifact_derive", func(m metric.Meter) error { return registerConfigArtifactDeriveInstruments(m, &Instruments{}) }},
		{"config_artifact_walker", func(m metric.Meter) error { return registerConfigArtifactWalkerInstruments(m, &Instruments{}) }},
		{"config_artifact_shadow", func(m metric.Meter) error { return registerConfigArtifactShadowCompareInstruments(m, &Instruments{}) }},
		{"config_artifact_read", func(m metric.Meter) error { return registerConfigArtifactReadInstruments(m, &Instruments{}) }},
		{"content_store_policy", func(m metric.Meter) error { return registerContentStorePolicyInstruments(m, &Instruments{}) }},
		{"deferred_backfill_block", func(m metric.Meter) error { return registerDeferredBackfillBlockInstruments(m, &Instruments{}) }},
		{"supply_chain_impact_winners", func(m metric.Meter) error { return registerSupplyChainImpactWinnersInstruments(m, &Instruments{}) }},
		{"vulnerability_source_state", func(m metric.Meter) error { return registerVulnerabilitySourceStateInstruments(m, &Instruments{}) }},
		{"claim_commit_observer", func(m metric.Meter) error { return registerClaimCommitObserverInstruments(m, &Instruments{}) }},
		{"deferred_backfill_targeted", func(m metric.Meter) error { return registerDeferredBackfillTargeted(m, &Instruments{}) }},
		{"delta_baseline_fence", func(m metric.Meter) error { return registerProjectorDeltaBaselineFence(m, &Instruments{}) }},
		{"delta_base_missing_reindex", func(m metric.Meter) error { return registerProjectorDeltaBaseMissingReindex(m, &Instruments{}) }},
		{"delta_touched_ratio", func(m metric.Meter) error { return registerCollectorDeltaTouchedRatio(m, &Instruments{}) }},
		{"delta_union", func(m metric.Meter) error { return registerProjectorDeltaUnion(m, &Instruments{}) }},
		{"entity_context_resolution", func(m metric.Meter) error { return registerEntityContextResolutionInstruments(m, &Instruments{}) }},
		{"fileless_guard", func(m metric.Meter) error { return registerCanonicalFilelessWipeGuard(m, &Instruments{}) }},
		{"generation_retention_phase", func(m metric.Meter) error { return registerGenerationRetentionPhaseInstruments(m, &Instruments{}) }},
		{"generation_retention_expired", func(m metric.Meter) error {
			return registerGenerationRetentionExpiredReportInstruments(m, &Instruments{})
		}},
		{"search_index_partition_reindex", func(m metric.Meter) error {
			return registerSearchIndexPartitionReindexInstruments(m, &Instruments{})
		}},
		{"graph_id_anchor_census", func(m metric.Meter) error { return registerGraphIDAnchorCensusInstruments(m, &Instruments{}) }},
		{"infra_search_key", func(m metric.Meter) error { return registerInfraSearchKeyInstruments(m, &Instruments{}) }},
		{"language_query_metadata", func(m metric.Meter) error { return registerLanguageQueryMetadataInstruments(m, &Instruments{}) }},
		{"operator_retirement", func(m metric.Meter) error { return registerOperatorRepositoryRetirement(m, &Instruments{}) }},
		{"supply_chain_impact_pass_outcome", func(m metric.Meter) error {
			return registerSupplyChainImpactPassOutcomeInstruments(m, &Instruments{})
		}},
		{"supply_chain_impact_fanout_site", func(m metric.Meter) error {
			return registerSupplyChainImpactFanOutSiteInstruments(m, &Instruments{})
		}},
		{"own_gate_wake", func(m metric.Meter) error { return registerOwnGateWakeInstruments(m, &Instruments{}) }},
		{"maintenance_gate", func(m metric.Meter) error { return registerMaintenanceGateInstruments(m, &Instruments{}) }},
		{"fact_id_owner_conflict", func(m metric.Meter) error { return registerFactIDOwnerConflictInstruments(m, &Instruments{}) }},
		{"reducer_waiting", func(m metric.Meter) error { return registerReducerWaitingInstruments(m, &Instruments{}) }},
		{"producer_activation", func(m metric.Meter) error { return registerProducerActivationInstruments(m, &Instruments{}) }},
		{"reconcile_parse_skip", func(m metric.Meter) error { return registerReconcileParseSkipDecisions(m, &Instruments{}) }},
		{"recovery_delta_active", func(m metric.Meter) error { return registerRecoveryDeltaActiveScopes(m, &Instruments{}) }},
		{"package_manifest_dependency_read", func(m metric.Meter) error { return registerPackageManifestDependencyReadInstruments(m, &Instruments{}) }},
		{"terraform_drift_read", func(m metric.Meter) error { return registerTerraformDriftReadInstruments(m, &Instruments{}) }},
		{"delta_union_code_call_jvm", func(m metric.Meter) error { return registerDeltaUnionCodeCallJVMInstruments(m, &Instruments{}) }},
		{"repo_dependency_replay", func(m metric.Meter) error { return registerRepoDependencyReplayCounters(m, &Instruments{}) }},
		{"repository_retirements", func(m metric.Meter) error { return registerCanonicalRepositoryRetirements(m, &Instruments{}) }},
		{"repository_selection", func(m metric.Meter) error { return registerRepositorySelection(m, &Instruments{}) }},
		{"runtime_declaration_query", func(m metric.Meter) error { return registerRuntimeDeclarationQuery(m, &Instruments{}) }},
		{"search_document_supersede", func(m metric.Meter) error { return registerSearchDocumentGenerationSuperseded(m, &Instruments{}) }},
		{"secret_lines_repair", func(m metric.Meter) error { return registerSecretLinesRepairInstruments(m, &Instruments{}) }},
		{"content_search_index_finalize", func(m metric.Meter) error {
			return registerContentSearchIndexFinalizeInstruments(m, &Instruments{})
		}},
		{"security_alert_query", func(m metric.Meter) error { return registerSecurityAlertQueryInstruments(m, &Instruments{}) }},
		{"security_alert_reconciliation", func(m metric.Meter) error { return registerSecurityAlertReconciliationImpactWait(m, &Instruments{}) }},
		{"service_catalog_readiness", func(m metric.Meter) error { return registerServiceCatalogRuntimeReadiness(m, &Instruments{}) }},
		{"service_catalog_retrigger", func(m metric.Meter) error { return registerServiceCatalogRuntimeRetrigger(m, &Instruments{}) }},
		{"shared_projection_cycle", func(m metric.Meter) error { return registerSharedProjectionCycle(m, &Instruments{}) }},
		{"status_summary_writer", func(m metric.Meter) error { return registerStatusSummaryWriterInstruments(m, &Instruments{}) }},
		{"status_summary_read", func(m metric.Meter) error { return registerStatusSummaryReadInstruments(m, &Instruments{}) }},
		{"query_read_cache", func(m metric.Meter) error { return registerQueryReadCacheInstruments(m, &Instruments{}) }},
		{"metrics_gather_errors", func(m metric.Meter) error {
			_, err := registerMetricsGatherErrors(m)
			return err
		}},
		{"new_instruments", func(m metric.Meter) error { _, err := NewInstruments(m); return err }},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			failed := false
			for failOn := 1; failOn <= 12; failOn++ {
				err := tc.call(flakyTestMeter(failOn))
				if err == nil {
					continue
				}
				failed = true
				if !strings.Contains(err.Error(), "register") {
					t.Fatalf("%s error = %q, want it wrapped as a register failure", tc.name, err)
				}
			}
			if !failed {
				t.Fatalf("%s never failed over 12 failing meters, want at least one register error", tc.name)
			}
		})
	}
}

// stubQueueObserver reports canned queue depths and oldest ages.
type stubQueueObserver struct {
	depths map[string]map[string]int64
	ages   map[string]float64
}

func (s stubQueueObserver) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	return s.depths, nil
}

func (s stubQueueObserver) QueueOldestAge(context.Context) (map[string]float64, error) {
	return s.ages, nil
}

// stubWorkerObserver reports canned active worker counts.
type stubWorkerObserver struct{ counts map[string]int64 }

func (s stubWorkerObserver) ActiveWorkers(context.Context) (map[string]int64, error) {
	return s.counts, nil
}

// TestRegisterObservableGaugesFailLoud proves the composite observable
// registration propagates meter failures with the instrument named.
func TestRegisterObservableGaugesFailLoud(t *testing.T) {
	t.Parallel()

	queueObs := stubQueueObserver{
		depths: map[string]map[string]int64{"projector": {"pending": 2}},
		ages:   map[string]float64{"projector": 1.5},
	}
	workerObs := stubWorkerObserver{counts: map[string]int64{"projector": 3}}
	failed := false
	for failOn := 1; failOn <= 12; failOn++ {
		err := RegisterObservableGauges(&Instruments{}, flakyTestMeter(failOn), queueObs, workerObs)
		if err == nil {
			continue
		}
		failed = true
		if !strings.Contains(err.Error(), "register") {
			t.Fatalf("observable gauges error = %q, want it wrapped as a register failure", err)
		}
	}
	if !failed {
		t.Fatal("observable gauges never failed over 12 failing meters, want at least one register error")
	}
	if err := RegisterObservableGauges(nil, nil, nil, nil); err == nil {
		t.Fatal("nil observable gauges registration succeeded, want an error")
	}
}

// TestObserverGaugeGuardsFailLoud proves the observer-backed gauge
// registrations reject nil instruments/meters and propagate meter
// failures with the instrument named.
func TestObserverGaugeGuardsFailLoud(t *testing.T) {
	t.Parallel()

	meter, _ := gaugeTestMeter()
	calls := []struct {
		name string
		// skipNilGuards marks helpers without entry nil guards. Their only
		// production caller (RegisterObservableGauges) passes non-nil
		// instruments, meters, and type-asserted observers, so nil is
		// unreachable there; the sweep still pins their meter-failure
		// propagation. See the step-4 handoff note.
		skipNilGuards bool
		call          func(inst *Instruments, m metric.Meter) error
	}{
		{"acceptance", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterAcceptanceObservableGauges(inst, m, stubAcceptanceObserver{count: 1})
		}},
		{"aws_claim", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterAWSClaimConcurrencyGauge(inst, m, stubAWSClaimObserver{counts: map[string]int64{"123456789012": 2}})
		}},
		{"edges_by_source_tool", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterEdgesBySourceToolObservableGauge(inst, m, stubEdgesObserver{counts: map[string]int64{"terraform": 1}}, nil)
		}},
		{"files_by_language", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterFilesByLanguageObservableGauge(inst, m, stubFilesLangObserver{counts: map[string]int64{"go": 1}})
		}},
		{"family_queue_depth", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterWorkflowFamilyQueueDepthObservableGauge(inst, m, stubFamilyDepthObserver{})
		}},
		{"graph_orphan", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterGraphOrphanObservableGauge(inst, m, stubOrphanObserver{counts: map[string]int64{"Repository": 1}})
		}},
		{"claim_invariant", true, func(inst *Instruments, m metric.Meter) error {
			return registerProjectorClaimInvariantGauges(inst, m, stubClaimInvariantObserver{})
		}},
		{"marked_write", true, func(inst *Instruments, m metric.Meter) error {
			return registerProjectorMarkedWriteGauges(inst, m, stubMarkedWriteObserver{})
		}},
		{"raw_rows", false, func(inst *Instruments, m metric.Meter) error {
			return RegisterContentPolicyRawRowsObservableGauge(inst, m, stubRawRowsObserver{count: 1})
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !tc.skipNilGuards {
				if err := tc.call(nil, meter); err == nil {
					t.Fatalf("%s with nil instruments succeeded, want an error", tc.name)
				}
				if err := tc.call(&Instruments{}, nil); err == nil {
					t.Fatalf("%s with nil meter succeeded, want an error", tc.name)
				}
			}
			failed := false
			for failOn := 1; failOn <= 4; failOn++ {
				err := tc.call(&Instruments{}, flakyTestMeter(failOn))
				if err == nil {
					continue
				}
				failed = true
				if !strings.Contains(err.Error(), "register") {
					t.Fatalf("%s error = %q, want it wrapped as a register failure", tc.name, err)
				}
			}
			if !failed {
				t.Fatalf("%s never failed over 4 failing meters, want at least one register error", tc.name)
			}
		})
	}
}

// TestAcceptanceAndAWSClaimGaugesReport proves the two observer gauges
// without callback tests report their canned values on collection.
func TestAcceptanceAndAWSClaimGaugesReport(t *testing.T) {
	t.Parallel()

	meter, reader := gaugeTestMeter()
	if err := RegisterAcceptanceObservableGauges(&Instruments{}, meter, stubAcceptanceObserver{count: 9}); err != nil {
		t.Fatalf("acceptance register err = %v, want nil", err)
	}
	awsMeter, awsReader := gaugeTestMeter()
	if err := RegisterAWSClaimConcurrencyGauge(&Instruments{}, awsMeter,
		stubAWSClaimObserver{counts: map[string]int64{"123456789012": 4}}); err != nil {
		t.Fatalf("aws claim register err = %v, want nil", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("acceptance Collect err = %v, want nil", err)
	}
	if got := observableInt64GaugeValue(t, rm, "eshu_dp_shared_acceptance_rows", map[string]string{}); got != 9 {
		t.Fatalf("shared acceptance rows = %d, want 9", got)
	}
	var awsRM metricdata.ResourceMetrics
	if err := awsReader.Collect(context.Background(), &awsRM); err != nil {
		t.Fatalf("aws Collect err = %v, want nil", err)
	}
	if got := observableInt64GaugeValue(t, awsRM, "eshu_dp_aws_claim_concurrency", map[string]string{"account": "123456789012"}); got != 4 {
		t.Fatalf("aws claim concurrency = %d, want 4", got)
	}
}

// --- Consolidated from instruments_retired_auth_test.go (issue #13610). ---
// The auth bootstrap/secret-seal counters and the API shutdown
// histogram retired with the core-api auth lifecycle (Wave 2 seam 1):
// the eshu-api satellite owns its own copies now, so core must not
// register series it never emits. A retained neighbour counter proves
// the collection itself is live.
func TestNewInstrumentsOmitsRetiredAuthSeries(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.WorkflowClaimPlaneRequests == nil {
		t.Fatal("retained claim-plane counter was not registered")
	}
	ctx := context.Background()
	instruments.WorkflowClaimPlaneRequests.Add(ctx, 1, metric.WithAttributes(AttrOperation("HeartbeatClaim"), AttrOutcome("ok")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	seen := map[string]bool{}
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			seen[m.Name] = true
		}
	}
	if !seen["eshu_dp_workflow_claim_plane_requests_total"] {
		t.Fatalf("retained metric not emitted; saw %v", seen)
	}
	for _, retired := range []string{
		"eshu_dp_auth_secret_seal_total",
		"eshu_dp_auth_bootstrap_credential_generated_total",
		"eshu_dp_auth_bootstrap_seed_total",
		"eshu_dp_shutdown_duration_seconds",
	} {
		if seen[retired] {
			t.Fatalf("retired metric %q must not be registered by core", retired)
		}
	}
}
