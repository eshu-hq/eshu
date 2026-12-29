// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// FanoutRunner defines a supply-chain domain type in the fanout package.
type FanoutRunner struct {
	FanOut                       SupplyChainImpactFanOut
	Instruments                  *telemetry.Instruments
	Logger                       *slog.Logger
	Tracer                       trace.Tracer
	CatalogAssetIndex            evidence.SupplyChainImpactCatalogAssetIndexPort
	AssetIndexBackfillEnabled    bool
	AssetOwnedEvaluationEnabled  bool
	VulnIntelCutoverEnabled      bool
	IsAssetOwnedPass             func(reducercontract.Intent) bool
	EmitShadowAssetDirtyTriggers func(context.Context, reducercontract.Intent, []string, string)
}

const

// fanOutCVEChunk bounds the CVE ids one origin stamp carries, through
// FanOutOriginCVEIDCap. It no longer sizes holder-read statements.
fanOutCVEChunk = 200

// FanOutHolderReadChunk defines a supply-chain domain constant in the fanout package.
const

// fanOutHolderReadChunk bounds one holder-read statement to this many
// lookup ids (#10564 H). Fixture scale measured 1.34 s warm at 20 ids,
// but production hot scopes match ~138k finding rows per 25-id chunk
// (6.44 s cold, 72% I/O read) and timed out at the 10 s guard; the
// hottest 5 ids measured 810.8 ms; the post-deploy bar is per-statement
// p95 under 2 s with max under 5 s (see (#10564)). The handler still reads every lookup id
// in sequential statements, so the admitted id set and concurrency are
// unchanged; statement count grows about 5x while per-statement heap
// work dominates.
FanOutHolderReadChunk = 5

// FanOutHolderCap defines a supply-chain domain constant in the fanout package.
const

// fanOutHolderCap bounds how many holders one claim reopens. The remainder
// is carried on the committing item and drained by its next claims.
FanOutHolderCap = 256

// Stamp keys, the origin shape, and the replay-flag clear live in
// fanout_stamp.go beside the #9740 set they implement.

// FanOutOutcome is what reopening one holder did.
type FanOutOutcome string

// FanOutReopened defines a supply-chain domain constant in the fanout package.
const

// FanOutReopened means a succeeded item went back to pending.
FanOutReopened FanOutOutcome = "reopened"

// FanOutReplayFlagged defines a supply-chain domain constant in the fanout package.
const

// FanOutReplayFlagged means a claimed or running item was marked so its
// success acknowledgement returns it to pending once.
FanOutReplayFlagged FanOutOutcome = "replay_flagged"

// FanOutPendingNoop defines a supply-chain domain constant in the fanout package.
const

// FanOutPendingNoop means the item was already queued or already flagged.
FanOutPendingNoop FanOutOutcome = "pending_noop"

// FanOutEnqueued defines a supply-chain domain constant in the fanout package.
const

// FanOutEnqueued means the holder's active generation had no queue item and
// one was created.
FanOutEnqueued FanOutOutcome = "enqueued"

// FanOutStampWidened defines a supply-chain domain constant in the fanout package.
const

// FanOutStampWidened means a queued item, or an in-flight one already
// flagged, had a stamp that did not name this change, and the reopen merged
// the change into it without touching anything else (#10972).
FanOutStampWidened FanOutOutcome = "stamp_widened"

// FanOutShadowWouldSkip defines a supply-chain domain constant in the fanout package.
const

// FanOutShadowWouldSkip means the holder met every PR1 freshness
// condition for a future skip (succeeded at its active generation, a
// generation-bound watermark strictly newer than the origin pass, no
// owed debt, a token-bearing bounded-or-sentinel origin) but PR1 still
// reopened it: the outcome counts the would-skip, it does not take it
// (#11613). PR2 enables the skip only if this share predicts
// arrival/service under 0.5.
FanOutShadowWouldSkip FanOutOutcome = "shadow_would_skip"

// FanOutCauseEPSS defines a supply-chain domain constant in the fanout package.
const

// The closed fan-out cause set (#9878): the evidence family of the
// committing pass's own generation, classified from its scope-fact kinds.
// The label names the generation, not the per-CVE cause — a digest flipped
// by cross-scope evidence during an EPSS-generation pass still reads epss.
// Enrichment generations are
// single-source by construction (one collector target per scope
// generation), so epss and kev name an enrichment re-trigger exactly. A
// generation mixing families reads mixed rather than guessing which family
// flipped a given CVE; the per-CVE truth stays in the findings themselves.

FanOutCauseEPSS = "epss"

// FanOutCauseKEV defines a supply-chain domain constant in the fanout package.
const FanOutCauseKEV = "kev"

// FanOutCauseAdvisory defines a supply-chain domain constant in the fanout package.
const FanOutCauseAdvisory = "advisory"

// FanOutCauseSuppression defines a supply-chain domain constant in the fanout package.
const FanOutCauseSuppression = "suppression"

// FanOutCausePackageEvidence defines a supply-chain domain constant in the fanout package.
const FanOutCausePackageEvidence = "package_evidence"

// FanOutCauseMixed defines a supply-chain domain constant in the fanout package.
const FanOutCauseMixed = "mixed"

// FanOutCauseOther defines a supply-chain domain constant in the fanout package.
const FanOutCauseOther = "other"

// FanOutCauseManifestDependency labels a #9874 git manifest marker pass.
const FanOutCauseManifestDependency = "manifest_dependency"

// FanOutCause classifies the committing generation's scope-fact kinds into
// the closed cause set. Scope facts only ever carry
// supplyChainImpactFactKinds members (the scope load asks for exactly those
// kinds), so a kind outside the named families is package, image, alert, or
// deployment evidence.
func FanOutCause(kinds []string) string {
	seen := map[string]struct{}{}
	for _, kind := range kinds {
		switch kind {
		case chain.VulnerabilityEPSSScoreFactKind:
			seen[FanOutCauseEPSS] = struct{}{}
		case chain.VulnerabilityKnownExploitedFactKind:
			seen[FanOutCauseKEV] = struct{}{}
		case chain.VulnerabilityCVEFactKind,
			chain.VulnerabilityAffectedPackageFactKind,
			chain.VulnerabilityAffectedProductFactKind:
			seen[FanOutCauseAdvisory] = struct{}{}
		case chain.VulnerabilitySuppressionFactKind:
			seen[FanOutCauseSuppression] = struct{}{}
		case "":
			continue
		default:
			seen[FanOutCausePackageEvidence] = struct{}{}
		}
	}
	switch len(seen) {
	case 0:
		return FanOutCauseOther
	case 1:
		for cause := range seen {
			return cause
		}
	}
	return FanOutCauseMixed
}

// FanOutState is the one lease-fenced update a pass makes to its own queue
// item: rewrite (or clear) the list of holders it did not reach, and consume the
// origin stamp it saw. The list is touched only when ReplaceRemaining is set, so
// an empty Remaining never means "clear" by accident; with ReplaceRemaining set
// an empty Remaining clears the list, and a non-empty one also marks the item so
// its acknowledgement returns it to pending and the next claim drains the list.
// The stamp is consumed only while the stored stamp still equals ExpectedOrigin,
// so a newer stamp written since the claim survives.
type FanOutState struct {
	Remaining        []string
	SBOMRemaining    []string
	ReplaceRemaining bool
	ConsumeOrigin    bool
	ExpectedOrigin   map[string]any
	// ExpectedOriginIgnoresToken compares the stored stamp with
	// ExpectedOrigin without the origin's fencing token. The handler sets it
	// only from the decision that also fed its replay-flag clear, and only
	// when that pass proved itself disjoint from the stamped set (#11757); a
	// scoped pass, an overlap, continuation debt and the manifest marker
	// leave it false, so the consume compares exactly.
	ExpectedOriginIgnoresToken bool
	// ClearOwed removes the owed marker: every holder this commit owes has been
	// reopened, or the owed work moved to the continuation list.
	ClearOwed bool
	// FullPassMarker, when non-nil, replaces the item's full-pass marker
	// (PayloadKeyFullPassMarker, #10972 D2) under the same lease fence.
	FullPassMarker map[string]any
}

// SupplyChainImpactFanOut is the queue-side port of the holder fan-out. The
// Postgres implementation lives in storage/postgres; the handler owns the
// decision of whether and whom to fan out to.
type SupplyChainImpactFanOut interface {
	// FindHolderScopes returns the scopes, other than ownScopeID, that hold an
	// active finding row matching any of the lookup ids: a CVE id, an advisory
	// id, or an advisory-group member id (#10408). A holder row matches on its
	// cve_id, its advisory_id, or its stored advisory-group member set. It is
	// one bounded statement per call and fails with ErrFanOutReadTimeout when
	// it exceeds its timeout.
	FindHolderScopes(ctx context.Context, ownScopeID string, lookupIDs []string) ([]string, error)
	// ReopenHolderDetailed reopens the holder's supply_chain_impact item at the
	// scope's current active generation, stamping origin, or enqueues one when
	// that generation has none. A dead letter there is reopened as a full
	// genuine pass, without the stamp, unless its failure class is unsafe to
	// replay (#11147); the result names the dead letter's prior class.
	ReopenHolderDetailed(ctx context.Context, holderScopeID string, origin FanOutOrigin) (FanOutReopen, error)
	// FindQueuedHolderScopes returns, from holders, those whose supply_chain_impact
	// items at the scope's active generation are all pending or retrying with a
	// next pass that covers stampOut, the fan-out's full stamp union: a full
	// pass, or a scoped one whose stamp names every id (#10972). The union is
	// a superset of the per-holder narrowed stamp a reopen writes (#11974), so
	// a holder dropped here covers that stamp too.
	// An empty or sentinel stampOut is unbounded, so only full next passes cover
	// it. One set read at one snapshot. Same bounded timeout and error contract
	// as FindHolderScopes.
	FindQueuedHolderScopes(ctx context.Context, holders, stampOut []string) ([]string, error)
	// FindInFlightNonMarkerScopes returns the scopes, other than ownScopeID,
	// whose findings item at the active generation is claimed or running; a
	// manifest marker is left out (#10972: it loads no evidence, so flagging it
	// only re-pends it). Such a pass may have loaded its evidence before the
	// asking pass's source facts were visible, and a scope whose new generation
	// has no finding rows yet is invisible to FindHolderScopes. Same timeout contract.
	FindInFlightNonMarkerScopes(ctx context.Context, ownScopeID string) ([]string, error)
	InFlightClaimReader // the two claim reads a findings fan-out narrows with (#10972 D4b)
	// FindPackageHolderCandidates returns active package-holder identities outside
	// ownScopeID for query (#9874, #10061; see manifest_trigger.go).
	FindPackageHolderCandidates(ctx context.Context, ownScopeID string, query PackageHolderQuery) ([]PackageHolderCandidate, error)
	// FindRepositoryFindingHolders returns the scopes, other than ownScopeID,
	// that hold an active finding row whose payload repository_id is one of
	// repositoryIDs. The #9874 marker calls it when its diff may have missed a
	// removal (an unreadable prior view, a walk over the depth cap, or a
	// skipped pruned intermediate), so a stale finding for a package the
	// repository no longer declares is re-derived (#10059). Same bounded
	// timeout and error contract as FindHolderScopes.
	FindRepositoryFindingHolders(ctx context.Context, ownScopeID string, repositoryIDs []string) ([]string, error)
	// OwedRecorder returns the recorder the writer runs inside its transaction for
	// the calling pass's own item.
	OwedRecorder(intent reducercontract.Intent) writer.FanOutOwedRecorder
	// UpdateFanOutState applies state to the calling pass's own item, fenced on
	// its lease.
	UpdateFanOutState(ctx context.Context, intent reducercontract.Intent, state FanOutState) error
	// ClearReplayFlagIfStampSeen clears the calling pass's
	// cross_scope_replay_required when its fan-out stamp still equals the one
	// it saw at claim time (#9740): exactly, fencing token included, or
	// without the token when ignoreToken is set (#11757). The handler passes
	// the same ignoreToken as FanOutState.ExpectedOriginIgnoresToken. A newer
	// stamp turns the clear into a no-op (reported false) so the pass reruns
	// once under the newer change. It is fenced on the lease exactly like
	// UpdateFanOutState: a lost lease is an error, because another worker now
	// owns the item and will redo it.
	ClearReplayFlagIfStampSeen(ctx context.Context, intent reducercontract.Intent, seen map[string]any, ignoreToken bool) (bool, error)
}

// FanOutHolders runs the holder fan-out for one committed pass. It returns an
// error for a failed holder read or reopen, so the pass fails before its
// acknowledgement and the queue retries it: a holder left unreopened would be a
// silently stale copy. A handler with no port wired does nothing.
func (h FanoutRunner) FanOutHolders(
	ctx context.Context,
	intent reducercontract.Intent,
	write writer.SupplyChainImpactWriteResult,
	cause string,
	early InFlightAtLoadEnd,
) (FanOutResult, error) {
	if h.FanOut == nil {
		return FanOutResult{Cause: cause}, nil
	}
	stamped := evidence.FanOutOriginStamped(intent)
	owed := evidence.FanOutOwed(intent)
	oneHop := evidence.FanOutOneHop(intent)
	sbomRemaining := finding.FanOutSBOMRemaining(intent)
	remaining := finding.UnionSortedStrings(finding.FanOutRemaining(intent), sbomRemaining)
	// stampCVEs is the change that reopened or flagged this pass, as it saw it
	// at claim time. A stamp without the key predates the set, and a corrupt
	// one parses as no set: both fail closed to a full pass and a rerun.
	stampCVEs := evidence.FanOutStampCVEIDs(intent)
	lookupIDs, gated := []string(nil), 0
	recoveryOnly := false
	if !oneHop {
		// A continuation drain does not add the pass's own changes: they were
		// fanned out by the claim that wrote them. The touched group set joins
		// the member-expanded changed set (#10408): a merge or split retires
		// group ids and member ids no replacement row names, and only the
		// touched set still names them, so the holders of those rows reopen.
		lookupIDs, gated = writer.FanOutOriginIDs(write)
		if owed && len(remaining) == 0 && len(write.RecoveryCVEIDs) > 0 {
			// An earlier attempt committed and died before it finished the
			// fan-out, so this rerun's own rewrite shows no change. Fan out for
			// every CVE the scope names.
			recoveryOnly = len(write.ChangedCVEIDs) == 0
			lookupIDs = finding.UnionSortedStrings(lookupIDs, write.RecoveryCVEIDs)
		}
	} else {
		// A one-hop re-derivation fans out nothing of its own rewrite, but
		// the suppression and affected_product diffs pass through regardless
		// of the stamp (#10019, #11743): a stamped first pass would otherwise
		// admit without fanning out.
		lookupIDs = finding.UnionSortedStrings(write.SuppressionCVEIDs, write.AffectedProductCVEIDs)
	}
	if gated > 0 {
		h.CountFanOut(ctx, cause, writer.FanOutOutcomeIdentityGated, gated)
	}
	// The stamp the reopened holders carry names what this pass fanned out
	// plus the change that caused this pass, so a continuation drain keeps
	// scoping the original change instead of widening to a full pass. A
	// freshly row-read holder is stamped narrower at the reopen, with the
	// chunk union collectFanOutHolders returned for it (#11974); stampOut
	// stays the full union the queued-holder prefilter reads and the stamp
	// every holder without chunk evidence carries.
	stampOut := CapFanOutStampCVEIDs(finding.UnionSortedStrings(lookupIDs, stampCVEs))
	state := NewFanOutState(intent, write)
	if len(lookupIDs) == 0 && len(remaining) == 0 {
		return h.ClearEmptyFanOutState(ctx, intent, state, write, stampCVEs, cause, stamped, owed)
	}

	ctx, span := h.StartFanOutSpan(ctx, intent)
	defer span.End()
	times := newFanOutSiteTimes()
	times.addEarlyRead(early)
	defer times.finish(ctx, h, span)
	ordered, narrowed, split, inFlight, err := h.CollectFanOutHolders(ctx, span, cause, intent, early, lookupIDs, remaining, times)
	if err != nil {
		return FanOutResult{Cause: cause}, err
	}
	sbomHolders, sbomKeys, err := h.ResolveSBOMProductHolders(ctx, span, cause, intent.ScopeID, oneHop, lookupIDs, remaining, sbomRemaining, write, times)
	if err != nil {
		return FanOutResult{Cause: cause}, err
	}

	// One set read drops the holders whose queued pass already covers stampOut
	// BEFORE the cap slice, so the cap and the continuation list count only
	// holders that still need a reopen statement (#10972). SBOM-product holders
	// prefilter against the unbounded sentinel so a queued scoped pass is never
	// dropped (#11743).
	hadRemaining := len(remaining) > 0
	if write.SkipVulnIntelHolders {
		ordered = dropVulnIntelHolders(ordered)
		sbomHolders = dropVulnIntelHolders(sbomHolders)
		remaining = dropVulnIntelHolders(remaining)
	}
	holderTotal := len(finding.UnionSortedStrings(ordered, sbomHolders))
	done := times.begin(telemetry.SupplyChainImpactFanOutSiteHolderPrefilter)
	ordered, sbomSet, prefiltered, err := h.PrefilterFanOutHolders(ctx, cause, ordered, sbomHolders, stampOut)
	done()
	if err != nil {
		span.RecordError(err)
		return FanOutResult{Cause: cause}, err
	}
	batch, rest := finding.NextFanOutChunk(ordered, FanOutHolderCap)
	result := FanOutResult{
		Cause:              cause,
		holders:            holderTotal,
		prefiltered:        prefiltered,
		deferred:           len(rest),
		crashRecovery:      recoveryOnly,
		holderStatements:   split.statements,
		splitChunks:        split.splitChunks,
		hotIDs:             split.hotIDs,
		maxIDMassRows:      split.maxMass,
		keyRangedIDs:       split.keyRangedIDs,
		keyRangeStatements: split.keyRangeStatements,
		hotLaneStatements:  split.hotLaneStatements,
		coldLaneStatements: split.coldLaneStatements,
		sbomProductHolders: len(sbomHolders),
		sbomProductKeys:    sbomKeys,
		inFlight:           inFlight,
	}
	if len(remaining) == 0 {
		result.newlyDeferred = len(rest)
	}
	origin := FanOutOrigin{
		SourceScopeID:      intent.ScopeID,
		SourceGenerationID: intent.GenerationID,
		SourceIntentID:     intent.IntentID,
		CVEIDs:             stampOut,
		FencingToken:       write.OriginToken,
	}
	sbomOrigin := origin
	sbomOrigin.CVEIDs = []string{evidence.FanOutStampSentinel}
	for _, holder := range batch {
		holderOrigin, wasNarrowed := fanOutHolderOrigin(origin, sbomOrigin, holder, sbomSet, narrowed, stampOut)
		if wasNarrowed {
			result.stampNarrowed++
		}
		done := times.begin(telemetry.SupplyChainImpactFanOutSiteReopenLoop)
		reopen, err := h.FanOut.ReopenHolderDetailed(ctx, holder, holderOrigin)
		done()
		if err != nil {
			h.CountFanOut(ctx, cause, fanOutOutcomeReopenError, 1)
			span.RecordError(err)
			return result, finding.FanOutError{Err: fmt.Errorf("reopen supply chain impact holder %q: %w", holder, err)}
		}
		h.RecordHolderReopen(ctx, intent, &result, holder, reopen)
	}
	if h.EmitShadowAssetDirtyTriggers != nil {
		h.EmitShadowAssetDirtyTriggers(ctx, intent, batch, cause)
	}
	if len(rest) > 0 || hadRemaining {
		state.ReplaceRemaining = true
		state.Remaining = rest
		state.SBOMRemaining = finding.IntersectSortedStringsWithSet(rest, sbomSet)
	}
	// The marker stays while holders are still owed: the continuation list carries
	// the debt across claims and the last drain clears both.
	// This attempt's own commit set the marker inside its transaction, after the
	// claim snapshot the intent carries, so a changed commit clears it too.
	// The writer records the marker for a touched advisory group as well as
	// a changed CVE (#10411), on genuine and one-hop passes alike, so the
	// clear condition mirrors the set condition exactly.
	markerSet := len(write.ChangedCVEIDs) > 0 || len(write.TouchedGroupIDs) > 0
	state.ClearOwed = (owed || markerSet) && len(rest) == 0
	if len(rest) == 0 && len(remaining) == 0 {
		// No continuation debt rides to the next claim, so a pass that proved
		// its rewrite clear of the flagged change clears its replay flag
		// before the stamp is consumed below: the ack then succeeds instead
		// of rerunning it. A newer stamp between the compare and the clear
		// turns the clear into a no-op and the pass reruns once.
		// One decision feeds the clear and the consume below. With debt the
		// consume stays exact (the zero value).
		decision := DecideReplayClear(write, stampCVEs, state.ExpectedOrigin)
		state.ExpectedOriginIgnoresToken = decision.IgnoreToken
		result.StampCompare = StampCompareMode(decision.IgnoreToken)
		done := times.begin(telemetry.SupplyChainImpactFanOutSiteStateUpdate)
		clear, err := h.ClearReplayFlag(ctx, intent, decision, state.ExpectedOrigin)
		done()
		if err != nil {
			h.CountFanOut(ctx, cause, fanOutOutcomeStateError, 1)
			span.RecordError(err)
			return result, err
		} else {
			result.ReplayCleared = clear
		}
	}
	if err := h.WriteFanOutState(ctx, intent, state, cause, span, times); err != nil {
		return result, err
	}
	h.EmitFanOut(ctx, intent, result)
	result.setSpanAttributes(span)
	return result, nil
}
