// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factdecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scevidence "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfanout "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	scsuppress "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	scwinners "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// AppendEvidenceFactIDs re-exports screach.AppendEvidenceFactIDs for supply-chain impact callers.
var AppendEvidenceFactIDs = screach.AppendEvidenceFactIDs

// BuildAuthorizedScanImpactFindings forwards to evaluate.BuildAuthorizedScanImpactFindings for supply-chain impact callers.
func BuildAuthorizedScanImpactFindings(p0 []SupplyChainImpactFinding, p1 []AuthorizedScanImpactEvidence) ([]SupplyChainImpactFinding, error) {
	return scevaluate.BuildAuthorizedScanImpactFindings(p0, p1)
}

// BuildSupplyChainImpactFindings forwards to evaluate.BuildSupplyChainImpactFindings for supply-chain impact callers.
func BuildSupplyChainImpactFindings(p0 []facts.Envelope, p1 ...scadvisory.SupplyChainAliasGroupConfig) []SupplyChainImpactFinding {
	return scevaluate.BuildSupplyChainImpactFindings(p0, p1...)
}

// BuildSupplyChainImpactRemediation forwards to version.BuildSupplyChainImpactRemediation for supply-chain impact callers.
func BuildSupplyChainImpactRemediation(p0 SupplyChainImpactFinding) SupplyChainImpactRemediation {
	return scversion.BuildSupplyChainImpactRemediation(p0)
}

// BuildVulnerabilitySuppressions forwards to suppress.BuildVulnerabilitySuppressions for supply-chain impact callers.
func BuildVulnerabilitySuppressions(p0 []facts.Envelope) ([]scsuppress.VulnerabilitySuppression, []factdecode.QuarantinedFact, error) {
	return scsuppress.BuildVulnerabilitySuppressions(p0)
}

// CapFanOutStampCVEIDs re-exports scfanout.CapFanOutStampCVEIDs for supply-chain impact callers.
var CapFanOutStampCVEIDs = scfanout.CapFanOutStampCVEIDs

// ClassifyEnrichmentCarrySample forwards to winners.ClassifyEnrichmentCarrySample for supply-chain impact callers.
func ClassifyEnrichmentCarrySample(p0 string, p1 string, p2 time.Time, p3 time.Time, p4 time.Time) EnrichmentCarryVerdict {
	return scwinners.ClassifyEnrichmentCarrySample(p0, p1, p2, p3, p4)
}

// ClassifyGoVulnerabilityReachability forwards to reach.ClassifyGoVulnerabilityReachability for supply-chain impact callers.
func ClassifyGoVulnerabilityReachability(p0 []facts.Envelope) []GoVulnerabilityFinding {
	return screach.ClassifyGoVulnerabilityReachability(p0)
}

// ClassifyPublishCohortSample forwards to writer.ClassifyPublishCohortSample for supply-chain impact callers.
func ClassifyPublishCohortSample(p0 string, p1 time.Time, p2 time.Time) PublishCohortVerdict {
	return scwriter.ClassifyPublishCohortSample(p0, p1, p2)
}

// ClassifyPublishCohortSampleWithImpactStatus forwards to writer.ClassifyPublishCohortSampleWithImpactStatus for supply-chain impact callers.
func ClassifyPublishCohortSampleWithImpactStatus(p0 string, p1 string, p2 string, p3 time.Time, p4 time.Time) PublishCohortVerdict {
	return scwriter.ClassifyPublishCohortSampleWithImpactStatus(p0, p1, p2, p3, p4)
}

// ClassifyPublishCohortSampleWithModified forwards to writer.ClassifyPublishCohortSampleWithModified for supply-chain impact callers.
func ClassifyPublishCohortSampleWithModified(p0 string, p1 string, p2 time.Time, p3 time.Time) PublishCohortVerdict {
	return scwriter.ClassifyPublishCohortSampleWithModified(p0, p1, p2, p3)
}

// DecodeTypedFileEnvelope re-exports payloadstore.DecodeTypedFileEnvelope for supply-chain impact callers.
var DecodeTypedFileEnvelope = payloadstore.DecodeTypedFileEnvelope

// DigestExcludedPayloadKeys forwards to winners.DigestExcludedPayloadKeys for supply-chain impact callers.
func DigestExcludedPayloadKeys() []string {
	return scwinners.DigestExcludedPayloadKeys()
}

// EnrichmentLatencyBudgetForSource forwards to winners.EnrichmentLatencyBudgetForSource for supply-chain impact callers.
func EnrichmentLatencyBudgetForSource(p0 string) EnrichmentLatencyBudget {
	return scwinners.EnrichmentLatencyBudgetForSource(p0)
}

// EvaluateEnrichmentLatencyBucket forwards to winners.EvaluateEnrichmentLatencyBucket for supply-chain impact callers.
func EvaluateEnrichmentLatencyBucket(p0 EnrichmentLatencyBudget, p1 EnrichmentLatencyBucketStats) EnrichmentLatencyBucketVerdict {
	return scwinners.EvaluateEnrichmentLatencyBucket(p0, p1)
}

// EvaluatePublishLatencyCohort forwards to writer.EvaluatePublishLatencyCohort for supply-chain impact callers.
func EvaluatePublishLatencyCohort(p0 string, p1 int, p2 int, p3 int, p4 time.Duration, p5 time.Duration) PublishLatencyCohortVerdict {
	return scwriter.EvaluatePublishLatencyCohort(p0, p1, p2, p3, p4, p5)
}

// EvaluateSupplyChainSuppression forwards to suppress.EvaluateSupplyChainSuppression for supply-chain impact callers.
func EvaluateSupplyChainSuppression(p0 SupplyChainImpactFinding, p1 []scsuppress.VulnerabilitySuppression, p2 time.Time) SupplyChainSuppressionDecision {
	return scsuppress.EvaluateSupplyChainSuppression(p0, p1, p2)
}

// ExtractAssetKeys re-exports scevidence.ExtractAssetKeys for supply-chain impact callers.
var ExtractAssetKeys = scevidence.ExtractAssetKeys

// ExtractVulnCatalogKeys re-exports scevidence.ExtractVulnCatalogKeys for supply-chain impact callers.
var ExtractVulnCatalogKeys = scevidence.ExtractVulnCatalogKeys

// ExtractVulnInvalidationCVEIDs forwards to evidence.ExtractVulnInvalidationCVEIDs for supply-chain impact callers.
func ExtractVulnInvalidationCVEIDs(p0 []facts.Envelope) []string {
	return scevidence.ExtractVulnInvalidationCVEIDs(p0)
}

// FanOutStampJSON re-exports scfanout.FanOutStampJSON for supply-chain impact callers.
var FanOutStampJSON = scfanout.FanOutStampJSON

// FirstSeenClaimsForRows forwards to writer.FirstSeenClaimsForRows for supply-chain impact callers.
func FirstSeenClaimsForRows(p0 []factwrite.VersionedRow, p1 []string) []SupplyChainImpactFirstSeenClaim {
	return scwriter.FirstSeenClaimsForRows(p0, p1)
}

// HolderKeyRanges forwards to fanout.HolderKeyRanges for supply-chain impact callers.
func HolderKeyRanges() []HolderKeyRange {
	return scfanout.HolderKeyRanges()
}

// InstalledOSPackageSourceKey forwards to version.InstalledOSPackageSourceKey for supply-chain impact callers.
func InstalledOSPackageSourceKey(p0 string, p1 string) string {
	return scversion.InstalledOSPackageSourceKey(p0, p1)
}

// IntentCarriesFanOutDebt forwards to fanout.IntentCarriesFanOutDebt for supply-chain impact callers.
func IntentCarriesFanOutDebt(p0 reducercontract.Intent) bool {
	return scfanout.IntentCarriesFanOutDebt(p0)
}

// IsAssetDirtyTriggerScope re-exports scevidence.IsAssetDirtyTriggerScope for supply-chain impact callers.
var IsAssetDirtyTriggerScope = scevidence.IsAssetDirtyTriggerScope

// IsNonDerivedScannerWorkerScope re-exports scevidence.IsNonDerivedScannerWorkerScope for supply-chain impact callers.
var IsNonDerivedScannerWorkerScope = scevidence.IsNonDerivedScannerWorkerScope

// IsSuppressionInvalidationScope re-exports scfanout.IsSuppressionInvalidationScope for supply-chain impact callers.
var IsSuppressionInvalidationScope = scfanout.IsSuppressionInvalidationScope

// MarshalImpactPublicationSetDocument re-exports scwriter.MarshalImpactPublicationSetDocument for supply-chain impact callers.
var MarshalImpactPublicationSetDocument = scwriter.MarshalImpactPublicationSetDocument

// NewFileReachabilityFold forwards to reach.NewFileReachabilityFold for supply-chain impact callers.
func NewFileReachabilityFold(p0 []facts.Envelope) *FileReachabilityFold {
	return screach.NewFileReachabilityFold(p0)
}

// ParsePublishInstant forwards to advisory.ParsePublishInstant for supply-chain impact callers.
func ParsePublishInstant(p0 string) (time.Time, bool) {
	return scadvisory.ParsePublishInstant(p0)
}

// PublishLatencyBudgetForSource forwards to writer.PublishLatencyBudgetForSource for supply-chain impact callers.
func PublishLatencyBudgetForSource(p0 string) PublishLatencyBudget {
	return scwriter.PublishLatencyBudgetForSource(p0)
}

// ResolveAssetOwnerScopeID forwards to evidence.ResolveAssetOwnerScopeID for supply-chain impact callers.
func ResolveAssetOwnerScopeID(p0 string, p1 string) string {
	return scevidence.ResolveAssetOwnerScopeID(p0, p1)
}

// ResolveFirstSeenOffer re-exports scwriter.ResolveFirstSeenOffer for supply-chain impact callers.
var ResolveFirstSeenOffer = scwriter.ResolveFirstSeenOffer

// RetryableFanOutError re-exports scfinding.RetryableFanOutError for supply-chain impact callers.
var RetryableFanOutError = scfinding.RetryableFanOutError

// ScopedPassCVEIDs forwards to fanout.ScopedPassCVEIDs for supply-chain impact callers.
func ScopedPassCVEIDs(p0 reducercontract.Intent) []string {
	return scfanout.ScopedPassCVEIDs(p0)
}

// StampPrebuiltFindingPayloads forwards to writer.StampPrebuiltFindingPayloads for supply-chain impact callers.
func StampPrebuiltFindingPayloads(p0 []factwrite.VersionedRow, p1 map[string]FirstSeenStamp) error {
	return scwriter.StampPrebuiltFindingPayloads(p0, p1)
}

// SupplyChainImpactConflictDomainKey forwards to writer.SupplyChainImpactConflictDomainKey for supply-chain impact callers.
func SupplyChainImpactConflictDomainKey(p0 string, p1 string) string {
	return scwriter.SupplyChainImpactConflictDomainKey(p0, p1)
}

// SupplyChainImpactGoEvidenceEpilogueViolation forwards to writer.SupplyChainImpactGoEvidenceEpilogueViolation for supply-chain impact callers.
func SupplyChainImpactGoEvidenceEpilogueViolation(p0 []string, p1 string) string {
	return scwriter.SupplyChainImpactGoEvidenceEpilogueViolation(p0, p1)
}

// SupplyChainImpactPreLockStatementViolation forwards to writer.SupplyChainImpactPreLockStatementViolation for supply-chain impact callers.
func SupplyChainImpactPreLockStatementViolation(p0 string) string {
	return scwriter.SupplyChainImpactPreLockStatementViolation(p0)
}

// SupplyChainSuppressionHiddenStates re-exports scsuppress.SupplyChainSuppressionHiddenStates for supply-chain impact callers.
var SupplyChainSuppressionHiddenStates = scsuppress.SupplyChainSuppressionHiddenStates

// SupplyChainSuppressionStateIsHidden forwards to suppress.SupplyChainSuppressionStateIsHidden for supply-chain impact callers.
func SupplyChainSuppressionStateIsHidden(p0 SupplyChainSuppressionState) bool {
	return scsuppress.SupplyChainSuppressionStateIsHidden(p0)
}

// SupplyChainSuppressionStates forwards to suppress.SupplyChainSuppressionStates for supply-chain impact callers.
func SupplyChainSuppressionStates() []SupplyChainSuppressionState {
	return scsuppress.SupplyChainSuppressionStates()
}

// ValidDetectionProfile forwards to finding.ValidDetectionProfile for supply-chain impact callers.
func ValidDetectionProfile(p0 string) bool {
	return scfinding.ValidDetectionProfile(p0)
}

// WriteSupplyChainImpactFindingRows forwards to writer.WriteSupplyChainImpactFindingRows for supply-chain impact callers.
func WriteSupplyChainImpactFindingRows(p0 context.Context, p1 SupplyChainImpactTx, p2 []factwrite.VersionedRow, p3 *scwriter.SupplyChainImpactTxStatementTimings) error {
	return scwriter.WriteSupplyChainImpactFindingRows(p0, p1, p2, p3)
}

func supplyChainConsumptionFromEnvelope(envelope facts.Envelope) (supplychainmodel.PackageConsumption, error) {
	return scevaluate.SupplyChainConsumptionFromEnvelope(envelope)
}
