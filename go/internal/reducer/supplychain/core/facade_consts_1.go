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

// AdvisoryRetractionRejected forwards the extracted advisory.AdvisoryRetractionRejected constant.
const AdvisoryRetractionRejected = scadvisory.AdvisoryRetractionRejected

// AdvisoryRetractionRejectedAndWithdrawn forwards the extracted advisory.AdvisoryRetractionRejectedAndWithdrawn constant.
const AdvisoryRetractionRejectedAndWithdrawn = scadvisory.AdvisoryRetractionRejectedAndWithdrawn

// AdvisoryRetractionWithdrawn forwards the extracted advisory.AdvisoryRetractionWithdrawn constant.
const AdvisoryRetractionWithdrawn = scadvisory.AdvisoryRetractionWithdrawn

// CatalogAssetKeyKindManifestName forwards the extracted evaluate.CatalogAssetKeyKindManifestName constant.
const CatalogAssetKeyKindManifestName = scevaluate.CatalogAssetKeyKindManifestName

// CatalogAssetKeyKindOSLookup forwards the extracted evidence.CatalogAssetKeyKindOSLookup constant.
const CatalogAssetKeyKindOSLookup = scevidence.CatalogAssetKeyKindOSLookup

// CatalogAssetKeyKindPURLKey forwards the extracted evaluate.CatalogAssetKeyKindPURLKey constant.
const CatalogAssetKeyKindPURLKey = scevaluate.CatalogAssetKeyKindPURLKey

// CatalogAssetKeyKindPackageID forwards the extracted evaluate.CatalogAssetKeyKindPackageID constant.
const CatalogAssetKeyKindPackageID = scevaluate.CatalogAssetKeyKindPackageID

// DetectionProfileComprehensive forwards the extracted finding.DetectionProfileComprehensive constant.
const DetectionProfileComprehensive = scfinding.DetectionProfileComprehensive

// DetectionProfilePrecise forwards the extracted finding.DetectionProfilePrecise constant.
const DetectionProfilePrecise = scfinding.DetectionProfilePrecise

// EnrichmentCohortExclusionBackfill forwards the extracted winners.EnrichmentCohortExclusionBackfill constant.
const EnrichmentCohortExclusionBackfill = scwinners.EnrichmentCohortExclusionBackfill

// EnrichmentCohortExclusionCarriedBeforeIngest forwards the extracted winners.EnrichmentCohortExclusionCarriedBeforeIngest constant.
const EnrichmentCohortExclusionCarriedBeforeIngest = scwinners.EnrichmentCohortExclusionCarriedBeforeIngest

// EnrichmentCohortExclusionNoIngestAnchor forwards the extracted winners.EnrichmentCohortExclusionNoIngestAnchor constant.
const EnrichmentCohortExclusionNoIngestAnchor = scwinners.EnrichmentCohortExclusionNoIngestAnchor

// EnrichmentCohortExclusionNoStamp forwards the extracted winners.EnrichmentCohortExclusionNoStamp constant.
const EnrichmentCohortExclusionNoStamp = scwinners.EnrichmentCohortExclusionNoStamp

// EnrichmentCohortExclusionUnknownSource forwards the extracted winners.EnrichmentCohortExclusionUnknownSource constant.
const EnrichmentCohortExclusionUnknownSource = scwinners.EnrichmentCohortExclusionUnknownSource

// EnrichmentCohortExclusionUnknownValue forwards the extracted winners.EnrichmentCohortExclusionUnknownValue constant.
const EnrichmentCohortExclusionUnknownValue = scwinners.EnrichmentCohortExclusionUnknownValue

// EnrichmentLatencyFirstEPSSP50Max forwards the extracted winners.EnrichmentLatencyFirstEPSSP50Max constant.
const EnrichmentLatencyFirstEPSSP50Max = scwinners.EnrichmentLatencyFirstEPSSP50Max

// EnrichmentLatencyFirstEPSSP95Max forwards the extracted winners.EnrichmentLatencyFirstEPSSP95Max constant.
const EnrichmentLatencyFirstEPSSP95Max = scwinners.EnrichmentLatencyFirstEPSSP95Max

// EnrichmentLatencyFirstEPSSReRatificationCycles forwards the extracted winners.EnrichmentLatencyFirstEPSSReRatificationCycles constant.
const EnrichmentLatencyFirstEPSSReRatificationCycles = scwinners.EnrichmentLatencyFirstEPSSReRatificationCycles

// EnrichmentLatencyMinGenerations forwards the extracted winners.EnrichmentLatencyMinGenerations constant.
const EnrichmentLatencyMinGenerations = scwinners.EnrichmentLatencyMinGenerations

// EnrichmentLatencyMinSamples forwards the extracted winners.EnrichmentLatencyMinSamples constant.
const EnrichmentLatencyMinSamples = scwinners.EnrichmentLatencyMinSamples

// EnrichmentLatencySteadyStateT0 references the extracted winners.EnrichmentLatencySteadyStateT0 variable.
var EnrichmentLatencySteadyStateT0 = scwinners.EnrichmentLatencySteadyStateT0

// EnrichmentLatencyTierObserveOnly forwards the extracted winners.EnrichmentLatencyTierObserveOnly constant.
const EnrichmentLatencyTierObserveOnly = scwinners.EnrichmentLatencyTierObserveOnly

// EnrichmentLatencyTierProvisional forwards the extracted winners.EnrichmentLatencyTierProvisional constant.
const EnrichmentLatencyTierProvisional = scwinners.EnrichmentLatencyTierProvisional

// EnrichmentLatencyVerdictBreach forwards the extracted winners.EnrichmentLatencyVerdictBreach constant.
const EnrichmentLatencyVerdictBreach = scwinners.EnrichmentLatencyVerdictBreach

// EnrichmentLatencyVerdictInsufficientCohort forwards the extracted winners.EnrichmentLatencyVerdictInsufficientCohort constant.
const EnrichmentLatencyVerdictInsufficientCohort = scwinners.EnrichmentLatencyVerdictInsufficientCohort

// EnrichmentLatencyVerdictObserveOnly forwards the extracted winners.EnrichmentLatencyVerdictObserveOnly constant.
const EnrichmentLatencyVerdictObserveOnly = scwinners.EnrichmentLatencyVerdictObserveOnly

// EnrichmentLatencyVerdictPass forwards the extracted winners.EnrichmentLatencyVerdictPass constant.
const EnrichmentLatencyVerdictPass = scwinners.EnrichmentLatencyVerdictPass

// EnrichmentSourceCISAKEV forwards the extracted winners.EnrichmentSourceCISAKEV constant.
const EnrichmentSourceCISAKEV = scwinners.EnrichmentSourceCISAKEV

// EnrichmentSourceFirstEPSS forwards the extracted winners.EnrichmentSourceFirstEPSS constant.
const EnrichmentSourceFirstEPSS = scwinners.EnrichmentSourceFirstEPSS

// ErrFanOutReadTimeout references the extracted finding.ErrFanOutReadTimeout variable.
var ErrFanOutReadTimeout = scfinding.ErrFanOutReadTimeout

// FanOutDeadLetterReopened forwards the extracted fanout.FanOutDeadLetterReopened constant.
const FanOutDeadLetterReopened = scfanout.FanOutDeadLetterReopened

// FanOutDeadLetterSkipped forwards the extracted fanout.FanOutDeadLetterSkipped constant.
const FanOutDeadLetterSkipped = scfanout.FanOutDeadLetterSkipped

// FanOutEnqueued forwards the extracted fanout.FanOutEnqueued constant.
const FanOutEnqueued = scfanout.FanOutEnqueued

// FanOutNoActiveGeneration forwards the extracted fanout.FanOutNoActiveGeneration constant.
const FanOutNoActiveGeneration = scfanout.FanOutNoActiveGeneration

// FanOutOriginCVEIDCap forwards the extracted fanout.FanOutOriginCVEIDCap constant.
const FanOutOriginCVEIDCap = scfanout.FanOutOriginCVEIDCap

// FanOutPendingNoop forwards the extracted fanout.FanOutPendingNoop constant.
const FanOutPendingNoop = scfanout.FanOutPendingNoop

// FanOutReopened forwards the extracted fanout.FanOutReopened constant.
const FanOutReopened = scfanout.FanOutReopened

// FanOutReplayFlagged forwards the extracted fanout.FanOutReplayFlagged constant.
const FanOutReplayFlagged = scfanout.FanOutReplayFlagged

// FanOutShadowWouldSkip forwards the extracted fanout.FanOutShadowWouldSkip constant.
const FanOutShadowWouldSkip = scfanout.FanOutShadowWouldSkip

// FanOutStampCVEKey forwards the extracted evidence.FanOutStampCVEKey constant.
const FanOutStampCVEKey = scevidence.FanOutStampCVEKey

// FanOutStampFencingTokenKey forwards the extracted fanout.FanOutStampFencingTokenKey constant.
const FanOutStampFencingTokenKey = scfanout.FanOutStampFencingTokenKey

// FanOutStampSentinel forwards the extracted evidence.FanOutStampSentinel constant.
const FanOutStampSentinel = scevidence.FanOutStampSentinel

// FanOutStampWidened forwards the extracted fanout.FanOutStampWidened constant.
const FanOutStampWidened = scfanout.FanOutStampWidened

// FileReachabilityDigestFactKind forwards the extracted reach.FileReachabilityDigestFactKind constant.
const FileReachabilityDigestFactKind = screach.FileReachabilityDigestFactKind

// GoEvidenceCauseGenerationChanged forwards the extracted writer.GoEvidenceCauseGenerationChanged constant.
const GoEvidenceCauseGenerationChanged = scwriter.GoEvidenceCauseGenerationChanged

// GoEvidenceCauseLockTimeout forwards the extracted writer.GoEvidenceCauseLockTimeout constant.
const GoEvidenceCauseLockTimeout = scwriter.GoEvidenceCauseLockTimeout

// GoVulnReachabilityAnalysisFailed forwards the extracted reach.GoVulnReachabilityAnalysisFailed constant.
const GoVulnReachabilityAnalysisFailed = screach.GoVulnReachabilityAnalysisFailed

// GoVulnReachabilityModuleOnly forwards the extracted reach.GoVulnReachabilityModuleOnly constant.
const GoVulnReachabilityModuleOnly = screach.GoVulnReachabilityModuleOnly

// GoVulnReachabilityNotCalled forwards the extracted reach.GoVulnReachabilityNotCalled constant.
const GoVulnReachabilityNotCalled = screach.GoVulnReachabilityNotCalled

// GoVulnReachabilityPackageImportReachable forwards the extracted reach.GoVulnReachabilityPackageImportReachable constant.
const GoVulnReachabilityPackageImportReachable = screach.GoVulnReachabilityPackageImportReachable

// GoVulnReachabilitySymbolReachable forwards the extracted reach.GoVulnReachabilitySymbolReachable constant.
const GoVulnReachabilitySymbolReachable = screach.GoVulnReachabilitySymbolReachable

// GoVulnReachabilityUnknown forwards the extracted reach.GoVulnReachabilityUnknown constant.
const GoVulnReachabilityUnknown = screach.GoVulnReachabilityUnknown

// HolderKeyRangeMassGate forwards the extracted fanout.HolderKeyRangeMassGate constant.
const HolderKeyRangeMassGate = scfanout.HolderKeyRangeMassGate

// HolderMassProbeCap forwards the extracted fanout.HolderMassProbeCap constant.
const HolderMassProbeCap = scfanout.HolderMassProbeCap

// HolderMassProbeFillToCapRows forwards the extracted fanout.HolderMassProbeFillToCapRows constant.
const HolderMassProbeFillToCapRows = scfanout.HolderMassProbeFillToCapRows

// ManifestGenerationActive forwards the extracted fanout.ManifestGenerationActive constant.
const ManifestGenerationActive = scfanout.ManifestGenerationActive

// ManifestGenerationPending forwards the extracted fanout.ManifestGenerationPending constant.
const ManifestGenerationPending = scfanout.ManifestGenerationPending

// ManifestGenerationSuperseded forwards the extracted fanout.ManifestGenerationSuperseded constant.
const ManifestGenerationSuperseded = scfanout.ManifestGenerationSuperseded

// ManifestTriggerChainDepthCap forwards the extracted fanout.ManifestTriggerChainDepthCap constant.
const ManifestTriggerChainDepthCap = scfanout.ManifestTriggerChainDepthCap

// PayloadKeyFanOutOrigin forwards the extracted evidence.PayloadKeyFanOutOrigin constant.
const PayloadKeyFanOutOrigin = scevidence.PayloadKeyFanOutOrigin

// PayloadKeyFanOutOwed forwards the extracted evidence.PayloadKeyFanOutOwed constant.
const PayloadKeyFanOutOwed = scevidence.PayloadKeyFanOutOwed

// PayloadKeyFanOutRemaining forwards the extracted finding.PayloadKeyFanOutRemaining constant.
const PayloadKeyFanOutRemaining = scfinding.PayloadKeyFanOutRemaining

// PayloadKeyFanOutSBOMRemaining forwards the extracted finding.PayloadKeyFanOutSBOMRemaining constant.
const PayloadKeyFanOutSBOMRemaining = scfinding.PayloadKeyFanOutSBOMRemaining

// PayloadKeyManifestTriggerCompleted forwards the extracted fanout.PayloadKeyManifestTriggerCompleted constant.
const PayloadKeyManifestTriggerCompleted = scfanout.PayloadKeyManifestTriggerCompleted

// PayloadKeyStage2B1Backfill forwards the extracted fanout.PayloadKeyStage2B1Backfill constant.
const PayloadKeyStage2B1Backfill = scfanout.PayloadKeyStage2B1Backfill

// PayloadKeyTrigger forwards the extracted fanout.PayloadKeyTrigger constant.
const PayloadKeyTrigger = scfanout.PayloadKeyTrigger

// PublishCohortExclusionBackfill forwards the extracted writer.PublishCohortExclusionBackfill constant.
const PublishCohortExclusionBackfill = scwriter.PublishCohortExclusionBackfill

// PublishCohortExclusionKnownFixed forwards the extracted writer.PublishCohortExclusionKnownFixed constant.
const PublishCohortExclusionKnownFixed = scwriter.PublishCohortExclusionKnownFixed

// PublishCohortExclusionNoStamp forwards the extracted writer.PublishCohortExclusionNoStamp constant.
const PublishCohortExclusionNoStamp = scwriter.PublishCohortExclusionNoStamp

// PublishCohortExclusionPublishAfterFirstSeen forwards the extracted writer.PublishCohortExclusionPublishAfterFirstSeen constant.
const PublishCohortExclusionPublishAfterFirstSeen = scwriter.PublishCohortExclusionPublishAfterFirstSeen

// PublishCohortExclusionRetroactiveEdit forwards the extracted writer.PublishCohortExclusionRetroactiveEdit constant.
const PublishCohortExclusionRetroactiveEdit = scwriter.PublishCohortExclusionRetroactiveEdit

// PublishCohortExclusionUnparseablePublish forwards the extracted writer.PublishCohortExclusionUnparseablePublish constant.
const PublishCohortExclusionUnparseablePublish = scwriter.PublishCohortExclusionUnparseablePublish

// PublishCohortRetroactiveEditWindow forwards the extracted writer.PublishCohortRetroactiveEditWindow constant.
const PublishCohortRetroactiveEditWindow = scwriter.PublishCohortRetroactiveEditWindow

// PublishLatencyGHSAP50Ceiling forwards the extracted writer.PublishLatencyGHSAP50Ceiling constant.
const PublishLatencyGHSAP50Ceiling = scwriter.PublishLatencyGHSAP50Ceiling

// PublishLatencyGHSAP95Ceiling forwards the extracted writer.PublishLatencyGHSAP95Ceiling constant.
const PublishLatencyGHSAP95Ceiling = scwriter.PublishLatencyGHSAP95Ceiling

// PublishLatencyGHSAProvisionalNote forwards the extracted writer.PublishLatencyGHSAProvisionalNote constant.
const PublishLatencyGHSAProvisionalNote = scwriter.PublishLatencyGHSAProvisionalNote

// PublishLatencyMinDistinctCVEs forwards the extracted writer.PublishLatencyMinDistinctCVEs constant.
const PublishLatencyMinDistinctCVEs = scwriter.PublishLatencyMinDistinctCVEs

// PublishLatencyMinPublishDays forwards the extracted writer.PublishLatencyMinPublishDays constant.
const PublishLatencyMinPublishDays = scwriter.PublishLatencyMinPublishDays

// PublishLatencyMinSamples forwards the extracted writer.PublishLatencyMinSamples constant.
const PublishLatencyMinSamples = scwriter.PublishLatencyMinSamples

// PublishLatencyOSVP50Ceiling forwards the extracted writer.PublishLatencyOSVP50Ceiling constant.
const PublishLatencyOSVP50Ceiling = scwriter.PublishLatencyOSVP50Ceiling

// PublishLatencyOSVP95Ceiling forwards the extracted writer.PublishLatencyOSVP95Ceiling constant.
const PublishLatencyOSVP95Ceiling = scwriter.PublishLatencyOSVP95Ceiling

// PublishLatencySourceCVEList forwards the extracted writer.PublishLatencySourceCVEList constant.
const PublishLatencySourceCVEList = scwriter.PublishLatencySourceCVEList

// PublishLatencySourceGHSA forwards the extracted writer.PublishLatencySourceGHSA constant.
const PublishLatencySourceGHSA = scwriter.PublishLatencySourceGHSA

// PublishLatencySourceNVD forwards the extracted writer.PublishLatencySourceNVD constant.
const PublishLatencySourceNVD = scwriter.PublishLatencySourceNVD

// PublishLatencySourceOSV forwards the extracted writer.PublishLatencySourceOSV constant.
const PublishLatencySourceOSV = scwriter.PublishLatencySourceOSV

// PublishLatencySteadyStateT0 references the extracted writer.PublishLatencySteadyStateT0 variable.
var PublishLatencySteadyStateT0 = scwriter.PublishLatencySteadyStateT0

// PublishLatencyTierApproved forwards the extracted writer.PublishLatencyTierApproved constant.
const PublishLatencyTierApproved = scwriter.PublishLatencyTierApproved

// PublishLatencyTierObserveOnly forwards the extracted writer.PublishLatencyTierObserveOnly constant.
const PublishLatencyTierObserveOnly = scwriter.PublishLatencyTierObserveOnly

// PublishLatencyTierProvisional forwards the extracted writer.PublishLatencyTierProvisional constant.
const PublishLatencyTierProvisional = scwriter.PublishLatencyTierProvisional

// PublishLatencyVerdictBreach forwards the extracted writer.PublishLatencyVerdictBreach constant.
const PublishLatencyVerdictBreach = scwriter.PublishLatencyVerdictBreach

// PublishLatencyVerdictInsufficientCohort forwards the extracted writer.PublishLatencyVerdictInsufficientCohort constant.
const PublishLatencyVerdictInsufficientCohort = scwriter.PublishLatencyVerdictInsufficientCohort

// PublishLatencyVerdictObserveOnly forwards the extracted writer.PublishLatencyVerdictObserveOnly constant.
const PublishLatencyVerdictObserveOnly = scwriter.PublishLatencyVerdictObserveOnly

// PublishLatencyVerdictPass forwards the extracted writer.PublishLatencyVerdictPass constant.
const PublishLatencyVerdictPass = scwriter.PublishLatencyVerdictPass

// RekeyOutcomeMemberOnly forwards the extracted writer.RekeyOutcomeMemberOnly constant.
const RekeyOutcomeMemberOnly = scwriter.RekeyOutcomeMemberOnly

// RekeyOutcomeMerge forwards the extracted writer.RekeyOutcomeMerge constant.
const RekeyOutcomeMerge = scwriter.RekeyOutcomeMerge

// RekeyOutcomeRetireOnly forwards the extracted writer.RekeyOutcomeRetireOnly constant.
const RekeyOutcomeRetireOnly = scwriter.RekeyOutcomeRetireOnly

// RekeyOutcomeSplit forwards the extracted writer.RekeyOutcomeSplit constant.
const RekeyOutcomeSplit = scwriter.RekeyOutcomeSplit

// SupplyChainExploitedTierEPSS forwards the extracted finding.SupplyChainExploitedTierEPSS constant.
const SupplyChainExploitedTierEPSS = scfinding.SupplyChainExploitedTierEPSS

// SupplyChainExploitedTierKEV forwards the extracted finding.SupplyChainExploitedTierKEV constant.
const SupplyChainExploitedTierKEV = scfinding.SupplyChainExploitedTierKEV

// SupplyChainExploitedTierNone forwards the extracted finding.SupplyChainExploitedTierNone constant.
const SupplyChainExploitedTierNone = scfinding.SupplyChainExploitedTierNone

// SupplyChainExploitedTierSSVCActive forwards the extracted finding.SupplyChainExploitedTierSSVCActive constant.
const SupplyChainExploitedTierSSVCActive = scfinding.SupplyChainExploitedTierSSVCActive

// SupplyChainImpactActiveEvidenceFileFold forwards the extracted evidence.SupplyChainImpactActiveEvidenceFileFold constant.
const SupplyChainImpactActiveEvidenceFileFold = scevidence.SupplyChainImpactActiveEvidenceFileFold

// SupplyChainImpactActiveEvidenceIdentity forwards the extracted evidence.SupplyChainImpactActiveEvidenceIdentity constant.
const SupplyChainImpactActiveEvidenceIdentity = scevidence.SupplyChainImpactActiveEvidenceIdentity

// SupplyChainImpactActiveEvidencePayloadPage forwards the extracted evidence.SupplyChainImpactActiveEvidencePayloadPage constant.
const SupplyChainImpactActiveEvidencePayloadPage = scevidence.SupplyChainImpactActiveEvidencePayloadPage

// SupplyChainImpactActiveEvidenceScopeResolution forwards the extracted evidence.SupplyChainImpactActiveEvidenceScopeResolution constant.
const SupplyChainImpactActiveEvidenceScopeResolution = scevidence.SupplyChainImpactActiveEvidenceScopeResolution

// SupplyChainImpactAffectedDerived forwards the extracted finding.SupplyChainImpactAffectedDerived constant.
const SupplyChainImpactAffectedDerived = scfinding.SupplyChainImpactAffectedDerived

// SupplyChainImpactAffectedExact forwards the extracted finding.SupplyChainImpactAffectedExact constant.
const SupplyChainImpactAffectedExact = scfinding.SupplyChainImpactAffectedExact

// SupplyChainImpactCatalogAssetIndexNotReadyFailureClass forwards the extracted finding.SupplyChainImpactCatalogAssetIndexNotReadyFailureClass constant.
const SupplyChainImpactCatalogAssetIndexNotReadyFailureClass = scfinding.SupplyChainImpactCatalogAssetIndexNotReadyFailureClass

// SupplyChainImpactConflictDomainLockQuery forwards the extracted writer.SupplyChainImpactConflictDomainLockQuery constant.
const SupplyChainImpactConflictDomainLockQuery = scwriter.SupplyChainImpactConflictDomainLockQuery

// SupplyChainImpactFanOutFailureClass forwards the extracted finding.SupplyChainImpactFanOutFailureClass constant.
const SupplyChainImpactFanOutFailureClass = scfinding.SupplyChainImpactFanOutFailureClass
