// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"reflect"
	"testing"
)

var (
	_ = LoadArgoCDGeneratorConfigFacts
	_ = MergeRelationshipFacts
	_ = UpsertArgoCDManifestScopeIndex
	_ = WithArgoCDScopeIndexInstruments
	_ = NewArgoCDManifestScopeObserver
	_ = VerifyArgoCDManifestScopeIndexParity
	_ = BackfillArgoCDManifestScopeIndex
	_ = AWSDriftARNFingerprintSQL
	_ = ScanAWSDriftReopenCandidates
	_ = IntAttr
	_ = FloatAttr
	_ = StringAttr
	_ = ReopenBlockAttrs
	_ = BoolAttr
	_ = StartBlock
	_ = WithBackfillApplicationName
	_ = WithExcludedPartitions
	_ = StreamAnchorScopedRelationshipFactsByPartition
	_ = StreamAnchorScopedRelationshipFactsByPartitionPaged
	_ = LoadRepositoryCatalog
	_ = RepositoryCatalogEntryFromMap
	_ = BuildDeferredScopedFactQueryParams
	_ = DeferredRepoIDReferenceKeys
	_ = BuildDeferredRepoIDRegex
	_ = ReconcileDeployableUnitCorrelationGaps
	_ = ExcludePartitionsWithNewEvidence
	_ = ValidateGenerationInput
	_ = LoadActiveRepositoryGenerations
	_ = LoadAllActiveRepositoryGenerations
	_ = LoadActiveGenerationForScope
	_ = LoadActiveGenerationStateForScope
	_ = GenerationNeedsDuplicateCheck
	_ = DecideUnchangedGeneration
	_ = RefuseDestructiveSuccessor
	_ = DeferredBackfillPartitionMemoSchemaSQL
	_ = NewDeferredBackfillPartitionMemoStore
	_ = DeferredCatalogFingerprint
	_ = LoadArgoCDBearingPartitions
	_ = ApplyDeferredPartitionMemoGate
	_ = BackfillRelationshipEvidenceForNewRepositories
	_ = DiscoverNewRepositoryEvidence
	_ = BackfillScopedCatalog
	_ = RepositoryScopedCatalog
	_ = DeferredBackfillWorkerCount
	_ = RecordTerraformRemoteStateResolution
	_ = TerraformRemoteStateRetractionFor
	_ = TerraformModuleSourceRetractionForSnapshot
	_ = TerraformModuleSourceRetractionForTargeted
	_ = ResolvedInputRowsSQL
	_ = ResolvedInputDigestSQL
	_ = ResolvedInputFingerprintSQL
	_ = ListCorpusReopenCandidatesQuery
	_ = RecordCorpusReopenFingerprintQuery
	_ = InvalidateCorpusReopenFingerprintsForReposQuery
	_ = ScanDeployableUnitReopenCandidates
	_ = ScanDeployableUnitAdmittedAnchorRepos
	_ = ScanFactEnvelope
	_ = ScanFactEnvelopeWithPayloadSize
	_ = ScanTypedFileEnvelope
	_ = ScanTypedFileEnvelopeWithPayloadSize
	_ = LoadAnchorScopedRelationshipFacts
	_ = LoadAnchorScopedRelationshipFactsBudget
	_ = LoadAnchorScopedRelationshipFactsBudgetPaged
	_ = LoadActiveScopeGenerationPartitions
	_ = NewStore
	_ = DecideSuccessor
	_ = DecideDeltaFileUnion
	_ = DecideNonCarriedLoaderFailure
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "MaintenanceGate", want: reflect.TypeOf((*MaintenanceGate)(nil)).Elem()},
		{name: "ArgoCDManifestScopeIndexEntry", want: reflect.TypeOf((*ArgoCDManifestScopeIndexEntry)(nil)).Elem()},
		{name: "ArgoCDManifestScopeObserver", want: reflect.TypeOf((*ArgoCDManifestScopeObserver)(nil)).Elem()},
		{name: "ArgoCDManifestScopeParityDrift", want: reflect.TypeOf((*ArgoCDManifestScopeParityDrift)(nil)).Elem()},
		{name: "ArgoCDManifestScopeIndexMaintenanceReport", want: reflect.TypeOf((*ArgoCDManifestScopeIndexMaintenanceReport)(nil)).Elem()},
		{name: "ArgoCDManifestScopeIndexMaintainer", want: reflect.TypeOf((*ArgoCDManifestScopeIndexMaintainer)(nil)).Elem()},
		{name: "BlockAttr", want: reflect.TypeOf((*BlockAttr)(nil)).Elem()},
		{name: "BlockSpan", want: reflect.TypeOf((*BlockSpan)(nil)).Elem()},
		{name: "PageConn", want: reflect.TypeOf((*PageConn)(nil)).Elem()},
		{name: "PageConnProvider", want: reflect.TypeOf((*PageConnProvider)(nil)).Elem()},
		{name: "PartitionStreamOption", want: reflect.TypeOf((*PartitionStreamOption)(nil)).Elem()},
		{name: "DeferredScopedFactQueryParams", want: reflect.TypeOf((*DeferredScopedFactQueryParams)(nil)).Elem()},
		{name: "RepositoryGenerationIdentity", want: reflect.TypeOf((*RepositoryGenerationIdentity)(nil)).Elem()},
		{name: "UnchangedGenerationAction", want: reflect.TypeOf((*UnchangedGenerationAction)(nil)).Elem()},
		{name: "UnchangedGenerationCandidate", want: reflect.TypeOf((*UnchangedGenerationCandidate)(nil)).Elem()},
		{name: "PhaseTwoDegraded", want: reflect.TypeOf((*PhaseTwoDegraded)(nil)).Elem()},
		{name: "RepositoryGenerationLoader", want: reflect.TypeOf((*RepositoryGenerationLoader)(nil)).Elem()},
		{name: "TerraformRemoteStateLoader", want: reflect.TypeOf((*TerraformRemoteStateLoader)(nil)).Elem()},
		{name: "TerraformRemoteStateRetraction", want: reflect.TypeOf((*TerraformRemoteStateRetraction)(nil)).Elem()},
		{name: "TerraformModuleSourceRetraction", want: reflect.TypeOf((*TerraformModuleSourceRetraction)(nil)).Elem()},
		{name: "RelationshipFactLoadBudget", want: reflect.TypeOf((*RelationshipFactLoadBudget)(nil)).Elem()},
		{name: "RelationshipFactLoadStats", want: reflect.TypeOf((*RelationshipFactLoadStats)(nil)).Elem()},
		{name: "PartitionLoadPark", want: reflect.TypeOf((*PartitionLoadPark)(nil)).Elem()},
		{name: "ScopeGenerationPartition", want: reflect.TypeOf((*ScopeGenerationPartition)(nil)).Elem()},
		{name: "EvidenceStore", want: reflect.TypeOf((*EvidenceStore)(nil)).Elem()},
		{name: "PhaseStore", want: reflect.TypeOf((*PhaseStore)(nil)).Elem()},
		{name: "PostCommitHook", want: reflect.TypeOf((*PostCommitHook)(nil)).Elem()},
		{name: "CatalogLoader", want: reflect.TypeOf((*CatalogLoader)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "SuccessorGuardInput", want: reflect.TypeOf((*SuccessorGuardInput)(nil)).Elem()},
		{name: "SuccessorGuardDecision", want: reflect.TypeOf((*SuccessorGuardDecision)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ListArgoCDGeneratorConfigFactRecordsQuery,
		ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		LookupArgoCDGeneratorConfigScopeIndexCountsQuery,
		LookupArgoCDManifestScopeIndexQuery,
		UpsertArgoCDManifestScopeIndexQuery,
		UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery,
		ListArgoCDBearingPartitionsParityOracleQuery,
		MaxArgoCDGeneratorConfigPaths,
		DefaultArgoCDScopeIndexParityClientHeadroom,
		CountActiveUnindexedArgoCDPartitionsQuery,
		ListArgoCDManifestScopeIndexParitySampleQuery,
		DefaultArgoCDScopeIndexBackfillBatchLimit,
		DefaultArgoCDScopeIndexBackfillTimeout,
		DefaultArgoCDScopeIndexParitySampleLimit,
		DefaultArgoCDScopeIndexParityTimeout,
		BackfillArgoCDManifestScopeIndexBatchQuery,
		RecordAWSDriftReopenFingerprintQuery,
		LoadAWSDriftRecordedSnapshotQuery,
		BlockCatalogLoad,
		BlockParamsBuild,
		BlockPartitionList,
		BlockMemoGate,
		BlockFactLoad,
		BlockDiscover,
		BlockWriteBatches,
		BlockFanIn,
		BlockReopen,
		BackfillApplicationNamePerCommit,
		BackfillApplicationNameDeferred,
		BackfillApplicationNameTargeted,
		DeferredRelationshipKeyFallbackProbeSQL,
		DeferredScopedLatestGenerationCTE,
		ListDeferredScopedRelationshipFactRecordsQuery,
		DeferredRelationshipFamilyPathSQL,
		DeferredRelationshipFamilySaltGitfsContentMarkerSQL,
		DeferredRelationshipFamilyFluxGitRepositoryMarkerSQL,
		DeferredRelationshipFamilySidecarPredicateSQL,
		DeferredRelationshipFamilySidecarMarkerArmSQL,
		DeferredRelationshipFamilyCandidatePredicateSQL,
		DeferredRelationshipFamilyPayloadFactsFilterSQL,
		DeployableUnitGapScanLimit,
		DeferredMaintenanceRepoBatchSize,
		LatestGenerationCTE,
		ActiveRepositoryGenerationsQuery,
		ActiveScopeGenerationQuery,
		ActiveScopeGenerationStateQuery,
		UnchangedActionStore,
		UnchangedActionSkip,
		UnchangedActionReprojectActive,
		LookupDeferredBackfillPartitionMemosQuery,
		ListArgoCDBearingPartitionsQuery,
		RetractionKindRemoteStateEvidenceDeleted,
		RetractionKindRemoteStateSkippedStale,
		RecordDeployableUnitReopenFingerprintQuery,
		InvalidateDeployableUnitReopenFingerprintsForRepoQuery,
		InvalidateDeployableUnitReopenFingerprintsForReposQuery,
		ListAllDeployableUnitAdmittedAnchorReposQuery,
		ScopeReplayFloorCTE,
		ScopeReplayFloorJoins,
		ScopeReplayFloorStage,
		ScopeReplayFloorBound,
		ListSucceededReducerWorkItemsByDomainQuery,
		ListSucceededDeploymentMappingWorkItemsQuery,
		ListSucceededCodeImportRepoEdgeWorkItemsQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery,
		ListKeyedCatalogAnchorRelationshipFactRecordsQuery,
		ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery,
		ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery,
		FactLoadBudgetExceededReason,
		ListKeyedUnconditionalMarkerCandidateKeysQuery,
		ListKeyedCatalogAnchorCandidateKeysQuery,
		HydratePartitionRelationshipFactRecordsQuery,
		ExcludedNonRelationshipScopeKindsSQL,
		OpenRepositoryRetirementsCountQuery,
		ActiveScopeGenerationPartitionsQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
		AWSDriftSnapshotRowsSQL,
		ListAWSDriftReopenCandidatesQuery,
		ListUnchangedPartitionsNeedingPublicationQuery,
		ErrTerraformRemoteStateLoaderRequired,
		ListCorpusReopenCandidatesQueries,
		ListDeployableUnitReopenCandidatesQuery,
		ErrRelationshipFactLoadBudgetExceeded,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
