// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// SupplyChainImpactLoadedEvidence defines a supply-chain domain type in the evidence package.
// fact counts SupplyChainImpactHandler.Handle's multi-stage evidence-loading
// pipeline produces, so the pipeline lives in its own function
// (loadSupplyChainImpactEvidence) while Handle stays focused on
// classification, suppression, and the write/emit tail.
type SupplyChainImpactLoadedEvidence struct {
	Envelopes []facts.Envelope
	// aliasGroupConfig carries the handler's advisory-group operator lists
	// plus the truncated-load kill switch into finding construction: a pass
	// whose evidence load stopped short (rounds or budget truncation) must
	// not group-key findings off a partial alias graph (#10407).
	AliasGroupConfig    advisory.SupplyChainAliasGroupConfig
	AsAuthorized        *AuthorizedSupplyChainImpactLoad
	ScopeFacts          int
	ScopeFilesDelegated bool
	// scopeFactKinds are the fact kinds of the intent's own generation (the
	// first load, before any cross-scope expansion). The holder fan-out
	// classifies its cause from them (#9878): they name what this pass's
	// generation carried, never what the expansion resolved elsewhere.
	ScopeFactKinds  []string
	RepositoryFacts int
	// goEvidence are the (go scope, generation) pairs the Go evidence load resolved
	// (#11327); the write locks and rechecks exactly these.
	GoEvidence              []writer.GoEvidenceGeneration
	ManifestDependencyFacts int
	ActiveEvidenceFacts     int
	// truncation names why a bounded load stopped short, by cause (#7154).
	// Only truncation.partial() makes the finding set incomplete.
	Truncation SupplyChainImpactTruncation
	// suppressionEvidenceTruncated is true when any bounded load stopped
	// short: a suppression candidate set that is not provably complete is
	// discarded so findings fail open.
	SuppressionEvidenceTruncated bool
	// expansionEnvelopes counts the expansion envelopes in the evidence set:
	// the static load's charged envelopes plus, on the protected-scan path, the
	// derived facts added after it.
	ExpansionEnvelopes int
	// budgetEnvelopes is what the pass charged against the per-intent evidence
	// budget (budget.used) and nothing else. The #9778 headroom gauge and the
	// evidence_budget_ratio sub-signal read it, because the protected-scan path
	// raises expansionEnvelopes with derived facts the budget never charged.
	BudgetEnvelopes int
	// budgetPayloadBytes is the raw JSON bytes the pass kept decoded, charged
	// against the retained-payload-bytes budget (#9781).
	BudgetPayloadBytes int64
	// activeEvidence is the pass's per-statement active-evidence accounting
	// (#8880), merged into the success log's sub-signals and sub-durations.
	ActiveEvidence                  SupplyChainImpactActiveEvidenceTally
	OsPackageAdvisoryFacts          int
	OsPackageAdvisoryTargetsSkipped int
	ScannerAnalysisScopeFacts       int
	ResolvedDigestEvidenceFacts     int
	SsmHostFacts                    int
	SsmHostTargetsSkipped           int
	PythonReachabilityFacts         int
	// pythonReachabilityPayloadBytes is the raw JSON bytes the Python stage
	// read and folded, dropped instead of retained (#9860). Folded bytes are
	// observed, not charged: like the #9781 active-evidence fold, folding
	// bounds memory by dropping the payloads, so only retained bytes trip
	// the byte budget.
	PythonReachabilityPayloadBytes int64
	JvmReachabilityFactCount       int
	GoReachabilityFacts            int
	PostSecurityAlertScopeFacts    int
	SecurityAlertScopingApplied    bool
	SecurityAlertScopedOutFacts    int
	// floorArmed reports whether the #5709 floor could have deferred this
	// pass: a producer-reachable initial filter on a wired seam. It is the
	// probe's H1b discriminator (unreachable initial filter means the
	// resolved-digest stage ran unprotected) and is carried here so Handle
	// and the deferral branch log the same value the load decided on.
	FloorArmed bool
	// scoped carries the #9779 re-derivation scope when this pass qualified:
	// the stamped CVEs plus the package, advisory, and upstream seeds those
	// CVEs reach. Nil runs the full pass. Handle reads it for the writer's
	// scope, the pass-mode counter, and the scoped sub-signals.
	Scoped *ScopedSupplyChainImpactScope
	// scopedFallbackOutOfStamp reports that this pass qualified for a scoped
	// re-derivation but ran full because the holder carried active finding
	// rows outside the stamp (#10415). The writer scope stays full and the
	// pass-mode counter reports the fallback, so the reap is observable at
	// 3 AM and converges to exactly what a full pass writes.
	ScopedFallbackOutOfStamp bool
	// crossScopeProducerDelta is the batch-wide cross-scope producer delta
	// across the until-stable, resolved-digest, and peer-identity stages.
	// It is the probe's H1a discriminator: a committing pass with zero
	// pinned-digest rows but a positive batch delta had its floor disarmed
	// by another finding's evidence.
	CrossScopeProducerDelta int
	// expansionBounds carries the #11087 criteria and #11097 package
	// provenance-bound telemetry of the until-stable loop. Each side is zero
	// when its switch is nil.
	ExpansionBounds SupplyChainImpactBoundsOutcome
	// filter captures the pass's final producer-join key set (digests, image
	// refs, repository ids) across all loaded evidence so Handle can emit
	// bounded CrossScopeInterest on Result (#11920).
	Filter SupplyChainImpactFactFilter
}

// EvidenceEnvelopeCount handles this operation in the evidence package.
func (loaded SupplyChainImpactLoadedEvidence) EvidenceEnvelopeCount() int {
	if loaded.AsAuthorized == nil {
		return loaded.LoadedEnvelopeCount()
	}
	return loaded.LoadedEnvelopeCount() + loaded.ExpansionEnvelopes
}

// LoadedEnvelopeCount is the number of evidence envelopes the pass loaded,
// counting each parser file a fold absorbed as one envelope. The fold hands
// the builders one digest envelope in place of those files, so len(envelopes)
// alone would make the evidence_envelopes sub-signal and the truncation WARN
// field drop by the file count the day the fold shipped (#9855).
func (loaded SupplyChainImpactLoadedEvidence) LoadedEnvelopeCount() int {
	count := len(loaded.Envelopes)
	for _, envelope := range loaded.Envelopes {
		if fold := reach.FileReachabilityFoldFromDigest(envelope); fold != nil {
			count += fold.Files() - 1
		}
	}
	return count
}
