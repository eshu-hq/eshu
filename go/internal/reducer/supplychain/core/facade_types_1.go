// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scevidence "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfanout "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	scwinners "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// AdvisoryAuthorityDependency aliases the extracted finding.AdvisoryAuthorityDependency type for compatibility.
type AdvisoryAuthorityDependency = scfinding.AdvisoryAuthorityDependency

// AdvisoryProvenanceObservation aliases the extracted advisory.AdvisoryProvenanceObservation type for compatibility.
type AdvisoryProvenanceObservation = scadvisory.AdvisoryProvenanceObservation

// AdvisoryRetraction aliases the extracted finding.AdvisoryRetraction type for compatibility.
type AdvisoryRetraction = scfinding.AdvisoryRetraction

// AdvisoryRetractionSource aliases the extracted finding.AdvisoryRetractionSource type for compatibility.
type AdvisoryRetractionSource = scfinding.AdvisoryRetractionSource

// AdvisorySourceObservation aliases the extracted finding.AdvisorySourceObservation type for compatibility.
type AdvisorySourceObservation = scfinding.AdvisorySourceObservation

// AlternateSeverity aliases the extracted finding.AlternateSeverity type for compatibility.
type AlternateSeverity = scfinding.AlternateSeverity

// AssetCPEKey aliases the extracted evaluate.AssetCPEKey type for compatibility.
type AssetCPEKey = scevaluate.AssetCPEKey

// AssetDependencyKey aliases the extracted evidence.AssetDependencyKey type for compatibility.
type AssetDependencyKey = scevidence.AssetDependencyKey

// AssetDirtyTrigger aliases the extracted evidence.AssetDirtyTrigger type for compatibility.
type AssetDirtyTrigger = scevidence.AssetDirtyTrigger

// AssetDirtyTriggerRow aliases the extracted evidence.AssetDirtyTriggerRow type for compatibility.
type AssetDirtyTriggerRow = scevidence.AssetDirtyTriggerRow

// AuthorizedScanImpactEvidence aliases the extracted evaluate.AuthorizedScanImpactEvidence type for compatibility.
type AuthorizedScanImpactEvidence = scevaluate.AuthorizedScanImpactEvidence

// AuthorizedSupplyChainImpactLoad aliases the extracted evidence.AuthorizedSupplyChainImpactLoad type for compatibility.
type AuthorizedSupplyChainImpactLoad = scevidence.AuthorizedSupplyChainImpactLoad

// CatalogAssetInvalidationResult aliases the extracted evidence.CatalogAssetInvalidationResult type for compatibility.
type CatalogAssetInvalidationResult = scevidence.CatalogAssetInvalidationResult

// DetectionProfile aliases the extracted finding.DetectionProfile type for compatibility.
type DetectionProfile = scfinding.DetectionProfile

// EnrichmentCarryVerdict aliases the extracted winners.EnrichmentCarryVerdict type for compatibility.
type EnrichmentCarryVerdict = scwinners.EnrichmentCarryVerdict

// EnrichmentLatencyBucketStats aliases the extracted winners.EnrichmentLatencyBucketStats type for compatibility.
type EnrichmentLatencyBucketStats = scwinners.EnrichmentLatencyBucketStats

// EnrichmentLatencyBucketVerdict aliases the extracted winners.EnrichmentLatencyBucketVerdict type for compatibility.
type EnrichmentLatencyBucketVerdict = scwinners.EnrichmentLatencyBucketVerdict

// EnrichmentLatencyBudget aliases the extracted winners.EnrichmentLatencyBudget type for compatibility.
type EnrichmentLatencyBudget = scwinners.EnrichmentLatencyBudget

// EnrichmentLatencyTier aliases the extracted winners.EnrichmentLatencyTier type for compatibility.
type EnrichmentLatencyTier = scwinners.EnrichmentLatencyTier

// FanOutOrigin aliases the extracted fanout.FanOutOrigin type for compatibility.
type FanOutOrigin = scfanout.FanOutOrigin

// FanOutOutcome aliases the extracted fanout.FanOutOutcome type for compatibility.
type FanOutOutcome = scfanout.FanOutOutcome

// FanOutOwedRecorder aliases the extracted writer.FanOutOwedRecorder type for compatibility.
type FanOutOwedRecorder = scwriter.FanOutOwedRecorder

// FanOutReopen aliases the extracted fanout.FanOutReopen type for compatibility.
type FanOutReopen = scfanout.FanOutReopen

// FanOutState aliases the extracted fanout.FanOutState type for compatibility.
type FanOutState = scfanout.FanOutState

// FileReachabilityFold aliases the extracted reach.FileReachabilityFold type for compatibility.
type FileReachabilityFold = screach.FileReachabilityFold

// FirstSeenStamp aliases the extracted writer.FirstSeenStamp type for compatibility.
type FirstSeenStamp = scwriter.FirstSeenStamp

// FixedVersionBranch aliases the extracted finding.FixedVersionBranch type for compatibility.
type FixedVersionBranch = scfinding.FixedVersionBranch

// GoEvidenceGeneration aliases the extracted writer.GoEvidenceGeneration type for compatibility.
type GoEvidenceGeneration = scwriter.GoEvidenceGeneration

// GoReachabilityEvidence aliases the extracted evidence.GoReachabilityEvidence type for compatibility.
type GoReachabilityEvidence = scevidence.GoReachabilityEvidence

// GoReachabilityFactFilter aliases the extracted evidence.GoReachabilityFactFilter type for compatibility.
type GoReachabilityFactFilter = scevidence.GoReachabilityFactFilter

// GoVulnerabilityCallFrame aliases the extracted reach.GoVulnerabilityCallFrame type for compatibility.
type GoVulnerabilityCallFrame = screach.GoVulnerabilityCallFrame

// GoVulnerabilityFinding aliases the extracted reach.GoVulnerabilityFinding type for compatibility.
type GoVulnerabilityFinding = screach.GoVulnerabilityFinding

// GoVulnerabilityReachability aliases the extracted reach.GoVulnerabilityReachability type for compatibility.
type GoVulnerabilityReachability = screach.GoVulnerabilityReachability

// HolderKeyRange aliases the extracted fanout.HolderKeyRange type for compatibility.
type HolderKeyRange = scfanout.HolderKeyRange

// HolderKeyRangeRead aliases the extracted fanout.HolderKeyRangeRead type for compatibility.
type HolderKeyRangeRead = scfanout.HolderKeyRangeRead

// HolderKeyRangeReader aliases the extracted fanout.HolderKeyRangeReader type for compatibility.
type HolderKeyRangeReader = scfanout.HolderKeyRangeReader

// HolderMassEstimator aliases the extracted fanout.HolderMassEstimator type for compatibility.
type HolderMassEstimator = scfanout.HolderMassEstimator

// HolderReadStatement aliases the extracted fanout.HolderReadStatement type for compatibility.
type HolderReadStatement = scfanout.HolderReadStatement

// HolderRoutingMassEstimator aliases the extracted fanout.HolderRoutingMassEstimator type for compatibility.
type HolderRoutingMassEstimator = scfanout.HolderRoutingMassEstimator

// InFlightClaim aliases the extracted fanout.InFlightClaim type for compatibility.
type InFlightClaim = scfanout.InFlightClaim

// InFlightClaimReader aliases the extracted fanout.InFlightClaimReader type for compatibility.
type InFlightClaimReader = scfanout.InFlightClaimReader

// JVMReachabilityFactFilter aliases the extracted reach.JVMReachabilityFactFilter type for compatibility.
type JVMReachabilityFactFilter = screach.JVMReachabilityFactFilter

// ManifestDependencyGeneration aliases the extracted fanout.ManifestDependencyGeneration type for compatibility.
type ManifestDependencyGeneration = scfanout.ManifestDependencyGeneration

// ManifestDependencyGenerationReader aliases the extracted fanout.ManifestDependencyGenerationReader type for compatibility.
type ManifestDependencyGenerationReader = scfanout.ManifestDependencyGenerationReader

// ManifestDependencyView aliases the extracted fanout.ManifestDependencyView type for compatibility.
type ManifestDependencyView = scfanout.ManifestDependencyView

// ManifestGenerationActivation aliases the extracted fanout.ManifestGenerationActivation type for compatibility.
type ManifestGenerationActivation = scfanout.ManifestGenerationActivation

// PackageHolderCandidate aliases the extracted fanout.PackageHolderCandidate type for compatibility.
type PackageHolderCandidate = scfanout.PackageHolderCandidate

// PackageHolderQuery aliases the extracted fanout.PackageHolderQuery type for compatibility.
type PackageHolderQuery = scfanout.PackageHolderQuery

// PostgresSupplyChainImpactWriter aliases the extracted writer.PostgresSupplyChainImpactWriter type for compatibility.
type PostgresSupplyChainImpactWriter = scwriter.PostgresSupplyChainImpactWriter

// ProtectedScanImpactAdvisoryEvidence aliases the extracted writer.ProtectedScanImpactAdvisoryEvidence type for compatibility.
type ProtectedScanImpactAdvisoryEvidence = scwriter.ProtectedScanImpactAdvisoryEvidence

// ProtectedScanImpactAuthorizer aliases the extracted writer.ProtectedScanImpactAuthorizer type for compatibility.
type ProtectedScanImpactAuthorizer = scwriter.ProtectedScanImpactAuthorizer

// ProtectedScanImpactEvidenceAssociation aliases the extracted writer.ProtectedScanImpactEvidenceAssociation type for compatibility.
type ProtectedScanImpactEvidenceAssociation = scwriter.ProtectedScanImpactEvidenceAssociation

// ProtectedScanImpactFindingPayload aliases the extracted writer.ProtectedScanImpactFindingPayload type for compatibility.
type ProtectedScanImpactFindingPayload = scwriter.ProtectedScanImpactFindingPayload

// ProtectedScanImpactPublicationSet aliases the extracted writer.ProtectedScanImpactPublicationSet type for compatibility.
type ProtectedScanImpactPublicationSet = scwriter.ProtectedScanImpactPublicationSet

// ProtectedScanImpactPublisher aliases the extracted writer.ProtectedScanImpactPublisher type for compatibility.
type ProtectedScanImpactPublisher = scwriter.ProtectedScanImpactPublisher

// ProtectedScanImpactTargetPublication aliases the extracted writer.ProtectedScanImpactTargetPublication type for compatibility.
type ProtectedScanImpactTargetPublication = scwriter.ProtectedScanImpactTargetPublication

// ProtectedStaticImpactFinding aliases the extracted writer.ProtectedStaticImpactFinding type for compatibility.
type ProtectedStaticImpactFinding = scwriter.ProtectedStaticImpactFinding

// ProtectedStaticImpactPublicAdvisoryEvidence aliases the extracted writer.ProtectedStaticImpactPublicAdvisoryEvidence type for compatibility.
type ProtectedStaticImpactPublicAdvisoryEvidence = scwriter.ProtectedStaticImpactPublicAdvisoryEvidence

// PublishCohortVerdict aliases the extracted writer.PublishCohortVerdict type for compatibility.
type PublishCohortVerdict = scwriter.PublishCohortVerdict

// PublishLatencyBudget aliases the extracted writer.PublishLatencyBudget type for compatibility.
type PublishLatencyBudget = scwriter.PublishLatencyBudget

// PublishLatencyCohortVerdict aliases the extracted writer.PublishLatencyCohortVerdict type for compatibility.
type PublishLatencyCohortVerdict = scwriter.PublishLatencyCohortVerdict

// PublishLatencyTier aliases the extracted writer.PublishLatencyTier type for compatibility.
type PublishLatencyTier = scwriter.PublishLatencyTier

// RekeyOutcome aliases the extracted writer.RekeyOutcome type for compatibility.
type RekeyOutcome = scwriter.RekeyOutcome

// RekeyReport aliases the extracted writer.RekeyReport type for compatibility.
type RekeyReport = scwriter.RekeyReport

// SBOMProductHolderCandidate aliases the extracted fanout.SBOMProductHolderCandidate type for compatibility.
type SBOMProductHolderCandidate = scfanout.SBOMProductHolderCandidate

// SBOMProductHolderReader aliases the extracted fanout.SBOMProductHolderReader type for compatibility.
type SBOMProductHolderReader = scfanout.SBOMProductHolderReader

// ScanImpactPublicationWitness aliases the extracted writer.ScanImpactPublicationWitness type for compatibility.
type ScanImpactPublicationWitness = scwriter.ScanImpactPublicationWitness

// ScopedFindingPackage aliases the extracted evidence.ScopedFindingPackage type for compatibility.
type ScopedFindingPackage = scevidence.ScopedFindingPackage

// StaleCopyRepairs aliases the extracted writer.StaleCopyRepairs type for compatibility.
type StaleCopyRepairs = scwriter.StaleCopyRepairs

// SupplyChainImpactActiveEvidenceBranchStat aliases the extracted evidence.SupplyChainImpactActiveEvidenceBranchStat type for compatibility.
type SupplyChainImpactActiveEvidenceBranchStat = scevidence.SupplyChainImpactActiveEvidenceBranchStat

// SupplyChainImpactActiveEvidenceLoadStats aliases the extracted evidence.SupplyChainImpactActiveEvidenceLoadStats type for compatibility.
type SupplyChainImpactActiveEvidenceLoadStats = scevidence.SupplyChainImpactActiveEvidenceLoadStats

// SupplyChainImpactAssetDirtyTriggerEnqueuer aliases the extracted evidence.SupplyChainImpactAssetDirtyTriggerEnqueuer type for compatibility.
type SupplyChainImpactAssetDirtyTriggerEnqueuer = scevidence.SupplyChainImpactAssetDirtyTriggerEnqueuer

// SupplyChainImpactBeginner aliases the extracted writer.SupplyChainImpactBeginner type for compatibility.
type SupplyChainImpactBeginner = scwriter.SupplyChainImpactBeginner

// SupplyChainImpactCatalogAssetIndexNotReadyError aliases the extracted finding.SupplyChainImpactCatalogAssetIndexNotReadyError type for compatibility.
type SupplyChainImpactCatalogAssetIndexNotReadyError = scfinding.SupplyChainImpactCatalogAssetIndexNotReadyError

// SupplyChainImpactCatalogAssetIndexPort aliases the extracted evidence.SupplyChainImpactCatalogAssetIndexPort type for compatibility.
type SupplyChainImpactCatalogAssetIndexPort = scevidence.SupplyChainImpactCatalogAssetIndexPort

// SupplyChainImpactCriteriaExpansionBound aliases the extracted evidence.SupplyChainImpactCriteriaExpansionBound type for compatibility.
type SupplyChainImpactCriteriaExpansionBound = scevidence.SupplyChainImpactCriteriaExpansionBound

// SupplyChainImpactFactFilter aliases the extracted evidence.SupplyChainImpactFactFilter type for compatibility.
type SupplyChainImpactFactFilter = scevidence.SupplyChainImpactFactFilter

// SupplyChainImpactFanOut aliases the extracted fanout.SupplyChainImpactFanOut type for compatibility.
type SupplyChainImpactFanOut = scfanout.SupplyChainImpactFanOut

// SupplyChainImpactFencingTokenIssuer aliases the extracted writer.SupplyChainImpactFencingTokenIssuer type for compatibility.
type SupplyChainImpactFencingTokenIssuer = scwriter.SupplyChainImpactFencingTokenIssuer

// SupplyChainImpactFinding aliases the extracted finding.SupplyChainImpactFinding type for compatibility.
type SupplyChainImpactFinding = scfinding.SupplyChainImpactFinding

// SupplyChainImpactFirstSeenClaim aliases the extracted writer.SupplyChainImpactFirstSeenClaim type for compatibility.
type SupplyChainImpactFirstSeenClaim = scwriter.SupplyChainImpactFirstSeenClaim

// SupplyChainImpactFirstSeenStore aliases the extracted writer.SupplyChainImpactFirstSeenStore type for compatibility.
type SupplyChainImpactFirstSeenStore = scwriter.SupplyChainImpactFirstSeenStore

// SupplyChainImpactGoEvidenceChangedError aliases the extracted writer.SupplyChainImpactGoEvidenceChangedError type for compatibility.
type SupplyChainImpactGoEvidenceChangedError = scwriter.SupplyChainImpactGoEvidenceChangedError

// SupplyChainImpactPackageExpansionBound aliases the extracted evidence.SupplyChainImpactPackageExpansionBound type for compatibility.
type SupplyChainImpactPackageExpansionBound = scevidence.SupplyChainImpactPackageExpansionBound

// SupplyChainImpactPriorityContribution aliases the extracted finding.SupplyChainImpactPriorityContribution type for compatibility.
type SupplyChainImpactPriorityContribution = scfinding.SupplyChainImpactPriorityContribution

// SupplyChainImpactRemediation aliases the extracted finding.SupplyChainImpactRemediation type for compatibility.
type SupplyChainImpactRemediation = scfinding.SupplyChainImpactRemediation

// SupplyChainImpactRows aliases the extracted writer.SupplyChainImpactRows type for compatibility.
type SupplyChainImpactRows = scwriter.SupplyChainImpactRows

// SupplyChainImpactStatus aliases the extracted finding.SupplyChainImpactStatus type for compatibility.
type SupplyChainImpactStatus = scfinding.SupplyChainImpactStatus

// SupplyChainImpactStoredKeyFallbackRecorder aliases the extracted writer.SupplyChainImpactStoredKeyFallbackRecorder type for compatibility.
type SupplyChainImpactStoredKeyFallbackRecorder = scwriter.SupplyChainImpactStoredKeyFallbackRecorder

// SupplyChainImpactStoredKeyRecorder aliases the extracted writer.SupplyChainImpactStoredKeyRecorder type for compatibility.
type SupplyChainImpactStoredKeyRecorder = scwriter.SupplyChainImpactStoredKeyRecorder

// SupplyChainImpactSupportsGate aliases the extracted finding.SupplyChainImpactSupportsGate type for compatibility.
type SupplyChainImpactSupportsGate = scfinding.SupplyChainImpactSupportsGate

// SupplyChainImpactSupportsMaintainer aliases the extracted writer.SupplyChainImpactSupportsMaintainer type for compatibility.
type SupplyChainImpactSupportsMaintainer = scwriter.SupplyChainImpactSupportsMaintainer

// SupplyChainImpactSupportsNotReadyError aliases the extracted finding.SupplyChainImpactSupportsNotReadyError type for compatibility.
type SupplyChainImpactSupportsNotReadyError = scfinding.SupplyChainImpactSupportsNotReadyError

// SupplyChainImpactSupportsWrite aliases the extracted writer.SupplyChainImpactSupportsWrite type for compatibility.
type SupplyChainImpactSupportsWrite = scwriter.SupplyChainImpactSupportsWrite

// SupplyChainImpactTx aliases the extracted writer.SupplyChainImpactTx type for compatibility.
type SupplyChainImpactTx = scwriter.SupplyChainImpactTx

// SupplyChainImpactWinnersCapturer aliases the extracted winners.SupplyChainImpactWinnersCapturer type for compatibility.
type SupplyChainImpactWinnersCapturer = scwinners.SupplyChainImpactWinnersCapturer

// SupplyChainImpactWinnersContract aliases the extracted winners.SupplyChainImpactWinnersContract type for compatibility.
type SupplyChainImpactWinnersContract = scwinners.SupplyChainImpactWinnersContract

// SupplyChainImpactWinnersContractStore aliases the extracted winners.SupplyChainImpactWinnersContractStore type for compatibility.
type SupplyChainImpactWinnersContractStore = scwinners.SupplyChainImpactWinnersContractStore

// SupplyChainImpactWinnersDirtyLogReader aliases the extracted winners.SupplyChainImpactWinnersDirtyLogReader type for compatibility.
type SupplyChainImpactWinnersDirtyLogReader = scwinners.SupplyChainImpactWinnersDirtyLogReader

// SupplyChainImpactWinnersDirtyStats aliases the extracted winners.SupplyChainImpactWinnersDirtyStats type for compatibility.
type SupplyChainImpactWinnersDirtyStats = scwinners.SupplyChainImpactWinnersDirtyStats

// SupplyChainImpactWinnersKeyedRebuilder aliases the extracted winners.SupplyChainImpactWinnersKeyedRebuilder type for compatibility.
type SupplyChainImpactWinnersKeyedRebuilder = scwinners.SupplyChainImpactWinnersKeyedRebuilder

// SupplyChainImpactWinnersLeaseManager aliases the extracted winners.SupplyChainImpactWinnersLeaseManager type for compatibility.
type SupplyChainImpactWinnersLeaseManager = scwinners.SupplyChainImpactWinnersLeaseManager

// SupplyChainImpactWinnersMaintainer aliases the extracted winners.SupplyChainImpactWinnersMaintainer type for compatibility.
type SupplyChainImpactWinnersMaintainer = scwinners.SupplyChainImpactWinnersMaintainer

// SupplyChainImpactWinnersRebuilder aliases the extracted winners.SupplyChainImpactWinnersRebuilder type for compatibility.
type SupplyChainImpactWinnersRebuilder = scwinners.SupplyChainImpactWinnersRebuilder

// SupplyChainImpactWinnersResweep aliases the extracted winners.SupplyChainImpactWinnersResweep type for compatibility.
type SupplyChainImpactWinnersResweep = scwinners.SupplyChainImpactWinnersResweep

// SupplyChainImpactWinnersShardedKeyedRebuilder aliases the extracted winners.SupplyChainImpactWinnersShardedKeyedRebuilder type for compatibility.
type SupplyChainImpactWinnersShardedKeyedRebuilder = scwinners.SupplyChainImpactWinnersShardedKeyedRebuilder

// SupplyChainImpactWinnersSupportsGate aliases the extracted winners.SupplyChainImpactWinnersSupportsGate type for compatibility.
type SupplyChainImpactWinnersSupportsGate = scwinners.SupplyChainImpactWinnersSupportsGate

// SupplyChainImpactWinnersSupportsGateReader aliases the extracted winners.SupplyChainImpactWinnersSupportsGateReader type for compatibility.
type SupplyChainImpactWinnersSupportsGateReader = scwinners.SupplyChainImpactWinnersSupportsGateReader

// SupplyChainImpactWinnersWatermarkReader aliases the extracted winners.SupplyChainImpactWinnersWatermarkReader type for compatibility.
type SupplyChainImpactWinnersWatermarkReader = scwinners.SupplyChainImpactWinnersWatermarkReader

// SupplyChainImpactWrite aliases the extracted writer.SupplyChainImpactWrite type for compatibility.
type SupplyChainImpactWrite = scwriter.SupplyChainImpactWrite
