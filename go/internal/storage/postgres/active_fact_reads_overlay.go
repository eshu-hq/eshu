// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/metric"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// CrossplaneDeltaBaseRefusedFailureClass is the durable failure_class of a
// Crossplane SATISFIED_BY read that refused a delta-active scope's base.
const CrossplaneDeltaBaseRefusedFailureClass = factoverlay.CrossplaneDeltaBaseRefusedFailureClass

// ManifestDependencyDeltaBaseRefusedFailureClass is the durable failure_class
// of a manifest dependency read that refused a delta-active scope's base.
const ManifestDependencyDeltaBaseRefusedFailureClass = factoverlay.ManifestDependencyDeltaBaseRefusedFailureClass

// CrossplaneDeltaBaseRefusedError reports a Crossplane SATISFIED_BY read that
// refused a delta-active scope's base.
type CrossplaneDeltaBaseRefusedError = factoverlay.CrossplaneDeltaBaseRefusedError

// ManifestDeltaBaseRefusedError reports a manifest dependency read that
// refused a delta-active scope's base.
type ManifestDeltaBaseRefusedError = factoverlay.ManifestDeltaBaseRefusedError

// FactStore satisfies the Crossplane redrive sweep's delta-base discovery port.
var _ crossplanestore.CrossplaneRedriveDeltaBaseTargetLister = FactStore{}

// Root-level aliases to exported SQL and tuning constants in facts/overlay and
// facts/active so untouched root callers and legacy-exempt live tests bind to
// the single shipped definitions without duplicating SQL.
const (
	deltaOverlayBaseFound     = factoverlay.BaseFound
	deltaOverlayBaseUnmatched = factoverlay.BaseUnmatched
	deltaOverlayBaseMissing   = factoverlay.BaseMissing
	deltaOverlayScopeMismatch = factoverlay.ScopeMismatch
	deltaOverlayNoBaseline    = factoverlay.NoBaseline
	deltaOverlayResolveFailed = factoverlay.ResolveFailed
	deltaOverlayQueryExecMode = factoverlay.QueryExecMode

	deltaOverlayActiveScopeJoin  = factoverlay.ActiveScopeJoin
	deltaOverlayBaseJoin         = factoverlay.BaseJoin
	deltaOverlayActiveGeneration = factoverlay.ActiveGeneration
	deltaOverlayBaseFullPrefix   = factoverlay.BaseFullPrefix
	deltaOverlayFactBranch       = factoverlay.FactBranch
	deltaOverlayTargetsQuery     = factoverlay.TargetsQuery
	deltaOverlayInputsQuery      = factoverlay.InputsQuery

	manifestDependencyQueryExecMode          = factoverlay.ManifestDependencyQueryExecMode
	manifestDependencyReadPlain              = factoverlay.ManifestDependencyReadPlain
	manifestDependencyReadMavenFamily        = factoverlay.ManifestDependencyReadMavenFamily
	manifestDependencyReadRepository         = factoverlay.ManifestDependencyReadRepository
	manifestDependencyReadUnclassified       = factoverlay.ManifestDependencyReadUnclassified
	manifestDeltaOverlayScopeParam           = factoverlay.ManifestDeltaOverlayScopeParam
	repositoryManifestDeltaOverlayScopeParam = factoverlay.RepositoryManifestDeltaOverlayScopeParam

	listActivePackageManifestDependencyFactsQuery        = factoverlay.ListActivePackageManifestDependencyFactsQuery
	listActiveRepositoryManifestDependencyFactsQuery     = factoverlay.ListActiveRepositoryManifestDependencyFactsQuery
	listActivePackageManifestDependencyFactsWithSBTQuery = factoverlay.ListActivePackageManifestDependencyFactsWithSBTQuery

	codeCallSymbolDefinitionFactsSelect          = activefacts.CodeCallSymbolDefinitionFactsSelect
	codeCallSymbolDefinitionFactsMatch           = activefacts.CodeCallSymbolDefinitionFactsMatch
	codeCallSymbolDeltaOverlayScopeParam         = activefacts.CodeCallSymbolDeltaOverlayScopeParam
	codeCallAnchoredSymbolDeltaOverlayScopeParam = activefacts.CodeCallAnchoredSymbolDeltaOverlayScopeParam

	listActiveCrossplaneXRDFactsQuery            = activefacts.ListActiveCrossplaneXRDFactsQuery
	listActiveCrossplaneClaimCandidateFactsQuery = activefacts.ListActiveCrossplaneClaimCandidateFactsQuery
	crossplaneXRDDeltaOverlayScopeParam          = activefacts.CrossplaneXRDDeltaOverlayScopeParam
	crossplaneClaimDeltaOverlayScopeParam        = activefacts.CrossplaneClaimDeltaOverlayScopeParam
	crossplaneCompositionDeltaOverlayScopeParam  = activefacts.CrossplaneCompositionDeltaOverlayScopeParam
	crossplaneClaimQueryExecMode                 = activefacts.CrossplaneClaimQueryExecMode
	crossplaneSatisfiedByReadXRD                 = activefacts.CrossplaneSatisfiedByReadXRD
	crossplaneSatisfiedByReadClaim               = activefacts.CrossplaneSatisfiedByReadClaim
	crossplaneSatisfiedByReadComposition         = activefacts.CrossplaneSatisfiedByReadComposition

	listActiveJVMReachabilityFactsQuery   = activefacts.ListActiveJVMReachabilityFactsQuery
	jvmReachabilityDeltaOverlayScopeParam = activefacts.JVMReachabilityDeltaOverlayScopeParam
)

var (
	deltaOverlayBaseFull          = factoverlay.BaseFull
	deriveDeltaOverlayBaseQuery   = factoverlay.DeriveBaseQuery
	countDeltaOverlayFactBranches = factoverlay.CountFactBranches
	placeholderUsed               = factoverlay.PlaceholderUsed

	listActiveCodeCallSymbolDefinitionFactsQuery         = activefacts.ListActiveCodeCallSymbolDefinitionFactsQuery
	listAnchoredActiveCodeCallSymbolDefinitionFactsQuery = activefacts.ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery

	manifestDependencyReadLabels = factoverlay.ManifestDependencyReadLabels
	manifestDependencyReadLabel  = factoverlay.ManifestDependencyReadLabel

	activePackageManifestDependencyQuery = activefacts.ActivePackageManifestDependencyQuery
	appendUniqueFactEnvelopes            = activefacts.AppendUniqueFactEnvelopes
)

type deltaOverlayTarget struct {
	scopeID          string
	generationID     string
	commits          deltachain.Commits
	baseCandidates   []string
	deltaIncremental bool
}

type deltaOverlayTelemetry struct {
	read      string
	subject   string
	spanEvent string
	counter   metric.Int64Counter
}

type deltaOverlayRefusal struct {
	target   deltaOverlayTarget
	outcome  string
	probeErr error
}

type deltaOverlaySnapshot struct {
	store FactStore
	inner *factoverlay.Snapshot
}

func (s FactStore) overlayEnv() factoverlay.Env {
	return factoverlay.Env{
		DB:          s.database,
		Instruments: s.instruments,
		Logger:      s.logger,
	}
}

func toOverlayTarget(t deltaOverlayTarget) factoverlay.Target {
	return factoverlay.Target{
		ScopeID:          t.scopeID,
		GenerationID:     t.generationID,
		Commits:          t.commits,
		BaseCandidates:   t.baseCandidates,
		DeltaIncremental: t.deltaIncremental,
	}
}

func fromOverlayTarget(t factoverlay.Target) deltaOverlayTarget {
	return deltaOverlayTarget{
		scopeID:          t.ScopeID,
		generationID:     t.GenerationID,
		commits:          t.Commits,
		baseCandidates:   t.BaseCandidates,
		deltaIncremental: t.DeltaIncremental,
	}
}

func toOverlayTargets(in []deltaOverlayTarget) []factoverlay.Target {
	out := make([]factoverlay.Target, len(in))
	for i, item := range in {
		out[i] = toOverlayTarget(item)
	}
	return out
}

func fromOverlayTargets(in []factoverlay.Target) []deltaOverlayTarget {
	out := make([]deltaOverlayTarget, len(in))
	for i, item := range in {
		out[i] = fromOverlayTarget(item)
	}
	return out
}

func toOverlayTelemetry(t deltaOverlayTelemetry) factoverlay.Telemetry {
	return factoverlay.Telemetry{
		Read:      t.read,
		Subject:   t.subject,
		SpanEvent: t.spanEvent,
		Counter:   t.counter,
	}
}

func fromOverlayTelemetry(t factoverlay.Telemetry) deltaOverlayTelemetry {
	return deltaOverlayTelemetry{
		read:      t.Read,
		subject:   t.Subject,
		spanEvent: t.SpanEvent,
		counter:   t.Counter,
	}
}

func toOverlayRefusals(in []deltaOverlayRefusal) []factoverlay.Refusal {
	out := make([]factoverlay.Refusal, len(in))
	for i, item := range in {
		out[i] = factoverlay.Refusal{
			Target:   toOverlayTarget(item.target),
			Outcome:  item.outcome,
			ProbeErr: item.probeErr,
		}
	}
	return out
}

func fromOverlayRefusals(in []factoverlay.Refusal) []deltaOverlayRefusal {
	out := make([]deltaOverlayRefusal, len(in))
	for i, item := range in {
		out[i] = deltaOverlayRefusal{
			target:   fromOverlayTarget(item.Target),
			outcome:  item.Outcome,
			probeErr: item.ProbeErr,
		}
	}
	return out
}

func (s FactStore) withDeltaOverlaySnapshot(ctx context.Context, read func(*deltaOverlaySnapshot) error) error {
	return factoverlay.WithSnapshot(ctx, s.overlayEnv(), func(inner *factoverlay.Snapshot) error {
		snap := &deltaOverlaySnapshot{store: s, inner: inner}
		snap.store.database = inner.Env().DB
		return read(snap)
	})
}

func (snapshot *deltaOverlaySnapshot) deltaTargets(ctx context.Context) ([]deltaOverlayTarget, error) {
	targets, err := snapshot.inner.DeltaTargets(ctx)
	if err != nil {
		return nil, err
	}
	return fromOverlayTargets(targets), nil
}

func (s FactStore) overlayDeltaBase(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	targets []deltaOverlayTarget,
	active, base []facts.Envelope,
) ([]facts.Envelope, error) {
	return factoverlay.Base(ctx, s.overlayEnv(), toOverlayTelemetry(sink), toOverlayTargets(targets), active, base)
}

func (s FactStore) overlayDeltaBaseWithRefusals(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	targets []deltaOverlayTarget,
	active, base []facts.Envelope,
) ([]facts.Envelope, []deltaOverlayRefusal, error) {
	loaded, refusals, err := factoverlay.BaseWithRefusals(ctx, s.overlayEnv(), toOverlayTelemetry(sink), toOverlayTargets(targets), active, base)
	return loaded, fromOverlayRefusals(refusals), err
}

func deltaOverlayBaseGenerations(targets []deltaOverlayTarget) ([]string, bool) {
	return factoverlay.BaseGenerations(toOverlayTargets(targets))
}

func (s FactStore) readDeltaOverlayTargets(ctx context.Context) ([]deltaOverlayTarget, error) {
	targets, err := factoverlay.ReadTargets(ctx, s.database)
	if err != nil {
		return nil, err
	}
	return fromOverlayTargets(targets), nil
}

func (s FactStore) recordDeltaOverlayFailure(ctx context.Context, sink deltaOverlayTelemetry) {
	factoverlay.RecordFailure(ctx, toOverlayTelemetry(sink))
}

func (s FactStore) recordManifestDependencyRead(ctx context.Context, query string, started time.Time, rows int) {
	factoverlay.RecordManifestDependencyRead(ctx, s.instruments, query, started, rows)
}

func (s FactStore) manifestDeltaOverlayTelemetry(read string) deltaOverlayTelemetry {
	return fromOverlayTelemetry(factoverlay.ManifestDeltaOverlayTelemetry(s.instruments, read))
}

func manifestDeltaOverlayRefusal(read string, refusals []deltaOverlayRefusal) error {
	return factoverlay.ManifestRefusal(read, toOverlayRefusals(refusals))
}

func crossplaneDeltaOverlayRefusal(read string, refusals []deltaOverlayRefusal) error {
	return factoverlay.CrossplaneRefusal(read, toOverlayRefusals(refusals))
}

// LoadActiveCodeCallSymbolDefinitionFacts loads active file facts whose parsed
// definitions carry one of the requested stable symbol keys.
func (s FactStore) LoadActiveCodeCallSymbolDefinitionFacts(
	ctx context.Context,
	symbolKeys []string,
) ([]facts.Envelope, error) {
	var load codeCallSymbolLoadStats
	hooks := activefacts.CodeCallSymbolLoadHooks{
		OnSplit: func(packageKeys, goKeys, otherKeys int) {
			load = codeCallSymbolLoadStats{
				otherKeys: otherKeys, packageKeys: packageKeys, goKeys: goKeys,
			}
		},
		LoadLegs: func(
			legCtx context.Context,
			inner *factoverlay.Snapshot,
			packageKeys, goKeys, otherKeys []string,
			unanchoredBase, anchoredBase string,
			sink factoverlay.Telemetry,
		) ([]facts.Envelope, []facts.Envelope, error) {
			snap := &deltaOverlaySnapshot{store: s, inner: inner}
			snap.store.database = inner.Env().DB
			return snap.store.loadCodeCallSymbolDefinitionLegRows(
				legCtx, snap, packageKeys, goKeys, otherKeys,
				unanchoredBase, anchoredBase, fromOverlayTelemetry(sink), &load,
			)
		},
		OnDone: func(doneCtx context.Context, err error) {
			load.log(doneCtx, err)
		},
	}
	return activefacts.LoadActiveCodeCallSymbolDefinitionFacts(ctx, s.env(), symbolKeys, hooks)
}

func (s FactStore) loadActiveCodeCallSymbolDefinitionFacts(
	ctx context.Context,
	query string,
	symbolKeys []string,
	producerScopeIDs []string,
	baseGenerationIDs []string,
) ([]facts.Envelope, error) {
	return activefacts.LoadActiveCodeCallSymbolDefinitionFactsPages(ctx, s.database, query, symbolKeys, producerScopeIDs, baseGenerationIDs)
}

// ListActiveCrossplaneXRDFacts loads active CrossplaneXRD content_entity facts
// for cross-scope Crossplane Claim -> XRD SATISFIED_BY correlation.
func (s FactStore) ListActiveCrossplaneXRDFacts(ctx context.Context) ([]facts.Envelope, error) {
	return activefacts.ListActiveCrossplaneXRDFacts(ctx, s.env())
}

// ListActiveCrossplaneSatisfiedByFacts loads everything one Crossplane
// SATISFIED_BY materialization of scopeID resolves.
func (s FactStore) ListActiveCrossplaneSatisfiedByFacts(ctx context.Context, scopeID string) ([]facts.Envelope, error) {
	return activefacts.ListActiveCrossplaneSatisfiedByFacts(ctx, s.env(), scopeID, func(
		compCtx context.Context,
		inner *factoverlay.Snapshot,
		compScopeID string,
	) ([]facts.Envelope, error) {
		snap := &deltaOverlaySnapshot{store: s, inner: inner}
		snap.store.database = inner.Env().DB
		return snap.listCrossplaneCompositionOverlay(compCtx, compScopeID)
	})
}

func (s FactStore) listCrossplaneFactPages(
	ctx context.Context,
	label string,
	query string,
	mode []any,
	lead []any,
	extra ...any,
) ([]facts.Envelope, error) {
	return activefacts.ListCrossplaneFactPages(ctx, s.database, label, query, mode, lead, extra...)
}

func (s FactStore) crossplaneDeltaOverlayTelemetry(read string) deltaOverlayTelemetry {
	return fromOverlayTelemetry(activefacts.CrossplaneDeltaOverlayTelemetry(s.instruments, read))
}

// CrossplaneRedriveDeltaBaseGenerations returns the candidate base generation
// IDs the Crossplane redrive sweep's delta-base leg can reach.
func (s FactStore) CrossplaneRedriveDeltaBaseGenerations(ctx context.Context) ([]string, error) {
	return activefacts.CrossplaneRedriveDeltaBaseGenerations(ctx, s.env())
}

// ListCrossplaneRedriveDeltaBaseTargetScopes runs one page of the Crossplane
// redrive delta-base leg.
func (s FactStore) ListCrossplaneRedriveDeltaBaseTargetScopes(
	ctx context.Context,
	page crossplanestore.CrossplaneRedriveTargetPage,
	baseGenerations []string,
) ([]crossplanestore.CrossplaneRedriveTargetScope, error) {
	return activefacts.ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, s.env(), page, baseGenerations)
}

// ListActiveJVMReachabilityFacts loads active Java/Kotlin/Scala parser and
// SCIP file facts for repositories with Maven or Gradle package evidence.
func (s FactStore) ListActiveJVMReachabilityFacts(
	ctx context.Context,
	filter contractsupply.JVMReachabilityFactFilter,
) ([]facts.Envelope, error) {
	return activefacts.ListActiveJVMReachabilityFacts(ctx, s.env(), filter)
}

// ListActivePackageManifestDependencyFacts loads active, non-tombstoned Git
// manifest dependency entities for the requested ecosystems and package names.
func (s FactStore) ListActivePackageManifestDependencyFacts(
	ctx context.Context,
	ecosystems []string,
	packageNames []string,
) ([]facts.Envelope, error) {
	return activefacts.ListActivePackageManifestDependencyFacts(ctx, s.env(), ecosystems, packageNames)
}

// ListActivePackageManifestDependencyFactsWithRefusals is
// ListActivePackageManifestDependencyFacts for retracting consumers.
func (s FactStore) ListActivePackageManifestDependencyFactsWithRefusals(
	ctx context.Context,
	ecosystems []string,
	packageNames []string,
) ([]facts.Envelope, bool, error) {
	return activefacts.ListActivePackageManifestDependencyFactsWithRefusals(ctx, s.env(), ecosystems, packageNames)
}

func (s FactStore) listManifestDependencyFactsWithQuery(
	ctx context.Context,
	started time.Time,
	packageManagers []string,
	query string,
	packageNames []string,
	refuse bool,
) ([]facts.Envelope, bool, error) {
	return activefacts.ListManifestDependencyFactsWithQuery(ctx, s.env(), started, packageManagers, query, packageNames, refuse)
}
