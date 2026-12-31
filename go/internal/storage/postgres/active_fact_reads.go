// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	pkgowner "github.com/eshu-hq/eshu/go/internal/contract/pkg/owner"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	supplyadvisory "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// cleanStringFilterValues lives in internal/pgshared; root callers keep the
// historical name through this alias until their own lane repoints them.
var cleanStringFilterValues = pgshared.CleanStringFilterValues

// Root-level aliases to exported SQL and tuning constants in facts/active so
// untouched Tier 3/4 files and legacy-exempt live tests keep compiling unchanged.
const (
	suppressionScopeTrimCharactersSQL = factimpact.SuppressionScopeTrimCharactersSQL
	supplyChainImpactPayloadPageSize  = activefacts.SupplyChainImpactPayloadPageSize

	listActivePackageOwnershipFactsFirstQuery  = activefacts.ListActivePackageOwnershipFactsFirstQuery
	listActivePackageOwnershipFactsCursorQuery = activefacts.ListActivePackageOwnershipFactsCursorQuery
	listScopeCodeImportFileFactsFirstPageQuery = activefacts.ListScopeCodeImportFileFactsFirstPageQuery
	listScopeCodeImportFileTailKeysQuery       = activefacts.ListScopeCodeImportFileTailKeysQuery
	hydrateScopeCodeImportFileFactsByIDsQuery  = activefacts.HydrateScopeCodeImportFileFactsByIDsQuery

	listActiveContainerImageCIFactsFilterSQL         = activefacts.ListActiveContainerImageCIFactsFilterSQL
	listActiveContainerImageCIRunRepositoryFilterSQL = activefacts.ListActiveContainerImageCIRunRepositoryFilterSQL
	listActiveContainerImageCIFactsQuery             = activefacts.ListActiveContainerImageCIFactsQuery

	listActiveRepositoryFactsQuery = activefacts.ListActiveRepositoryFactsQuery

	listActiveContainerImageSLSAFactsQuery                  = activefacts.ListActiveContainerImageSLSAFactsQuery
	listScopeContainerImageContentEntityFactsFirstPageQuery = activefacts.ListScopeContainerImageContentEntityFactsFirstPageQuery
	listScopeContainerImageContentEntityTailKeysQuery       = activefacts.ListScopeContainerImageContentEntityTailKeysQuery
	hydrateScopeContainerImageContentEntityFactsByIDsQuery  = activefacts.HydrateScopeContainerImageContentEntityFactsByIDsQuery

	listActiveSBOMAttestationAttachmentFactsQuery = activefacts.ListActiveSBOMAttestationAttachmentFactsQuery

	identityFactFilterSQL                      = activefacts.IdentityFactFilterSQL
	listActiveContainerImageIdentityFactsQuery = activefacts.ListActiveContainerImageIdentityFactsQuery
	probeIdentityEpochQuery                    = activefacts.ProbeIdentityEpochQuery

	listActiveContainerImageIdentityWarningsQuery = activefacts.ListActiveContainerImageIdentityWarningsQuery
	kubernetesCorrelationOCIFactFilterSQL         = activefacts.KubernetesCorrelationOCIFactFilterSQL
)

var (
	listActiveKubernetesCorrelationOCISourceFactsQuery = activefacts.ListActiveKubernetesCorrelationOCISourceFactsQuery
	probeKubernetesCorrelationOCIEpochQuery            = activefacts.ProbeKubernetesCorrelationOCIEpochQuery

	maxSupplyChainImpactActiveEvidenceRowsPerCall = activefacts.DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall
	maxActiveCICDWorkflowImageFacts               = activefacts.DefaultMaxActiveCICDWorkflowImageFacts

	sbomAttestationAttachmentFactKinds      = activefacts.SBOMAttestationAttachmentFactKinds
	sbomAttestationAttachmentCollectorKinds = activefacts.SBOMAttestationAttachmentCollectorKinds

	supplyChainImpactParamValues  = activefacts.SupplyChainImpactParamValues
	supplyChainImpactBranchValues = activefacts.SupplyChainImpactBranchValues
	listActiveStreamingFactRows   = activefacts.ListActiveStreamingFactRows
)

func (s FactStore) env() activefacts.Env {
	return activefacts.Env{
		DB:             s.database,
		Instruments:    s.instruments,
		Logger:         s.logger,
		LSN:            s.lsnReader,
		StaticSnapshot: s.impactStaticSnapshot,
	}
}

// ListActivePackageOwnershipFacts loads active, non-tombstoned package-registry
// identity facts plus reducer-owned ownership and publication correlation facts.
func (s FactStore) ListActivePackageOwnershipFacts(ctx context.Context) ([]facts.Envelope, error) {
	return activefacts.ListActivePackageOwnershipFacts(ctx, s.env())
}

// ListActiveInTreeManifestOwners loads active in-tree package manifest owner
// declarations across indexed repositories.
func (s FactStore) ListActiveInTreeManifestOwners(ctx context.Context) ([]pkgowner.OwnerDeclaration, error) {
	return activefacts.ListActiveInTreeManifestOwners(ctx, s.env())
}

// ListScopeCodeImportFileFacts loads one scope generation's projected file
// facts for code-import repo-edge resolution.
func (s FactStore) ListScopeCodeImportFileFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeCodeImportFileFactsWithPageSize(ctx, scopeID, generationID, listFactsByKindPageSize)
}

func (s FactStore) listScopeCodeImportFileFactsWithPageSize(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	return activefacts.ListScopeCodeImportFileFactsWithPageSize(ctx, s.env(), scopeID, generationID, pageSize)
}

// ListActiveSupplyChainImpactFacts loads active package, SBOM, image, and risk
// evidence for one bounded supply-chain impact reducer intent.
func (s FactStore) ListActiveSupplyChainImpactFacts(
	ctx context.Context,
	filter contractsupply.SupplyChainImpactFactFilter,
) ([]facts.Envelope, bool, error) {
	envelopes, stats, err := s.ListActiveSupplyChainImpactFactsWithStats(ctx, filter)
	return envelopes, stats.SuppressionTruncated, err
}

// ListActiveSupplyChainImpactFactsWithStats is ListActiveSupplyChainImpactFacts
// plus per-branch statement accounting.
func (s FactStore) ListActiveSupplyChainImpactFactsWithStats(
	ctx context.Context,
	filter contractsupply.SupplyChainImpactFactFilter,
) ([]facts.Envelope, contractsupply.SupplyChainImpactActiveEvidenceLoadStats, error) {
	hooks := activefacts.SupplyChainImpactHooks{
		MaxSuppressionRows: maxSupplyChainImpactActiveEvidenceRowsPerCall,
	}
	return activefacts.ListActiveSupplyChainImpactFactsWithStats(ctx, s.env(), filter, hooks)
}

// ListActiveContainerImageCIFacts loads active ci.run and container-image
// ci.artifact facts owned by ownerRepositoryID.
func (s FactStore) ListActiveContainerImageCIFacts(ctx context.Context, ownerRepositoryID string) ([]facts.Envelope, error) {
	return activefacts.ListActiveContainerImageCIFacts(ctx, s.env(), ownerRepositoryID)
}

// ListActiveCICDRunCorrelationFacts loads active reducer-owned container image
// identity rows for the artifact digests or image refs observed in one CI/CD
// run generation.
func (s FactStore) ListActiveCICDRunCorrelationFacts(
	ctx context.Context,
	digests []string,
	imageRefs []string,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveCICDRunCorrelationFacts(ctx, s.env(), digests, imageRefs)
}

// ListActiveCICDWorkflowImageFacts loads active Git workflow-image evidence
// for the requested CI run repository owners.
func (s FactStore) ListActiveCICDWorkflowImageFacts(
	ctx context.Context,
	repositoryIDs []string,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveCICDWorkflowImageFacts(ctx, s.env(), repositoryIDs, maxActiveCICDWorkflowImageFacts)
}

// ListActiveRepositoryFacts loads active, non-tombstoned repository facts
// across Git-owned scopes, coalescing concurrent in-process loads.
func (s FactStore) ListActiveRepositoryFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	res, err := s.fleetShared.doResult(ctx, sharedFleetLoadKeyRepositoryCatalog,
		func(ctx context.Context) (fleetLoadResult, error) {
			rows, payloadBytes, err := activefacts.LoadActiveRepositoryFactsUncached(ctx, s.env())
			return fleetLoadResult{rows: rows, payloadBytes: payloadBytes}, err
		})
	if err != nil {
		return nil, err
	}
	activefacts.RecordRepositoryCatalogLoad(ctx, s.env(), len(res.rows), res.payloadBytes)
	return res.rows, nil
}

// ListActiveContainerImageSLSAFacts loads active attestation.statement,
// attestation.slsa_provenance, and attestation.signature_verification facts
// across SBOM-attestation-owned scopes, coalescing concurrent in-process loads.
func (s FactStore) ListActiveContainerImageSLSAFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	res, err := s.fleetShared.doResult(ctx, sharedFleetLoadKeyContainerImageSLSA,
		func(ctx context.Context) (fleetLoadResult, error) {
			rows, err := activefacts.LoadActiveContainerImageSLSAFactsUncached(ctx, s.env())
			return fleetLoadResult{rows: rows}, err
		})
	if err != nil {
		return nil, err
	}
	return res.rows, nil
}

// ListScopeContainerImageContentEntityFacts loads non-tombstoned git
// content_entity facts for one scope generation that declare container_images
// metadata.
func (s FactStore) ListScopeContainerImageContentEntityFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeContainerImageContentEntityFactsWithPageSize(ctx, scopeID, generationID, listFactsByKindPageSize)
}

func (s FactStore) listScopeContainerImageContentEntityFactsWithPageSize(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	return activefacts.ListScopeContainerImageContentEntityFactsWithPageSize(ctx, s.env(), scopeID, generationID, pageSize)
}

// ListActiveSBOMAttestationAttachmentFacts loads active document, referrer, and
// image identity rows for digest or document keys observed in one
// SBOM/attestation generation.
func (s FactStore) ListActiveSBOMAttestationAttachmentFacts(
	ctx context.Context,
	digests []string,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveSBOMAttestationAttachmentFacts(ctx, s.env(), digests)
}

// ListActiveContainerImageIdentityFacts loads active OCI registry facts and
// active Git/AWS/Azure/GCP image-reference facts for cross-scope identity joins.
func (s *FactStore) ListActiveContainerImageIdentityFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if s.identityCache != nil {
		return s.identityCache.Get(ctx, s)
	}
	return s.loadIdentityFactsUncached(ctx)
}

func (s *FactStore) loadIdentityFactsUncached(ctx context.Context) ([]facts.Envelope, error) {
	return activefacts.LoadIdentityFactsUncached(ctx, s.env(), s.supportsIdentityReadSnapshot())
}

// ListActiveContainerImageIdentityWarnings loads active OCI registry
// incompleteness declarations that can hold identity retirement.
func (s *FactStore) ListActiveContainerImageIdentityWarnings(
	ctx context.Context,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveContainerImageIdentityWarnings(ctx, s.env())
}

// ListActiveKubernetesCorrelationOCISourceFacts loads active OCI tag, manifest,
// and index facts plus the OCI epoch of that set.
func (s *FactStore) ListActiveKubernetesCorrelationOCISourceFacts(
	ctx context.Context,
) ([]facts.Envelope, reducercontract.KubernetesCorrelationReopenEpoch, error) {
	return activefacts.ListActiveKubernetesCorrelationOCISourceFacts(ctx, s.env(), s.supportsIdentityReadSnapshot())
}

// ListActiveSecurityAlertReconciliationFacts loads active owned dependency and
// reducer impact evidence used to compare provider-reported repository alerts.
func (s FactStore) ListActiveSecurityAlertReconciliationFacts(
	ctx context.Context,
	filter alertmatch.SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveSecurityAlertReconciliationFacts(ctx, s.env(), filter)
}

// ListSecurityAlertPartitionFacts loads the security_alert.repository_alert
// facts of one scope generation whose payload repository_id is one of
// repositoryIDs, live and tombstoned, in observed_at, fact_id order (#12962).
func (s FactStore) ListSecurityAlertPartitionFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
	repositoryIDs []string,
) ([]facts.Envelope, error) {
	return activefacts.ListSecurityAlertPartitionFacts(ctx, s.env(), scopeID, generationID, repositoryIDs)
}

// FoldPythonReachabilityFiles delegates Python reachability file paging and
// folding to code/valueflow while preserving FactStore's snapshot and standby
// routing state for supply-chain impact callers (#9860).
func (s FactStore) FoldPythonReachabilityFiles(
	ctx context.Context,
	scopeID string,
	generationID string,
	payloadKey string,
	payloadValues []string,
	fold contractsupply.FileFoldSnapshot,
) (int, int64, error) {
	return valueflow.FoldPythonReachabilityFiles(
		ctx,
		valueflow.PythonReachabilityEnv{
			DB:             s.database,
			LSN:            s.lsnReader,
			StaticSnapshot: s.impactStaticSnapshot,
		},
		scopeID,
		generationID,
		payloadKey,
		payloadValues,
		fold,
	)
}

// ListRunningScannerImageFactsPage reads one bounded page of currently active
// runtime evidence from enabled producers.
func (s FactStore) ListRunningScannerImageFactsPage(
	ctx context.Context,
	afterFactID string,
	limit int,
) ([]facts.Envelope, error) {
	return containerimage.ListRunningScannerImageFactsPage(ctx, s.database, afterFactID, limit)
}

// ProbeContainerIdentityEpoch returns the identity epoch the next
// container_image_identity run would read (#10878).
func (s *FactStore) ProbeContainerIdentityEpoch(
	ctx context.Context,
) (reducercontract.ContainerIdentityReopenEpoch, error) {
	return containerimage.ProbeContainerIdentityEpoch(ctx, s.env())
}

// ProbeIdentityEpoch returns the identity-fact epoch probe used by the cache.
func (s *FactStore) ProbeIdentityEpoch(ctx context.Context) (liveness.Epoch, error) {
	epoch, err := containerimage.ProbeIdentityEpoch(ctx, s.env())
	if err != nil {
		return liveness.Epoch{}, err
	}
	return identityEpochFromActive(epoch), nil
}

// LoadIdentityFactsUncached loads the active identity fact set without the epoch cache.
func (s *FactStore) LoadIdentityFactsUncached(ctx context.Context) ([]facts.Envelope, error) {
	return s.loadIdentityFactsUncached(ctx)
}

// SupportsIdentityReadSnapshot reports whether identity loads can run in a read snapshot.
func (s *FactStore) SupportsIdentityReadSnapshot() bool {
	return s.supportsIdentityReadSnapshot()
}

// LoadIdentityFactsWithEpochSnapshot loads identity facts and the snapshot epoch together.
func (s *FactStore) LoadIdentityFactsWithEpochSnapshot(
	ctx context.Context,
	recordProbeDuration func(time.Duration),
) ([]facts.Envelope, liveness.Epoch, error) {
	loaded, epoch, err := containerimage.LoadIdentityFactsWithEpochSnapshot(ctx, s.env(), recordProbeDuration)
	if err != nil {
		return nil, liveness.Epoch{}, err
	}
	return loaded, identityEpochFromActive(epoch), nil
}

func (s *FactStore) supportsIdentityReadSnapshot() bool {
	if !s.impactStaticSnapshot && s.lsnReader != nil {
		return true
	}
	return databaseSupportsReadOnlyRepeatableRead(s.database)
}

func databaseSupportsReadOnlyRepeatableRead(database db.ExecQueryer) bool {
	if instrumented, ok := database.(*InstrumentedDB); ok {
		if instrumented == nil {
			return false
		}
		return databaseSupportsReadOnlyRepeatableRead(instrumented.Inner)
	}
	_, ok := database.(db.ReadOnlyRepeatableReadBeginner)
	return ok
}

func identityEpochFromActive(epoch activefacts.Epoch) liveness.Epoch {
	return liveness.Epoch{
		Count:             epoch.Count,
		MaxObservedAt:     epoch.MaxObservedAt,
		ActiveFingerprint: epoch.ActiveFingerprint,
	}
}

// ScopeMayHoldWorkloadCandidates implements factload.WorkloadCandidateProbe
// by delegating to serviceevidence.WorkloadCandidateStore.
func (s FactStore) ScopeMayHoldWorkloadCandidates(
	ctx context.Context,
	scopeID string,
	generationID string,
) (bool, error) {
	return serviceevidence.NewWorkloadCandidateStore(s.database).ScopeMayHoldWorkloadCandidates(ctx, scopeID, generationID)
}

// ListScopeWorkloadCandidateFacts loads one scope generation's projected
// workload-candidate facts by delegating to serviceevidence.WorkloadCandidateStore.
func (s FactStore) ListScopeWorkloadCandidateFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return serviceevidence.NewWorkloadCandidateStore(s.database).ListScopeWorkloadCandidateFacts(ctx, scopeID, generationID)
}

// ListScopeOverlayEnvironmentFileFacts loads one scope generation's projected
// overlay-environment file facts by delegating to serviceevidence.WorkloadCandidateStore.
func (s FactStore) ListScopeOverlayEnvironmentFileFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return serviceevidence.NewWorkloadCandidateStore(s.database).ListScopeOverlayEnvironmentFileFacts(ctx, scopeID, generationID)
}

// ListOSPackageAdvisoryFactEnvelopes delegates cross-scope OS-package advisory
// envelope loading to supply/advisory while preserving FactStore's protected
// static snapshot fence for reducer callers.
func (s FactStore) ListOSPackageAdvisoryFactEnvelopes(
	ctx context.Context,
	ecosystems []string,
	packageIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	return supplyadvisory.NewStore(s.database).
		WithImpactStaticSnapshot(s.impactStaticSnapshot).
		ListOSPackageAdvisoryFactEnvelopes(ctx, ecosystems, packageIDs, limit)
}

// ListActiveSSMHostApplicationFacts delegates active SSM host application
// envelope loading to supply/advisory for reducer callers.
func (s FactStore) ListActiveSSMHostApplicationFacts(
	ctx context.Context,
	filter ssmhostfacts.PackageFilter,
) ([]facts.Envelope, bool, error) {
	return supplyadvisory.NewStore(s.database).ListActiveSSMHostApplicationFacts(ctx, filter)
}

// ListScopedSupplyChainImpactFindingPackages loads the finding-row package
// and advisory seeds of one (scope, generation) for stamped CVEs through
// supply/evidence.
func (s FactStore) ListScopedSupplyChainImpactFindingPackages(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) ([]contractsupply.ScopedFindingPackage, error) {
	return supplyevidence.ListScopedSupplyChainImpactFindingPackages(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// HasOutOfStampActiveSupplyChainImpactRows reports whether one (scope,
// generation) holds an active finding row outside a stamped CVE set
// through supply/evidence.
func (s FactStore) HasOutOfStampActiveSupplyChainImpactRows(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) (bool, error) {
	return supplyevidence.HasOutOfStampActiveSupplyChainImpactRows(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// HasLinkedOutOfStampActiveSupplyChainImpactRows reports whether one
// (scope, generation) holds an active linked finding row outside a stamped
// CVE set through supply/evidence.
func (s FactStore) HasLinkedOutOfStampActiveSupplyChainImpactRows(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) (bool, error) {
	return supplyevidence.HasLinkedOutOfStampActiveSupplyChainImpactRows(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// ListFactsByKindForScopeGenerations loads one fact kind for many scope
// generations in one statement, returning rows grouped by pair in the order
// pairs were given, each group in the stable (observed_at, fact_id) order
// ListFactsByKind returns.
func (s FactStore) ListFactsByKindForScopeGenerations(
	ctx context.Context,
	pairs []factload.ScopeGenerationPair,
	factKind string,
) ([]facts.Envelope, error) {
	return liveness.ListFactsByKindForScopeGenerations(ctx, s.database, s.impactStaticSnapshot, pairs, factKind)
}

var _ factload.ScopeGenerationFactKindLoader[facts.Envelope] = FactStore{}
