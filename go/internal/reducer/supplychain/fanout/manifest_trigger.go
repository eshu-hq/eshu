// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

// PayloadKeyTrigger defines a supply-chain domain constant in the fanout package.
const

// PayloadKeyTrigger is the reducer work-item payload key the projector sets
// on a marker intent.
PayloadKeyTrigger = "trigger"

// TriggerManifestDependency defines a supply-chain domain constant in the fanout package.
const

// TriggerManifestDependency is the PayloadKeyTrigger value for a git
// generation whose only trigger fact is a dependency row.
TriggerManifestDependency = "manifest_dependency"

// IntentCarriesFanOutDebt reports whether a supply_chain_impact intent still
// owes holder fan-out: a continuation list of holders a capped claim did not
// reach, or the owed marker of a commit whose fan-out has not finished. A
// manifest-dependency marker never counts: a superseded marker generation is
// diffed through by the next marker pass from the newest completion-stamped
// baseline (#9874), so its list needs no rescue. The reducer claim sweep and
// the runtime generation guard both read this predicate so an intent whose
// generation was superseded mid-debt still completes its fan-out instead of
// stranding the holders it never reopened (#10060).
func IntentCarriesFanOutDebt(intent reducercontract.Intent) bool {
	if intent.Domain != reducercontract.DomainSupplyChainImpact {
		return false
	}
	if trigger, _ := intent.Payload[PayloadKeyTrigger].(string); trigger == TriggerManifestDependency {
		return false
	}
	return evidence.FanOutOwed(intent) || len(finding.FanOutRemaining(intent)) > 0
}

// ManifestGenerationActivation is the marker generation's place relative to
// its scope's active generation.
type ManifestGenerationActivation string

// ManifestGenerationActive defines a supply-chain domain constant in the fanout package.
const

// ManifestGenerationActive means the generation is the scope's active
// generation: fan out.
ManifestGenerationActive ManifestGenerationActivation = "active"

// ManifestGenerationPending defines a supply-chain domain constant in the fanout package.
const

// ManifestGenerationPending means the generation has not activated yet
// (no active generation, or an older one is still active): defer. Under
// the default runtime this is unreachable: Runtime.GenerationCheck defers
// a pending intent before Handle with the shared non-counting
// generation_activation_not_ready class, so the branch keeps the arm only
// for a runtime without the guard.
ManifestGenerationPending ManifestGenerationActivation = "pending"

// ManifestGenerationSuperseded defines a supply-chain domain constant in the fanout package.
const

// ManifestGenerationSuperseded means a newer generation, failure, or
// retention replaced it: succeed without work; the newer generation's own
// pass owns the change.
ManifestGenerationSuperseded ManifestGenerationActivation = "superseded"

// ManifestDependencyView is one generation's dependency evidence.
type ManifestDependencyView struct {
	// GenerationID names the generation the view was read from.
	GenerationID string
	// Rows are the generation's own git dependency rows, tombstones included,
	// plus its repository fact when the generation is a delta (the fact that
	// names the delta's changed and deleted paths).
	Rows []facts.Envelope
	// Base is the dependency rows of a delta generation's base full
	// generation, the rows facts.OverlayDeltaBase overlays Rows on. Only the
	// prior view needs it.
	Base []facts.Envelope
	// BaseMissing reports a delta whose base could not be resolved (missing,
	// pruned, or unconfirmed). The view is then the delta's own rows only.
	BaseMissing bool
}

// ManifestDependencyGeneration is what a marker pass reads about its own
// generation and the activated chain behind it (arbiter ruling D2/D3).
type ManifestDependencyGeneration struct {
	Activation ManifestGenerationActivation
	Current    ManifestDependencyView
	// Baseline is the watermark W: the newest activated generation before
	// Current whose own marker pass completed (its work item carries
	// PayloadKeyManifestTriggerCompleted). HasBaseline is false when no prior
	// generation was ever stamped.
	Baseline    ManifestDependencyView
	HasBaseline bool
	// Chain is the activated generations strictly between Baseline (or, with
	// no baseline, the scope's first generation) and Current, oldest first.
	// A generation whose facts retention pruned is left out and ChainPruned is
	// set.
	Chain       []ManifestDependencyView
	ChainPruned bool
	// Degraded reports that the chain could not be diffed: (W, current] held
	// more than ManifestTriggerChainDepthCap generations, or the baseline's
	// facts were pruned. Every current pin then counts as changed, and the
	// reader returns no baseline or chain views.
	Degraded bool
}

// ManifestTriggerChainDepthCap bounds how many activated generations a marker
// pass diffs over (W, current], the current generation included (ruling D3):
// at most ManifestTriggerChainDepthCap-1 intermediates between the baseline
// and the current generation. A longer chain degrades.
const ManifestTriggerChainDepthCap = 32

// PayloadKeyManifestTriggerCompleted is the work-item payload key a marker
// pass stamps on its own item when it reopened every holder it owed (or found
// nothing to reopen). The next marker pass of the scope diffs against the
// newest generation carrying it.
const PayloadKeyManifestTriggerCompleted = "manifest_trigger_completed"

// ManifestDependencyGenerationReader reads a marker pass's generation. The
// Postgres SupplyChainImpactFanOutStore implements it beside the fan-out port;
// the handler asserts it on fanoutRunner.FanOut so the branch adds
// no handler field.
type ManifestDependencyGenerationReader interface {
	ReadManifestDependencyGeneration(ctx context.Context, scopeID, generationID string) (ManifestDependencyGeneration, error)
	// RecordManifestTriggerCompleted stamps the calling pass's own item with
	// PayloadKeyManifestTriggerCompleted, fenced on its lease like an
	// acknowledgement. It fails when the lease is no longer held.
	RecordManifestTriggerCompleted(ctx context.Context, intent reducercontract.Intent, baselineGenerationID string) error
	// FindInFlightNonMarkerScopes is the fan-out port's marker-free in-flight
	// read, declared here too because the marker path calls it: a marker
	// loads no evidence and writes no findings, so it is never a holder, and
	// flagging it would rerun a marker that flags this one back: a
	// marker-to-marker replay with no end. The findings fan-out reads it too
	// (#10972). Same bounded timeout and error contract as FindHolderScopes.
	FindInFlightNonMarkerScopes(ctx context.Context, ownScopeID string) ([]string, error)
}

// PackageHolderQuery is the package-keyed holder read's prefilter: the
// ecosystems the changed keys name, which select active
// vulnerability.affected_package identities, and the repositories the changed
// keys belong to, which select active security_alert.repository_alert
// identities (#10061). It is a struct so the fanout.go port signature stays
// one line within the #9874 zone ruling's footprint.
type PackageHolderQuery struct {
	Ecosystems    []string
	RepositoryIDs []string
}

// PackageHolderCandidate is one active package-holder identity the
// package-keyed holder read returns: a vulnerability.affected_package fact or
// a security_alert.repository_alert fact, reduced to the identity fields the
// handler matches against the changed dependency keys with
// affectedPackageConsumptionKeys, the same join the findings pass uses, so
// the read itself can stay a coarse prefilter.
type PackageHolderCandidate struct {
	ScopeID     string
	Ecosystem   string
	PackageName string
	PURL        string
	PackageID   string
}

// HandleManifestTrigger is Handle's one early return: it reports handled=false
// for every intent without the marker, which then runs the findings pass.
func (h FanoutRunner) HandleManifestTrigger(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, bool, error) {
	if trigger, _ := intent.Payload[PayloadKeyTrigger].(string); trigger != TriggerManifestDependency {
		return reducercontract.Result{}, false, nil
	}
	if h.IsAssetOwnedPass != nil && h.IsAssetOwnedPass(intent) {
		return reducercontract.Result{}, false, nil
	}
	result, err := h.RunManifestTrigger(ctx, intent)
	return result, true, err
}

// RunManifestTrigger gates on activation, derives the changed packages, and
// reopens their holders. A continuation claim (holders left over from the cap)
// drains the stored list without re-reading the generation.
func (h FanoutRunner) RunManifestTrigger(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	signals := map[string]float64{"manifest_trigger": 1}
	if h.FanOut == nil {
		return manifestTriggerResult(intent, "manifest_dependency trigger: no fan-out port wired", signals), nil
	}
	reader, ok := h.FanOut.(ManifestDependencyGenerationReader)
	if !ok {
		return reducercontract.Result{}, fmt.Errorf("supply chain impact manifest trigger needs a fan-out port that reads manifest generations")
	}
	state := FanOutState{ConsumeOrigin: evidence.FanOutOriginStamped(intent)}
	if state.ConsumeOrigin {
		state.ExpectedOrigin = FanOutOriginOf(intent)
	}
	remaining := finding.FanOutRemaining(intent)
	holders := remaining
	// baseline is the stamp's baseline_generation_id; a continuation claim
	// does not re-read the generation, so its stamp names no baseline.
	baseline := ""
	if len(remaining) == 0 {
		generation, err := reader.ReadManifestDependencyGeneration(ctx, intent.ScopeID, intent.GenerationID)
		if err != nil {
			h.CountFanOutRead(ctx, FanOutCauseManifestDependency, err, telemetry.FanOutReadSiteManifestGeneration)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("read manifest dependency generation: %w", err)}
		}
		switch generation.Activation {
		case ManifestGenerationActive:
		case ManifestGenerationPending:
			// Defensive: unreachable under the default runtime, whose
			// GenerationCheck defers this intent before Handle. Defer the
			// same way it would, with the shared non-counting class, which
			// ends when the generation activates or turns terminal (the
			// runtime then skips it as superseded).
			return reducercontract.Result{}, reducercontract.GenerationNotYetActiveError{
				ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
			}
		default:
			// Reachable only in a race: a newer generation activated after
			// the runtime's GenerationCheck passed this intent.
			signals["manifest_trigger_superseded"] = 1
			return h.FinishManifestTrigger(ctx, intent, reader, state, nil, "manifest_dependency trigger: generation superseded", signals)
		}
		if generation.HasBaseline {
			baseline = generation.Baseline.GenerationID
		}
		change := ChangedManifestDependencyKeys(generation)
		change.mergeSubSignals(signals)
		// A gap pass (an unreadable prior view, a walk over the cap, or a
		// skipped pruned intermediate) may hide a removal, so it reopens the
		// repository's finding holders even when the diff names no package.
		if len(change.keys) == 0 && !change.needsRepositoryReopen() {
			return h.FinishManifestTrigger(ctx, intent, reader, state, &baseline, "manifest_dependency trigger: no changed package", signals)
		}
		// The in-flight read comes FIRST, then the holder read, the order
		// fanOutHolders uses (#10105 review P2). A scope whose pass is claimed
		// or running may have loaded its evidence before this generation's
		// manifest rows were visible, and if that pass has committed no
		// affected_package rows yet the holder read cannot see it. Read
		// in-flight first: a scope still in flight then is flagged for one
		// rerun; one that acknowledged before has committed its rows (a pass
		// commits before it acknowledges), so the holder read that follows
		// sees them. The other order leaves a gap between the two reads.
		// Markers are left out of the in-flight set (security review on the
		// #10105 fix): see FindInFlightNonMarkerScopes.
		inFlight, err := reader.FindInFlightNonMarkerScopes(ctx, intent.ScopeID)
		if err != nil {
			h.CountFanOutRead(ctx, FanOutCauseManifestDependency, err, telemetry.FanOutReadSiteInFlight)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("find in-flight supply chain impact scopes: %w", err)}
		}
		candidates, err := h.FanOut.FindPackageHolderCandidates(ctx, intent.ScopeID, PackageHolderQuery{Ecosystems: change.ecosystems(), RepositoryIDs: change.repositoryIDs()})
		if err != nil {
			h.CountFanOutRead(ctx, FanOutCauseManifestDependency, err, telemetry.FanOutReadSitePackage)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("find supply chain impact package holders: %w", err)}
		}
		holders = finding.UnionSortedStrings(matchPackageHolders(intent.ScopeID, candidates, change.keys), withoutScope(inFlight, intent.ScopeID))
		if change.needsRepositoryReopen() {
			// The diff may have missed a removal, so reopen every scope
			// holding an active finding for the generation's repository
			// (#10059). A generation with no repo ids names no repository
			// and reopens nothing extra. The holders join the same capped
			// list, so the completion stamp still waits for the drain.
			repositories := manifestRepositoryIDs(generation.Current.Rows)
			var repositoryHolders []string
			if len(repositories) > 0 {
				var err error
				repositoryHolders, err = h.FanOut.FindRepositoryFindingHolders(ctx, intent.ScopeID, repositories)
				if err != nil {
					h.CountFanOutRead(ctx, FanOutCauseManifestDependency, err, telemetry.FanOutReadSiteRepository)
					return reducercontract.Result{}, finding.FanOutReadFailure(err, "find supply chain impact repository holders")
				}
			}
			repositoryHolders = withoutScope(repositoryHolders, intent.ScopeID)
			signals["manifest_trigger_repository_holders"] = float64(len(repositoryHolders))
			holders = finding.UnionSortedStrings(holders, repositoryHolders)
		}
	}
	return h.ReopenManifestHolders(ctx, intent, reader, state, holders, len(remaining) > 0, baseline, signals)
}

// ReopenManifestHolders reopens one capped batch of holders, carries the rest
// on the item's continuation list, and records the pass. Only the claim that
// leaves no holder behind writes the completion stamp (ruling D1): a first
// chunk with a continuation list has not reopened everything it owes.
func (h FanoutRunner) ReopenManifestHolders(
	ctx context.Context,
	intent reducercontract.Intent,
	reader ManifestDependencyGenerationReader,
	state FanOutState,
	holders []string,
	continuation bool,
	baseline string,
	signals map[string]float64,
) (reducercontract.Result, error) {
	ctx, span := h.StartFanOutSpan(ctx, intent)
	defer span.End()
	batch, rest := finding.NextFanOutChunk(holders, FanOutHolderCap)
	result := FanOutResult{Cause: FanOutCauseManifestDependency, holders: len(holders), deferred: len(rest)}
	if !continuation {
		result.newlyDeferred = len(rest)
	}
	origin := FanOutOrigin{SourceScopeID: intent.ScopeID, SourceGenerationID: intent.GenerationID, SourceIntentID: intent.IntentID}
	for _, holder := range batch {
		reopen, err := h.FanOut.ReopenHolderDetailed(ctx, holder, origin)
		if err != nil {
			h.CountFanOut(ctx, result.Cause, fanOutOutcomeReopenError, 1)
			span.RecordError(err)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("reopen supply chain impact holder %q: %w", holder, err)}
		}
		h.RecordHolderReopen(ctx, intent, &result, holder, reopen)
	}
	if len(rest) > 0 || continuation {
		state.ReplaceRemaining = true
		state.Remaining = rest
	}
	if state.ReplaceRemaining || state.ConsumeOrigin {
		if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
			h.CountFanOut(ctx, result.Cause, fanOutOutcomeStateError, 1)
			span.RecordError(err)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("record supply chain impact fan-out state: %w", err)}
		}
	}
	if len(rest) == 0 {
		if err := h.StampManifestTrigger(ctx, intent, reader, baseline, signals); err != nil {
			span.RecordError(err)
			return reducercontract.Result{}, err
		}
	}
	h.EmitFanOut(ctx, intent, result)
	span.SetAttributes(
		attribute.String("cause", result.Cause),
		attribute.Int("holders", result.holders),
		attribute.Int("reopened", result.Reopened),
		attribute.Int("replay_flagged", result.replayFlagged),
		attribute.Int("deferred", result.deferred),
	)
	result.MergeSubSignals(signals)
	summary := fmt.Sprintf("manifest_dependency trigger: holders=%d reopened=%d deferred=%d", result.holders, result.Reopened, result.deferred)
	return manifestTriggerResult(intent, summary, signals), nil
}

// FinishManifestTrigger ends a pass that reopens nothing, consuming a fan-out
// stamp it carries so a later reopen by another path is judged fresh. A
// no-change pass is complete and writes the completion stamp (stampBaseline
// set); a superseded pass is not and writes none.
func (h FanoutRunner) FinishManifestTrigger(
	ctx context.Context,
	intent reducercontract.Intent,
	reader ManifestDependencyGenerationReader,
	state FanOutState,
	stampBaseline *string,
	summary string,
	signals map[string]float64,
) (reducercontract.Result, error) {
	if state.ConsumeOrigin {
		if err := h.FanOut.UpdateFanOutState(ctx, intent, state); err != nil {
			h.CountFanOut(ctx, FanOutCauseManifestDependency, fanOutOutcomeStateError, 1)
			return reducercontract.Result{}, finding.FanOutError{Err: fmt.Errorf("clear supply chain impact fan-out state: %w", err)}
		}
	}
	if stampBaseline != nil {
		if err := h.StampManifestTrigger(ctx, intent, reader, *stampBaseline, signals); err != nil {
			return reducercontract.Result{}, err
		}
	}
	return manifestTriggerResult(intent, summary, signals), nil
}

// StampManifestTrigger writes the completion stamp. A failed stamp fails the
// pass retryably: the retry re-derives, finds its holders already queued, and
// stamps then, so a completed fan-out is never recorded without its stamp
// being durable.
func (h FanoutRunner) StampManifestTrigger(
	ctx context.Context,
	intent reducercontract.Intent,
	reader ManifestDependencyGenerationReader,
	baseline string,
	signals map[string]float64,
) error {
	if err := reader.RecordManifestTriggerCompleted(ctx, intent, baseline); err != nil {
		h.CountFanOut(ctx, FanOutCauseManifestDependency, fanOutOutcomeStateError, 1)
		return finding.FanOutError{Err: fmt.Errorf("record supply chain impact manifest trigger completion: %w", err)}
	}
	signals["manifest_trigger_completed"] = 1
	return nil
}

func manifestTriggerResult(intent reducercontract.Intent, summary string, signals map[string]float64) reducercontract.Result {
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainSupplyChainImpact,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: summary,
		SubSignals:      signals,
	}
}

// matchPackageHolders returns the sorted scopes, other than ownScopeID, whose
// affected-package identity shares a consumption key with a changed
// dependency. affectedPackageConsumptionKeys is the findings pass's own join.
func matchPackageHolders(ownScopeID string, candidates []PackageHolderCandidate, keys map[string]struct{}) []string {
	holders := map[string]struct{}{}
	for _, candidate := range candidates {
		if candidate.ScopeID == "" || candidate.ScopeID == ownScopeID {
			continue
		}
		if _, seen := holders[candidate.ScopeID]; seen {
			continue
		}
		pkg := supplychainmodel.AffectedPackage{
			Ecosystem: candidate.Ecosystem,
			Name:      candidate.PackageName,
			PURL:      candidate.PURL,
			PackageID: candidate.PackageID,
		}
		for _, key := range evaluate.AffectedPackageConsumptionKeys(pkg) {
			if _, changed := keys[key]; changed {
				holders[candidate.ScopeID] = struct{}{}
				break
			}
		}
	}
	ordered := make([]string, 0, len(holders))
	for scope := range holders {
		ordered = append(ordered, scope)
	}
	sort.Strings(ordered)
	return ordered
}

// withoutScope returns scopes with ownScopeID removed.
func withoutScope(scopes []string, ownScopeID string) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if scope != ownScopeID {
			out = append(out, scope)
		}
	}
	return out
}

// keyEcosystem returns the ecosystem half of an "ecosystem\x00name" key.
func keyEcosystem(key string) string {
	ecosystem, _, _ := strings.Cut(key, "\x00")
	return ecosystem
}
