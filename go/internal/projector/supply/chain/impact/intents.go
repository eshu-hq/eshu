// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// candidateFactKinds are the fact kinds triggerFact ever returns true for.
var candidateFactKinds = []string{
	chain.VulnerabilityCVEFactKind,
	chain.VulnerabilityAffectedPackageFactKind,
	chain.VulnerabilityEPSSScoreFactKind,
	chain.VulnerabilityKnownExploitedFactKind,
	chain.VulnerabilitySuppressionFactKind,
	facts.SecurityAlertRepositoryAlertFactKind,
	chain.PackageRegistryPackageFactKind,
	chain.SBOMComponentFactKind,
	chain.SBOMDocumentFactKind,
	chain.OCIImageManifestFactKind,
	chain.OCIImageIndexFactKind,
	chain.OCIImageTagObservationFactKind,
	chain.OCIImageReferrerFactKind,
	facts.RuntimeDeclarationVersionFactKind,
	cloud.SSMHostApplicationFactKind,
	cloud.SSMHostPlatformFactKind,
}

// BuildSupplyChainImpactReducerIntent enqueues one supply_chain_impact
// reducer intent per scope generation that observed vulnerability
// intelligence, a provider security alert, package-registry identity, an
// SBOM component or parseable SBOM document, or OCI manifest/index/tag/referrer
// evidence. Any other git generation gets one manifest marker intent instead
// (#9874, see manifest_trigger.go), and an SBOM scope generation that removes
// its SBOM evidence cleanly (completely empty or clean attestation-only with
// no scan-failure signals) raises a retracting pass (#11689) so removed SBOM
// documents retract prior findings and reopen foreign holders. The reducer
// owns the cross-source vulnerability-to-package-to-deployment join; this
// package only selects the trigger fact, a short human-readable reason, and
// the source-system label.
func BuildSupplyChainImpactReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	// #10077: a go-reachability:// generation raises its own pass so a
	// successor (or a trusted no_go_modules retraction) re-derives the
	// findings through ChangedCVEIDs fan-out. The trigger is the scope id
	// form, not the fact kinds alone, so a warning-only generation also
	// raises a pass. Anything unanchored falls through to the shared path.
	if _, ok := scannercomponent.ParseGoReachabilityScopeID(scopeID); ok {
		if intent, ok := buildGoReachabilityIntent(scopeID, generationID, lookup); ok {
			return intent, true
		}
	}
	envelope, ok := lookup.FirstAcrossKinds(triggerFact, candidateFactKinds...)
	if !ok {
		if intent, ok := buildNonDerivedScannerWorkerIntent(scopeID, generationID, lookup); ok {
			return intent, true
		}
		if intent, ok := buildManifestDependencyIntent(scopeID, generationID, lookup); ok {
			return intent, true
		}
		return buildSBOMRemovalRetractionIntent(scopeID, generationID, lookup)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSupplyChainImpact,
		EntityKey:    "supply_chain_impact:" + scopeID,
		Reason:       reason(envelope),
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

func triggerFact(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case chain.VulnerabilityCVEFactKind,
		chain.VulnerabilityAffectedPackageFactKind,
		chain.VulnerabilityEPSSScoreFactKind,
		chain.VulnerabilityKnownExploitedFactKind,
		chain.VulnerabilitySuppressionFactKind,
		facts.SecurityAlertRepositoryAlertFactKind,
		chain.PackageRegistryPackageFactKind,
		chain.SBOMComponentFactKind,
		chain.OCIImageManifestFactKind,
		chain.OCIImageIndexFactKind,
		chain.OCIImageTagObservationFactKind,
		chain.OCIImageReferrerFactKind,
		facts.RuntimeDeclarationVersionFactKind,
		cloud.SSMHostApplicationFactKind,
		cloud.SSMHostPlatformFactKind:
		return true
	case chain.SBOMDocumentFactKind:
		return !isUnparseableParseStatus(envelope.Payload)
	default:
		return false
	}
}

// goReachabilityFactKinds are the fact kinds a go-reachability://
// generation anchors its supply_chain_impact pass on: the two govulncheck
// evidence kinds for a successor, and vulnerability.warning so a trusted
// no_go_modules generation (warning only, no Go facts) raises the pass that
// retracts the previous generation's copies (#10077). The retraction kind
// is vulnerability.warning: the planner's retraction fixture
// (TestListGoModuleRepositoriesDropsRepositoryAfterRetractionLive) seeds the
// post-retraction active generation holding exactly that kind.
// scanner_worker.warning is deliberately absent: it models transient scan
// failures (analysis_failed, toolchain_unsupported) and a failed analysis
// must not retract a prior run's evidence, so that kind never anchors a
// pass whatever payload it carries.
var goReachabilityFactKinds = []string{
	chain.VulnerabilityGoModuleEvidenceFactKind,
	chain.VulnerabilityGoCallReachabilityFactKind,
	chain.VulnerabilityWarningFactKind,
}

// goReachabilityReason is the human-readable reason of a Go-evidence
// go-reachability:// pass.
const goReachabilityReason = "go reachability evidence observed"

// goReachabilityWarningReason is the human-readable reason of a
// warning-anchored go-reachability:// pass. It differs from the evidence
// reason on purpose: a warning-only pass observed no evidence, and the
// reason is how operators tell a retraction from a finding-bearing pass.
const goReachabilityWarningReason = "go reachability warning observed"

// buildGoReachabilityIntent returns the supply_chain_impact intent for a
// go-reachability:// generation anchored on its earliest Go evidence or
// warning fact, or false when the generation holds neither. The entity key
// matches the shared supply_chain_impact:<scope> form so the pass writes
// its copies under the Go generation and the writer reports their CVE ids
// for holder fan-out.
func buildGoReachabilityIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(goReachabilityTriggerFact, goReachabilityFactKinds...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	reason := goReachabilityReason
	if envelope.FactKind == chain.VulnerabilityWarningFactKind {
		reason = goReachabilityWarningReason
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSupplyChainImpact,
		EntityKey:    "supply_chain_impact:" + scopeID,
		Reason:       reason,
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// goReachabilityTriggerFact reports whether envelope anchors a
// go-reachability:// pass. The kind list already restricts the lookup to
// the three anchor kinds; the predicate keeps the FirstAcrossKinds shape
// the other triggers use.
func goReachabilityTriggerFact(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case chain.VulnerabilityGoModuleEvidenceFactKind,
		chain.VulnerabilityGoCallReachabilityFactKind,
		chain.VulnerabilityWarningFactKind:
		return true
	default:
		return false
	}
}

func reason(envelope facts.Envelope) string {
	if envelope.FactKind == facts.SecurityAlertRepositoryAlertFactKind {
		return "provider security alert evidence observed"
	}
	if envelope.FactKind == chain.PackageRegistryPackageFactKind {
		return "package registry identity observed"
	}
	if envelope.FactKind == chain.SBOMComponentFactKind {
		return "SBOM package evidence observed"
	}
	if envelope.FactKind == chain.SBOMDocumentFactKind {
		return "SBOM document evidence observed"
	}
	if envelope.FactKind == chain.VulnerabilitySuppressionFactKind {
		return "vulnerability suppression evidence observed"
	}
	if envelope.FactKind == facts.RuntimeDeclarationVersionFactKind {
		return "runtime declaration version evidence observed"
	}
	switch envelope.FactKind {
	case cloud.SSMHostApplicationFactKind, cloud.SSMHostPlatformFactKind:
		return "SSM host inventory evidence observed"
	case chain.OCIImageManifestFactKind,
		chain.OCIImageIndexFactKind,
		chain.OCIImageTagObservationFactKind,
		chain.OCIImageReferrerFactKind:
		return "OCI image subject evidence observed"
	}
	return "supply-chain vulnerability evidence observed"
}

// sbomEmptyRetractionReason is the human-readable reason for an empty SBOM
// scope generation that raises a retracting supply_chain_impact pass (#11689).
const sbomEmptyRetractionReason = "SBOM scope empty generation retraction"

// sbomAttestationOnlyRetractionReason is the human-readable reason when a
// mixed sbom_attestation scope removes its SBOM facts cleanly while retaining
// attestation facts (#11689).
const sbomAttestationOnlyRetractionReason = "SBOM scope attestation-only retraction check"

var sbomAttestationRetractionKinds = []string{
	chain.AttestationStatementFactKind,
	chain.AttestationSLSAProvenanceFactKind,
	chain.AttestationSignatureVerificationFactKind,
}

// isUnparseableParseStatus matches the unparseable parse_status vocabulary in
// go/internal/reducer/sbomattest/sbom_attestation_attachment_classify.go.
// Reads only the already-decoded payload map; no JSON decoding occurs.
func isUnparseableParseStatus(payload map[string]any) bool {
	switch strings.ToLower(payloadString(payload, "parse_status")) {
	case "unparseable", "parse_failed", "malformed", "invalid":
		return true
	default:
		return false
	}
}

func isUnparseableEnvelope(envelope facts.Envelope) bool {
	return isUnparseableParseStatus(envelope.Payload)
}

func acceptAnyEnvelope(facts.Envelope) bool { return true }

// hasSBOMScanFailureSignal reports whether the generation carries an SBOM or
// scanner-worker warning or an unparseable SBOM/attestation envelope.
func hasSBOMScanFailureSignal(lookup projectorintent.FactLookup) bool {
	if _, ok := lookup.FirstOfKind(chain.SBOMWarningFactKind); ok {
		return true
	}
	if _, ok := lookup.FirstOfKind(facts.ScannerWorkerWarningFactKind); ok {
		return true
	}
	if _, ok := lookup.FirstOfKindMatching(chain.SBOMDocumentFactKind, isUnparseableEnvelope); ok {
		return true
	}
	if _, ok := lookup.FirstOfKindMatching(chain.AttestationStatementFactKind, isUnparseableEnvelope); ok {
		return true
	}
	return false
}

// isSBOMScopeID reports whether scopeID names an SBOM/attestation scope.
func isSBOMScopeID(scopeID string) bool {
	trimmed := strings.TrimSpace(scopeID)
	return strings.HasPrefix(trimmed, "sbom://") ||
		strings.HasPrefix(trimmed, string(scope.CollectorSBOMAttestation)+":") ||
		strings.HasPrefix(trimmed, "sbom-attestation:")
}

const scannerWorkerOSPackageReason = "scanner worker OS package evidence observed"

var nonDerivedScannerWorkerFactKinds = []string{
	chain.VulnerabilityOSPackageFactKind,
	facts.ScannerWorkerAnalysisFactKind,
}

func isNonDerivedScannerWorkerScopeID(scopeID string) bool {
	trimmed := strings.TrimSpace(scopeID)
	if trimmed == "" || strings.HasPrefix(trimmed, "image://derived/") {
		return false
	}
	return strings.HasPrefix(trimmed, "image:") ||
		strings.HasPrefix(trimmed, "scanner-worker:") ||
		strings.HasPrefix(trimmed, "scanner_worker:")
}

// buildNonDerivedScannerWorkerIntent enqueues a supply_chain_impact pass for
// non-derived scanner_worker / image scopes carrying vulnerability.os_package
// or clean scanner_worker.analysis evidence (#11943 Stage 2B-1). Derived image
// scopes (image://derived/) are explicitly excluded and scanner_worker.warning
// never anchors or retracts a prior scan.
func buildNonDerivedScannerWorkerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if !isNonDerivedScannerWorkerScopeID(scopeID) {
		return projectorintent.ReducerIntent{}, false
	}
	envelope, ok := lookup.FirstAcrossKinds(acceptAnyEnvelope, nonDerivedScannerWorkerFactKinds...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	if _, hasOSPackage := lookup.FirstOfKind(chain.VulnerabilityOSPackageFactKind); !hasOSPackage {
		if _, hasWarning := lookup.FirstOfKind(facts.ScannerWorkerWarningFactKind); hasWarning {
			return projectorintent.ReducerIntent{}, false
		}
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSupplyChainImpact,
		EntityKey:    "supply_chain_impact:" + scopeID,
		Reason:       scannerWorkerOSPackageReason,
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// buildSBOMRemovalRetractionIntent enqueues a retracting supply_chain_impact
// pass when an SBOM scope activates a generation that cleanly removed its SBOM
// facts — either completely empty or carrying only clean attestation facts
// without any scan-failure signal (#11689). Warning-bearing or unparseable
// scans deliberately return false so transient scan failures never retract
// prior findings.
func buildSBOMRemovalRetractionIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if !isSBOMScopeID(scopeID) {
		return projectorintent.ReducerIntent{}, false
	}
	if hasSBOMScanFailureSignal(lookup) {
		return projectorintent.ReducerIntent{}, false
	}
	if lookup.Empty() {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainSupplyChainImpact,
			EntityKey:    "supply_chain_impact:" + scopeID,
			Reason:       sbomEmptyRetractionReason,
			SourceSystem: string(scope.CollectorSBOMAttestation),
		}, true
	}
	envelope, ok := lookup.FirstAcrossKinds(acceptAnyEnvelope, sbomAttestationRetractionKinds...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	sourceSystem := projectorintent.SourceSystem(envelope)
	if sourceSystem == "" {
		sourceSystem = string(scope.CollectorSBOMAttestation)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSupplyChainImpact,
		EntityKey:    "supply_chain_impact:" + scopeID,
		Reason:       sbomAttestationOnlyRetractionReason,
		FactID:       envelope.FactID,
		SourceSystem: sourceSystem,
	}, true
}
