// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"

// Compatibility aliases for the supply evidence subpackage. Existing
// callers keep using the root package surface until a later repoint
// moves them to the subpackage import directly.

var classifyGoEvidenceLockTimeout = evidence.ClassifyGoEvidenceLockTimeout

var supplyChainImpactKeyPresenceFillExpr = evidence.SupplyChainImpactKeyPresenceFillExpr

// NewAdvisoryGroupProjectionEnqueuer aliases the leaf declaration of the same name.
var NewAdvisoryGroupProjectionEnqueuer = evidence.NewAdvisoryGroupProjectionEnqueuer

// FindInFlightNonMarkerScopesQuery aliases the leaf declaration of the same name.
var FindInFlightNonMarkerScopesQuery = evidence.FindInFlightNonMarkerScopesQuery

// AdvisoryGroupProjectionEnqueuer aliases evidence.AdvisoryGroupProjectionEnqueuer.
type AdvisoryGroupProjectionEnqueuer = evidence.AdvisoryGroupProjectionEnqueuer

// AuthorizedSupplyChainImpactEvidenceLoader aliases evidence.AuthorizedSupplyChainImpactEvidenceLoader.
type AuthorizedSupplyChainImpactEvidenceLoader = evidence.AuthorizedSupplyChainImpactEvidenceLoader

// StableKeyFillLimits aliases evidence.StableKeyFillLimits.
type StableKeyFillLimits = evidence.StableKeyFillLimits

// StableKeyFillPauseState aliases evidence.StableKeyFillPauseState.
type StableKeyFillPauseState = evidence.StableKeyFillPauseState

// StableKeyFillProbe aliases evidence.StableKeyFillProbe.
type StableKeyFillProbe = evidence.StableKeyFillProbe

// SupplyChainImpactFactWriteStopWatch aliases evidence.SupplyChainImpactFactWriteStopWatch.
type SupplyChainImpactFactWriteStopWatch = evidence.SupplyChainImpactFactWriteStopWatch

// SupplyChainImpactFactWriteStoppedError aliases evidence.SupplyChainImpactFactWriteStoppedError.
type SupplyChainImpactFactWriteStoppedError = evidence.SupplyChainImpactFactWriteStoppedError

// SupplyChainImpactOwnerScopeFill aliases evidence.SupplyChainImpactOwnerScopeFill.
type SupplyChainImpactOwnerScopeFill = evidence.SupplyChainImpactOwnerScopeFill

// SupplyChainImpactOwnerScopeFillReport aliases evidence.SupplyChainImpactOwnerScopeFillReport.
type SupplyChainImpactOwnerScopeFillReport = evidence.SupplyChainImpactOwnerScopeFillReport

// AdvisoryGroupsSyntheticGenesis aliases the leaf declaration of the same name.
const AdvisoryGroupsSyntheticGenesis = evidence.AdvisoryGroupsSyntheticGenesis

// AdvisoryGroupsSyntheticScope aliases the leaf declaration of the same name.
const AdvisoryGroupsSyntheticScope = evidence.AdvisoryGroupsSyntheticScope

// FindPackageHolderCandidatesQuery aliases the leaf declaration of the same name.
const FindPackageHolderCandidatesQuery = evidence.FindPackageHolderCandidatesQuery

// FindSBOMProductHolderCandidatesQuery aliases the leaf declaration of the same name.
const FindSBOMProductHolderCandidatesQuery = evidence.FindSBOMProductHolderCandidatesQuery

// SBOMComponentCPEProductKeyExpr aliases the leaf declaration of the same name.
const SBOMComponentCPEProductKeyExpr = evidence.SBOMComponentCPEProductKeyExpr

// SupplyChainImpactFactWriteStoppedFailureClass aliases the leaf declaration of the same name.
const SupplyChainImpactFactWriteStoppedFailureClass = evidence.SupplyChainImpactFactWriteStoppedFailureClass

// SupplyChainImpactStableKeyFillContractVersion aliases the leaf declaration of the same name.
const SupplyChainImpactStableKeyFillContractVersion = evidence.SupplyChainImpactStableKeyFillContractVersion

// SupplyChainImpactStableKeyFillMarker aliases the leaf declaration of the same name.
const SupplyChainImpactStableKeyFillMarker = evidence.SupplyChainImpactStableKeyFillMarker

// SupplyChainImpactOwnerScopeFillV2Marker aliases the leaf declaration of the same name.
const SupplyChainImpactOwnerScopeFillV2Marker = evidence.SupplyChainImpactOwnerScopeFillV2Marker

const advisoryGroupProjectionCause = evidence.AdvisoryGroupProjectionCause

var authorizedImpactAllowedKinds = evidence.AuthorizedImpactAllowedKinds

var authorizedImpactExpectedKinds = evidence.AuthorizedImpactExpectedKinds

var cloneAuthorizedImpactEnvelopes = evidence.CloneAuthorizedImpactEnvelopes

var scanAuthorizedImpactAdvisoryFact = evidence.ScanAuthorizedImpactAdvisoryFact

var classifySupplyChainImpactFactWriteStopped = evidence.ClassifySupplyChainImpactFactWriteStopped

const supplyChainImpactFactWriteRejectConstraint = evidence.SupplyChainImpactFactWriteRejectConstraint

const manifestGenerationDependencyQuery = evidence.ManifestGenerationDependencyQuery

const manifestGenerationRepoIDsQuery = evidence.ManifestGenerationRepoIDsQuery

const manifestGenerationRepositoryQuery = evidence.ManifestGenerationRepositoryQuery

const manifestGenerationTombstoneQuery = evidence.ManifestGenerationTombstoneQuery

// SupplyChainImpactKeyPresenceFillMarker aliases the leaf declaration of the same name.
const SupplyChainImpactKeyPresenceFillMarker = evidence.SupplyChainImpactKeyPresenceFillMarker

// SupplyChainImpactKeyPresenceFillContractVersion aliases the leaf declaration of the same name.
const SupplyChainImpactKeyPresenceFillContractVersion = evidence.SupplyChainImpactKeyPresenceFillContractVersion

var findAlertHolderCandidatesQuery = evidence.FindAlertHolderCandidatesQuery

// FindRepositoryFindingHolders aliases the leaf declaration of the same name.
var FindRepositoryFindingHolders = evidence.FindRepositoryFindingHolders

// CloneAuthorizedImpactEnvelopes aliases the leaf declaration of the same name.
var CloneAuthorizedImpactEnvelopes = evidence.CloneAuthorizedImpactEnvelopes

// AuthorizedImpactExpectedKinds aliases the leaf declaration of the same name.
var AuthorizedImpactExpectedKinds = evidence.AuthorizedImpactExpectedKinds

// AuthorizedImpactAllowedKinds aliases the leaf declaration of the same name.
var AuthorizedImpactAllowedKinds = evidence.AuthorizedImpactAllowedKinds

// HasOutOfStampActiveSupplyChainImpactRows aliases the leaf declaration of the same name.
var HasOutOfStampActiveSupplyChainImpactRows = evidence.HasOutOfStampActiveSupplyChainImpactRows

// HasLinkedOutOfStampActiveSupplyChainImpactRows aliases the leaf declaration of the same name.
var HasLinkedOutOfStampActiveSupplyChainImpactRows = evidence.HasLinkedOutOfStampActiveSupplyChainImpactRows

// SupplyChainImpactActiveDeadLetters aliases the leaf declaration of the same name.
var SupplyChainImpactActiveDeadLetters = evidence.SupplyChainImpactActiveDeadLetters

// ReadManifestDependencyGeneration aliases the leaf declaration of the same name.
var ReadManifestDependencyGeneration = evidence.ReadManifestDependencyGeneration

// RecordManifestTriggerCompleted aliases the leaf declaration of the same name.
var RecordManifestTriggerCompleted = evidence.RecordManifestTriggerCompleted

// FindInFlightNonMarkerScopes aliases the leaf declaration of the same name.
var FindInFlightNonMarkerScopes = evidence.FindInFlightNonMarkerScopes

// ListScopedSupplyChainImpactFindingPackages aliases the leaf declaration of the same name.
var ListScopedSupplyChainImpactFindingPackages = evidence.ListScopedSupplyChainImpactFindingPackages

// ScanAuthorizedImpactAdvisoryFact aliases the leaf declaration of the same name.
var ScanAuthorizedImpactAdvisoryFact = evidence.ScanAuthorizedImpactAdvisoryFact

// FindPackageHolderCandidates aliases the leaf declaration of the same name.
var FindPackageHolderCandidates = evidence.FindPackageHolderCandidates

// FindSBOMProductHolderCandidates aliases the leaf declaration of the same name.
var FindSBOMProductHolderCandidates = evidence.FindSBOMProductHolderCandidates

// SupplyChainImpactKeyPresenceFillExpr aliases the leaf declaration of the same name.
var SupplyChainImpactKeyPresenceFillExpr = evidence.SupplyChainImpactKeyPresenceFillExpr

// SupplyChainImpactOwnerScopeReady aliases the leaf declaration of the same name.
var SupplyChainImpactOwnerScopeReady = evidence.SupplyChainImpactOwnerScopeReady

// SupplyChainImpactOwnerScopeV2Ready aliases the leaf declaration of the same name.
var SupplyChainImpactOwnerScopeV2Ready = evidence.SupplyChainImpactOwnerScopeV2Ready

// ClassifySupplyChainImpactFactWriteStopped aliases the leaf declaration of the same name.
var ClassifySupplyChainImpactFactWriteStopped = evidence.ClassifySupplyChainImpactFactWriteStopped

// ClassifyFactWriteStopped aliases the leaf declaration of the same name.
var ClassifyFactWriteStopped = evidence.ClassifyFactWriteStopped

// ClassifyGoEvidenceLockTimeout aliases the leaf declaration of the same name.
var ClassifyGoEvidenceLockTimeout = evidence.ClassifyGoEvidenceLockTimeout
