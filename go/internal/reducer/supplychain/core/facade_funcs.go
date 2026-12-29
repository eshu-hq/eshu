// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scevidence "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfanout "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	scsuppress "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	scwinners "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// AppendEvidenceFactIDs forwards to reach.AppendEvidenceFactIDs for supply-chain impact callers.
func AppendEvidenceFactIDs(p0 []string, p1 facts.Envelope) []string {
	return screach.AppendEvidenceFactIDs(p0, p1)
}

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

// CapFanOutStampCVEIDs forwards to fanout.CapFanOutStampCVEIDs for supply-chain impact callers.
func CapFanOutStampCVEIDs(p0 []string) []string {
	return scfanout.CapFanOutStampCVEIDs(p0)
}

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

// DecodeTypedFileEnvelope forwards to reach.DecodeTypedFileEnvelope for supply-chain impact callers.
func DecodeTypedFileEnvelope(p0 []byte, p1 string, p2 string, p3 bool) (facts.Envelope, error) {
	return screach.DecodeTypedFileEnvelope(p0, p1, p2, p3)
}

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

// ExtractAssetKeys forwards to evidence.ExtractAssetKeys for supply-chain impact callers.
func ExtractAssetKeys(p0 []facts.Envelope) ([]AssetDependencyKey, []AssetCPEKey) {
	return scevidence.ExtractAssetKeys(p0)
}

// ExtractVulnCatalogKeys forwards to evidence.ExtractVulnCatalogKeys for supply-chain impact callers.
func ExtractVulnCatalogKeys(p0 []facts.Envelope) ([]VulnCatalogPackageKey, []VulnCatalogCPEKey, []string) {
	return scevidence.ExtractVulnCatalogKeys(p0)
}

// ExtractVulnInvalidationCVEIDs forwards to evidence.ExtractVulnInvalidationCVEIDs for supply-chain impact callers.
func ExtractVulnInvalidationCVEIDs(p0 []facts.Envelope) []string {
	return scevidence.ExtractVulnInvalidationCVEIDs(p0)
}

// FanOutStampJSON forwards to fanout.FanOutStampJSON for supply-chain impact callers.
func FanOutStampJSON(p0 FanOutOrigin) ([]byte, error) {
	return scfanout.FanOutStampJSON(p0)
}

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

// IsAssetDirtyTriggerScope forwards to evidence.IsAssetDirtyTriggerScope for supply-chain impact callers.
func IsAssetDirtyTriggerScope(p0 string) bool {
	return scevidence.IsAssetDirtyTriggerScope(p0)
}

// IsNonDerivedScannerWorkerScope forwards to evidence.IsNonDerivedScannerWorkerScope for supply-chain impact callers.
func IsNonDerivedScannerWorkerScope(p0 string) bool {
	return scevidence.IsNonDerivedScannerWorkerScope(p0)
}

// IsSuppressionInvalidationScope forwards to fanout.IsSuppressionInvalidationScope for supply-chain impact callers.
func IsSuppressionInvalidationScope(p0 string) bool {
	return scfanout.IsSuppressionInvalidationScope(p0)
}

// MarshalImpactPublicationSetDocument forwards to writer.MarshalImpactPublicationSetDocument for supply-chain impact callers.
func MarshalImpactPublicationSetDocument(p0 ProtectedScanImpactPublicationSet) ([]byte, error) {
	return scwriter.MarshalImpactPublicationSetDocument(p0)
}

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

// ResolveFirstSeenOffer forwards to writer.ResolveFirstSeenOffer for supply-chain impact callers.
func ResolveFirstSeenOffer(p0 time.Time, p1 time.Time) time.Time {
	return scwriter.ResolveFirstSeenOffer(p0, p1)
}

// RetryableFanOutError forwards to finding.RetryableFanOutError for supply-chain impact callers.
func RetryableFanOutError(p0 error) error {
	return scfinding.RetryableFanOutError(p0)
}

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

// SupplyChainImpactGoEvidenceLockKey forwards to writer.SupplyChainImpactGoEvidenceLockKey for supply-chain impact callers.
func SupplyChainImpactGoEvidenceLockKey(p0 string) string {
	return scwriter.SupplyChainImpactGoEvidenceLockKey(p0)
}

// SupplyChainImpactPreLockStatementViolation forwards to writer.SupplyChainImpactPreLockStatementViolation for supply-chain impact callers.
func SupplyChainImpactPreLockStatementViolation(p0 string) string {
	return scwriter.SupplyChainImpactPreLockStatementViolation(p0)
}

// SupplyChainSuppressionHiddenStates forwards to suppress.SupplyChainSuppressionHiddenStates for supply-chain impact callers.
func SupplyChainSuppressionHiddenStates() []SupplyChainSuppressionState {
	return scsuppress.SupplyChainSuppressionHiddenStates()
}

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
