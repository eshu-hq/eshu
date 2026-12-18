// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SupplyChainImpactFactFilter bounds active evidence loading for one impact
// reducer intent.
type SupplyChainImpactFactFilter struct {
	PackageIDs []string
	// SeedPackageIDs carries the affected_package package_ids of seed
	// vulnerabilities only (#11097). The storage reader binds it to consumer,
	// anchor, and suppression probes alongside PackageIDs, while
	// affected_package_package_id and foreign_key_guard bind PackageIDs alone,
	// so a seeded vulnerability discovers its consumers without pulling
	// unrelated vulnerabilities sharing the package. Nil/empty keeps the prior
	// semantics.
	SeedPackageIDs []string
	PURLs          []string
	// SeedPURLs is the PURL twin of SeedPackageIDs (#11097): bound alongside
	// PURLs for consumer, SBOM, version, and suppression probes, excluded from
	// affected_package_purl and foreign_key_guard.
	SeedPURLs []string
	CVEIDs    []string
	// UpstreamCVEIDs is the CVE ids loaded distro records name in their upstream
	// lists (#9914). They load only the KEV and EPSS facts and the suppressions for
	// those CVEs, never their cve, affected_package or affected_product facts, so
	// an OS finding takes severity only from the record that decided it until the
	// full widening is measured. The arm a CVE takes depends on the loaded set, not
	// on arrival order or the fact that triggered the pass: a CVE with any loaded
	// CVE-keyed fact is in CVEIDs, and one named only by an upstream list is here.
	UpstreamCVEIDs []string
	// AliasIDs is the advisory ids loaded vulnerability.cve records name in
	// their typed aliases lists (#10407). Unlike the upstream arm, alias ids
	// load the full vulnerability.cve facts (identity, status, and edges)
	// for those ids: the until-stable loop iterates them to a fixed point so
	// the grouping pass computes over a closed alias graph. The aliased
	// record's affected_package facts load through the existing package and
	// CVE arms when its CVE key enters the filter on the next round,
	// mirroring the upstream signal arm's discipline (#9994).
	AliasIDs []string
	// AdvisoryIDs binds both the top-level exact-match predicate and the
	// normalized suppression-scope predicate. It is populated alongside
	// CVEIDs because supplyChainCVEID prefers cve_id over advisory_id when
	// both are present.
	AdvisoryIDs     []string
	SubjectDigests  []string
	DocumentIDs     []string
	ProductCriteria []string
	// SeedProductCriteria carries the affected_product criteria of seed-CVE
	// rows only (#11087). The storage reader binds it to the
	// sbom_component_cpe probe alongside ProductCriteria, while the
	// affected_product_criteria probe binds ProductCriteria alone, so a
	// seeded CVE's criteria still discover in-scope components (hop B)
	// without letting a transitive row's criteria pull another CVE's
	// product rows (hop >= 2). Nil/empty keeps the production semantic:
	// ProductCriteria drives both probes, exactly as derived.
	SeedProductCriteria []string
	RepositoryIDs       []string
	FileRepositoryIDs   []string
	ImageRefs           []string
	// FileFold, when set, asks the loader to fold the parser file envelopes it
	// resolves into the fold instead of returning them, so their decoded
	// payloads are not retained for the pass (#9781). A loader that ignores it
	// returns the envelopes and the pass reads them as before. The fold is
	// pass-local state, set per load by the handler and never part of the
	// filter's identity.
	FileFold *FileReachabilityFold
	// PayloadBytesLimit, when positive, is how many raw payload bytes this call
	// may keep decoded before the loader stops fetching more payload pages. The
	// handler sets it to what is left of the pass's byte budget, so the first
	// round, which carries the heaviest branches, is bounded page by page rather
	// than after the load returns (#9781). The page that crosses the limit is
	// kept and the loader returns what it has; the pass is then partial under
	// the evidence_budget cause. Zero means unlimited.
	PayloadBytesLimit int64
	// AssetOwnedOnly restricts active evidence loading to own/attached asset
	// evidence so fleet-wide foreign consumer branches do not consume budget
	// during asset-owned evaluation (#11943 Stage 2B-1).
	AssetOwnedOnly bool
	// OwnerScopeID identifies the owning asset scope when AssetOwnedOnly is set.
	OwnerScopeID string
}

type activeSupplyChainImpactFactLoader interface {
	// The bool return reports that the vulnerability.suppression tail of the
	// read was bounded (#5466 P1-B, see handler_helpers.go). It must never
	// report truncated core evidence: the handler treats it as the
	// suppression-tail signal only, which does not block retraction (#7154), so
	// an implementation that bounds core evidence must not use it.
	ListActiveSupplyChainImpactFacts(context.Context, SupplyChainImpactFactFilter) ([]facts.Envelope, bool, error)
}

// SupplyChainImpactHandler publishes vulnerability impact findings without
// turning CVSS, EPSS, or KEV signals into reachability proof.
type SupplyChainImpactHandler struct {
	FactLoader  factload.FactLoader
	Writer      SupplyChainImpactWriter
	Instruments *telemetry.Instruments
	// AuthorizedEvidenceLoader supplies protected source and advisory
	// classifications before limits for every production impact intent.
	AuthorizedEvidenceLoader AuthorizedSupplyChainImpactEvidenceLoader
	// RequireAuthorizedEvidenceLoader closes the legacy static fallback when
	// this handler runs against a target-enabled production store.
	RequireAuthorizedEvidenceLoader bool
	// authorizedStaticOnly skips legacy target-specific expansion inside the protected snapshot.
	authorizedStaticOnly bool
	// authorizedStaticAdvisories are receipt-backed public facts seeded before static expansion.
	authorizedStaticAdvisories []facts.Envelope
	// Now lets tests pin the evaluation clock used for suppression
	// expiration checks. Defaults to time.Now() in UTC.
	Now func() time.Time
	// ProducerReadiness is the #5709 cross-scope correctness floor. This domain
	// reads container_image_identity output for repository anchoring and
	// ci_cd_run_correlation output for deployment context, both published by
	// scopes other than its own vulnerability-intelligence scope. An impact pass
	// that runs before those scopes activate their generations resolves neither,
	// and would otherwise write durable findings computed without that evidence
	// that no later event disturbs. When wired, such a pass defers instead.
	// Optional: nil keeps the pre-#5709 behaviour.
	ProducerReadiness crossscope.ProducerReadiness
	// ReadinessWaits is the (scope, domain) readiness-wait ledger that
	// anchors the producer-wait bound across superseding generations
	// (#6814). Nil keeps the pre-ledger per-row bound.
	ReadinessWaits crossscope.ReadinessWaitLedger
	// EvidenceBudget overrides the per-intent expansion evidence budget
	// (maxSupplyChainImpactEvidenceEnvelopesPerIntent) when positive.
	// Optional: zero keeps the default.
	EvidenceBudget int
	// EvidencePayloadBytesLimit overrides the per-intent retained payload
	// bytes budget (maxSupplyChainImpactEvidencePayloadBytesPerIntent) when
	// positive. Optional: zero keeps the default.
	EvidencePayloadBytesLimit int64
	// AdvisoryGroupAllowList exempts the named advisory ids from the
	// alias-group caps: a listed record keeps its edges past the record cap
	// and a group with a listed member id survives the group cap (#10407).
	// Optional: empty ships the pass with no exemptions.
	AdvisoryGroupAllowList []string
	// AdvisoryGroupDenyList drops the named advisory ids from alias
	// grouping: a record naming a listed id and every alias edge to a
	// listed id is dropped entirely (#10407). Optional: empty ships the
	// pass with no denials.
	AdvisoryGroupDenyList []string
	// CriteriaExpansionBound enables the #11087 provenance bound on
	// criteria->CVE transitive expansion. Nil keeps the prior unbounded
	// semantics: every vulnerable affected_product row's criteria drives
	// both the affected_product_criteria and sbom_component_cpe probes.
	// Non-nil bounds every follow-up filter so only component-origin and
	// seed-CVE product-origin criteria reach the loader, and counts the
	// suppressed transitive criteria for telemetry. Production wiring sets
	// it (defaults_additive_domains_supply_chain.go); nil is the one-line
	// rollback. The parity shim
	// (criteria_expansion_parity_test.go) is the gate that approved it.
	CriteriaExpansionBound *SupplyChainImpactCriteriaExpansionBound
	// PackageExpansionBound enables the #11097 provenance bound on
	// package->CVE transitive expansion. Nil keeps the prior unbounded
	// semantics: every affected_package row's package_id and purl drives
	// affected_package_package_id, affected_package_purl, and consumer probes.
	// Non-nil partitions PackageIDs/PURLs by direction (owned sources and
	// own-scope 1-hop OS sibling records stay on PackageIDs/PURLs; seeded
	// non-exempt advisories move to SeedPackageIDs/SeedPURLs; transitive rows
	// are suppressed and counted). Production wiring sets it separately from
	// CriteriaExpansionBound; nil is the one-line rollback.
	PackageExpansionBound *SupplyChainImpactPackageExpansionBound
	// FencingTokenIssuer supplies the per-pass fencing token (#7142). Required:
	// Handle fails closed without it, because a pass with no ordering value
	// cannot be fenced against a fresher pass.
	FencingTokenIssuer SupplyChainImpactFencingTokenIssuer
	// Logger records a cross-scope readiness deferral as its own structured
	// line. Optional: nil silences it. Worth wiring -- the deferral's failure
	// class freezes attempt_count, so the queue row alone cannot tell an
	// operator how long this consumer has been waiting.
	Logger         *slog.Logger
	ScopeRepos     handle.ScopeRepos // Nil resolves graph-wide (#5385).
	WorkloadLookup handle.Lookup     // Nil keeps legacy scopes (#5385).
	// FanOut reopens the scopes that hold stale copies of the CVEs this pass
	// changed (#9695). Optional: nil keeps the pre-fan-out behavior.
	FanOut SupplyChainImpactFanOut
	// AssetDirtyTriggers records coalesced dark/shadow asset dirty triggers
	// from vuln-intel:// fan-out passes (#11943 Stage 1). Optional: nil disables
	// shadow trigger recording.
	AssetDirtyTriggers SupplyChainImpactAssetDirtyTriggerEnqueuer
	// CatalogAssetIndex backs Stage 2B-1 normalized catalog/asset index sync,
	// set-based invalidation, asset-owned evaluation, and fail-closed cutover
	// readiness (#11943 Stage 2B-1). Optional: nil keeps legacy mode.
	CatalogAssetIndex           SupplyChainImpactCatalogAssetIndexPort
	AssetIndexBackfillEnabled   bool
	AssetOwnedEvaluationEnabled bool
	VulnIntelCutoverEnabled     bool
	// GroupProjectionEnqueuer admits one advisory_group_projection intent
	// per advisory group this pass touched (#10411), after the commit and
	// before the fan-out. Optional in tests: nil enqueues no projections.
	GroupProjectionEnqueuer SupplyChainAdvisoryGroupProjectionEnqueuer
	// Tracer wraps the fan-out in one span. Optional.
	Tracer trace.Tracer
	// AttachmentReadiness is the #11105 same-generation sibling wait: a pass
	// defers, without spending an attempt, while its own scope generation's
	// sbom_attestation_attachment work is in flight. Optional: nil keeps the
	// pre-#11105 behavior, where such a pass ran without the attachment.
	AttachmentReadiness SBOMAttachmentReadiness
}

// checkSupplyChainImpactIntent rejects an intent the handler cannot run
// before it spends any work: the wrong domain, or missing loader, writer, or
// fencing token issuer wiring.
func (h SupplyChainImpactHandler) checkSupplyChainImpactIntent(intent reducercontract.Intent) error {
	if intent.Domain != reducercontract.DomainSupplyChainImpact {
		return fmt.Errorf("supply_chain_impact handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil && h.AuthorizedEvidenceLoader == nil {
		return fmt.Errorf("supply chain impact evidence loader is required")
	}
	if h.Writer == nil {
		return fmt.Errorf("supply chain impact writer is required")
	}
	if h.FencingTokenIssuer == nil {
		return fmt.Errorf("supply chain impact fencing token issuer is required")
	}
	return nil
}

// Handle executes one supply-chain impact reducer intent.
func (h SupplyChainImpactHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	totalStarted := time.Now()

	if err := h.checkSupplyChainImpactIntent(intent); err != nil {
		return reducercontract.Result{}, err
	}
	if result, handled, err := h.beforeEvidenceLoad(ctx, intent); handled {
		return result, err // #9874 manifest marker, Stage 2B-1 gate/cutover, or #11105 attachment wait.
	}
	h.recordImpactEvaluationMode(ctx, intent)

	// Issued BEFORE the evidence load, never at write-commit time: the token
	// orders passes by when they began reading evidence, so a pass that read its
	// evidence and then stalled cannot publish over a later one (#7142, see
	// SupplyChainImpactFencingTokenIssuer for what it does not order). A pass the
	// readiness floor defers below burns a value, a harmless sequence gap.
	fencingToken, err := h.FencingTokenIssuer.NextSupplyChainImpactFencingToken(ctx)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("issue supply chain impact fencing token: %w", err)
	}

	loaded, timing, err := h.loadSupplyChainImpactEvidence(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inFlightAtLoad := h.readInFlightAtLoadEnd(ctx, intent, fanOutCause(loaded.scopeFactKinds)) // #10972 D4b set A: after the load, before the writer
	h.emitScopedPassSignals(ctx, intent, loaded)
	envelopes := loaded.envelopes

	phaseStarted := time.Now()
	findings, quarantinedVulnerabilityFacts, buildStats, err := buildAuthorizedSupplyChainImpactFindingsAt(loaded, h.evaluationNow())
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, fmt.Errorf("build supply chain impact findings: %w", err)
	}
	if loaded.truncation.partial() {
		findings = markSupplyChainImpactFindingsActiveExpansionTruncated(findings)
	}
	timing.buildFindingsDuration = time.Since(phaseStarted)

	phaseStarted = time.Now()
	suppressionEnvelopes := envelopes
	if loaded.asAuthorized != nil {
		suppressionEnvelopes = loaded.asAuthorized.SuppressionEnvelopes
	}
	suppressions, quarantinedSuppressions, err := BuildVulnerabilitySuppressions(suppressionEnvelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("build vulnerability suppressions: %w", err)
	}
	quarantinedVulnerabilityFacts = append(quarantinedVulnerabilityFacts, quarantinedSuppressions...)
	if loaded.suppressionEvidenceTruncated {
		// Selection is newest AuthoredAt and then SuppressionID across the
		// complete adjacent candidate set. A bounded prefix cannot prove its
		// retained winner is globally preferred, so discard every candidate
		// and keep findings visible rather than persist a false audit winner.
		suppressions = nil
	}
	suppressions, err = h.resolveSuppressionWorkloads(ctx, intent, suppressions)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("resolve suppression workload scopes: %w", err)
	}
	// Per-fact isolation: a malformed vulnerability or suppression fact is
	// quarantined as a visible input_invalid dead-letter while valid facts
	// still contribute to findings and suppression decisions.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx,
		h.Instruments,
		reducercontract.DomainSupplyChainImpact,
		intent.ScopeID,
		intent.GenerationID,
		quarantinedVulnerabilityFacts,
	)
	applySupplyChainImpactSuppressions(findings, suppressions, h.evaluationNow())
	counts := supplyChainImpactCounts(findings)
	suppressionCounts := supplyChainSuppressionCounts(findings)
	remediationCounts := supplyChainRemediationCounts(findings)
	timing.evaluateSuppressionsDuration = time.Since(phaseStarted)
	emitAnchorProbe6702(ctx, h.Logger, intent, loaded.floorArmed, loaded.crossScopeProducerDelta, false, envelopes, findings)

	phaseStarted = time.Now()
	write := h.impactWrite(intent, findings, loaded, fencingToken)
	writeResult, err := h.writeFindingsWithSuppressionDiff(ctx, intent, loaded, write)
	if err != nil {
		h.emitWriteSuperseded(ctx, intent, fencingToken, err)
		return reducercontract.Result{}, err
	}
	timing.writeFindingsDuration = time.Since(phaseStarted)

	// The AdvisoryGroup projection reconciles from committed winners, in
	// its own domain, never inside this per-scope pass (#10411). It runs
	// BEFORE the holder fan-out on purpose: the fan-out clears the owed
	// marker this attempt's writer transaction recorded, and a failed
	// enqueue must abort the pass while that marker still stands, so the
	// retry is an owed rerun whose writer re-derives the scope's recovery
	// groups and enqueues them. Enqueueing after the clear would lose the
	// touch on failure: the retry would not be owed, and the digest-equal
	// rewrite reports no touched groups.
	if err := h.enqueueAdvisoryGroupProjections(ctx, intent, writeResult); err != nil {
		return reducercontract.Result{}, err
	}
	// After the writer commit and before the queue acknowledgement (Handle
	// returns first): reopen the scopes that hold stale copies of what this pass
	// changed. Under active Stage 2B cutover, owned asset scopes own their own
	// findings exclusively and skip legacy FindHolderScopes fan-out.
	fanOut, err := h.postWriteFanOutAndInvalidate(ctx, intent, loaded, envelopes, writeResult, fencingToken, inFlightAtLoad)
	if err != nil {
		return reducercontract.Result{}, err
	}

	phaseStarted = time.Now()
	h.emitHandlePostWriteCounters(ctx, intent, findings, counts, suppressionCounts, remediationCounts, loaded, writeResult.FactsRetracted)
	timing.emitCountersDuration = time.Since(phaseStarted)
	timing.totalDuration = time.Since(totalStarted)

	evidenceSummary := supplyChainImpactSummary(len(findings), counts, suppressionCounts, writeResult.CanonicalWrites)
	if loaded.truncation.partial() {
		evidenceSummary += " active_evidence_truncated=true"
	}
	if loaded.truncation.suppressionTail {
		evidenceSummary += " suppression_evidence_truncated=true"
	}
	subSignals := supplyChainImpactDiagnosticSignals(
		loaded.scopeFacts,
		loaded.repositoryFacts,
		loaded.manifestDependencyFacts,
		loaded.activeEvidenceFacts,
		loaded.osPackageAdvisoryFacts,
		loaded.osPackageAdvisoryTargetsSkipped,
		loaded.scannerAnalysisScopeFacts,
		loaded.resolvedDigestEvidenceFacts,
		loaded.ssmHostFacts,
		loaded.ssmHostTargetsSkipped,
		loaded.pythonReachabilityFacts,
		loaded.jvmReachabilityFactCount,
		loaded.goReachabilityFacts,
		loaded.postSecurityAlertScopeFacts,
		loaded.securityAlertScopingApplied,
		loaded.securityAlertScopedOutFacts,
		len(findings),
		loaded.truncation.partial(),
		writeResult.FactsWritten,
	)
	subSignals["evidence_truncated_rounds"] = boolSignal(loaded.truncation.rounds)
	subSignals["evidence_truncated_budget"] = boolSignal(loaded.truncation.budget)
	subSignals["evidence_truncated_manifest_refused"] = boolSignal(loaded.truncation.manifestRefused)
	subSignals["suppression_evidence_truncated"] = boolSignal(loaded.truncation.suppressionTail)
	subSignals["scope_files_delegated"] = boolSignal(loaded.scopeFilesDelegated)
	subSignals["python_reachability_files_folded"] = float64(loaded.pythonReachabilityFacts)
	mergeScopedPassSubSignals(subSignals, loaded)
	mergeExpansionBoundSubSignals(subSignals, loaded)
	subSignals["python_reachability_payload_bytes_folded"] = float64(loaded.pythonReachabilityPayloadBytes)
	subSignals["evidence_envelopes"] = float64(loaded.evidenceEnvelopeCount())
	subSignals["evidence_expansion_envelopes"] = float64(loaded.expansionEnvelopes)
	h.addHeadroomSubSignals(subSignals, loaded)
	subSignals[advisoryRetractedFindingsSubSignal] = float64(supplyChainAdvisoryRetractedCount(findings))
	for key, value := range factdecode.InputInvalidSubSignals(inputInvalidCount) {
		subSignals[key] = value
	}
	writeResult.mergeSubSignals(subSignals)
	fanOut.mergeSubSignals(subSignals)
	// The re-key carry tally rides the same sub-signals: what a merge or
	// split carried through member anchors, and what a split orphaned, so
	// the wave's suppression coverage is visible per pass (#10408).
	carry := countSuppressionCarry(suppressions, findings, writeResult.TouchedGroupIDs, writeResult.ChangedCVEIDs, h.evaluationNow())
	subSignals[suppressionCarriedViaMemberSubSignal] = float64(carry.carried)
	subSignals[suppressionOrphanedBySplitSubSignal] = float64(carry.orphaned)
	// The re-key wave's closed outcome and magnitudes ride the same pass:
	// one counter add with the outcome label, magnitudes as sub-signals
	// (#10408 D6, rekey_signals.go). Silent on a pass with no identity
	// change, unless it dropped suppression coverage (split).
	h.emitRekey(ctx, writeResult, carry, subSignals)
	h.recordBuildStats(ctx, buildStats, subSignals)
	subDurations := supplyChainImpactSubDurations(timing)
	loaded.activeEvidence.mergeInto(subSignals, subDurations)
	return reducercontract.Result{
		IntentID:           intent.IntentID,
		Domain:             reducercontract.DomainSupplyChainImpact,
		Status:             reducercontract.ResultStatusSucceeded,
		EvidenceSummary:    evidenceSummary,
		CanonicalWrites:    writeResult.CanonicalWrites,
		SubDurations:       subDurations,
		SubSignals:         subSignals,
		CrossScopeInterest: supplyChainImpactCrossScopeInterest(intent, loaded),
	}, nil
}

// impactWrite assembles the writer input for one pass: the findings, the
// truncation flag, the fencing token, the fan-out recovery and owed seams
// (#9695), and the protected scan publication witnesses when the evidence load
// was authorized.
func (h SupplyChainImpactHandler) impactWrite(
	intent reducercontract.Intent,
	findings []SupplyChainImpactFinding,
	loaded supplyChainImpactLoadedEvidence,
	fencingToken int64,
) SupplyChainImpactWrite {
	write := SupplyChainImpactWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Findings:     findings,
		// A load truncated for a cause that can change a finding's identity
		// is not the complete finding set, so the writer must not retract
		// rows it did not reach (#6831). A suppression-tail truncation does
		// not qualify: suppression is not part of a finding's identity, so
		// such a pass still converges (#7154).
		PartialEvidence: loaded.truncation.partial(),
		// A scoped evidence load re-derives the stamp only, so the writer
		// publishes and retracts inside the stamp (#9779).
		ScopedCVEIDs:   scopedWriteCVEIDs(loaded),
		PartialCauses:  loaded.truncation.causes(),
		GoEvidence:     loaded.goEvidence,
		ScopeFactKinds: loaded.scopeFactKinds,
		FencingToken:   fencingToken,
		Recovery:       fanOutOwed(intent) && len(fanOutRemaining(intent)) == 0,
		Owed:           h.owedRecorder(intent),
	}
	if loaded.asAuthorized != nil {
		write.ScanPublications = loaded.asAuthorized.ScanPublications
		write.StaticAdvisoryEvidence = loaded.asAuthorized.StaticAdvisoryEvidence
		write.StaticNonAdvisoryEvidenceFactIDs = loaded.asAuthorized.StaticNonAdvisoryEvidenceFactIDs
		write.ProtectedCompleteSet = true
	}
	return write
}

// applySupplyChainImpactSuppressions evaluates per-finding suppressions at one
// instant. A target-bound finding keeps the static view: no target-bound
// suppression authority is loaded yet, so it evaluates against no
// suppressions rather than a static scope rule.
func applySupplyChainImpactSuppressions(findings []SupplyChainImpactFinding, suppressions []vulnerabilitySuppression, now time.Time) {
	// One index for the pass (#10409 D2): each finding evaluates only the
	// suppressions that can be adjacent to it.
	index := newSuppressionIndex(suppressions)
	for i := range findings {
		if findings[i].ScanTargetID != "" {
			findings[i].Suppression = EvaluateSupplyChainSuppression(findings[i], nil, now)
			continue
		}
		findings[i].Suppression = EvaluateSupplyChainSuppression(findings[i], index.candidates(findings[i]), now)
	}
}
