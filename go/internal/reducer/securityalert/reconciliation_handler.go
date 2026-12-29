// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const pendingImpactSecurityAlertReconciliationMaxAttempts = 3

// SecurityAlertReconciliationFactFilter bounds active evidence loading for one
// provider-alert reconciliation intent.
type SecurityAlertReconciliationFactFilter = alertmatch.SecurityAlertReconciliationFactFilter

type activeSecurityAlertReconciliationFactLoader interface {
	ListActiveSecurityAlertReconciliationFacts(
		context.Context,
		SecurityAlertReconciliationFactFilter,
	) ([]facts.Envelope, error)
}

// activeRepositoryFactLoader is declared locally rather than imported: the
// concrete loader root wires into every family's handler is the one shared
// factload.FactLoader, and Go interfaces are satisfied structurally, so it
// also satisfies this local declaration without any code duplication.
// Importing a sibling family's copy instead would couple families, and a
// family subpackage may never import the reducer root (issue #6061). See
// internal/reducer/code/taint/graph_ports.go for the established precedent.
type activeRepositoryFactLoader interface {
	ListActiveRepositoryFacts(ctx context.Context) ([]facts.Envelope, error)
}

// activePackageManifestDependencyFactLoader is declared locally for the same
// reason as activeRepositoryFactLoader above.
type activePackageManifestDependencyFactLoader interface {
	ListActivePackageManifestDependencyFacts(
		ctx context.Context,
		ecosystems []string,
		packageNames []string,
	) ([]facts.Envelope, error)
}

// SecurityAlertReconciliationHandler compares provider alerts with owned Eshu
// evidence without publishing supply-chain impact truth.
type SecurityAlertReconciliationHandler struct {
	FactLoader  factload.FactLoader
	Writer      SecurityAlertReconciliationWriter
	Instruments *telemetry.Instruments
	// ExtractManifestConsumptions supplies the manifest/lockfile half of
	// consumption evidence; see [ManifestConsumptionExtractor]. The reducer
	// root wires the concrete implementation (issue #6061). Handle rejects a
	// nil value: unlike the exported builder, the intent path may not fall
	// back to consumption evidence it silently knows is incomplete.
	ExtractManifestConsumptions ManifestConsumptionExtractor
	// ImpactProducerReadiness reports whether the supply_chain_impact work of
	// the intent's scope generation is still in flight (#8827). While it is, a
	// reconciliation waiting on impact evidence defers with the non-counting
	// ImpactInFlightFailureClass instead of spending an attempt. Nil disables
	// the fence and keeps the counting wait only; the reducer root wires the
	// Postgres-backed store, and TestSecurityAlertReconciliationRegistration
	// CarriesTheImpactProducerReadinessSeam fails when that wire is dropped.
	ImpactProducerReadiness ImpactProducerReadiness
	// Now supplies the clock for the producer bound; nil uses time.Now.
	Now func() time.Time
	// Logger receives the impact-wait defer and give-up lines; nil uses
	// slog.Default.
	Logger *slog.Logger
	// ScanningAlertProjector, when set, also projects the generation's Code
	// Scanning and Secret Scanning alerts into
	// security_scanning_alerts_current (#12257). Nil skips it.
	ScanningAlertProjector ScanningAlertProjector
	// GraphProjector, when set, also projects the generation's alerts into
	// the Neo4j supply-chain graph (#12258). Nil skips it.
	GraphProjector SecurityAlertGraphProjector
}

// Handle executes one provider alert reconciliation reducer intent.
func (h SecurityAlertReconciliationHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainSecurityAlertReconciliation {
		return reducercontract.Result{}, fmt.Errorf(
			"security_alert_reconciliation handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("security alert reconciliation fact loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("security alert reconciliation writer is required")
	}
	// The manifest/lockfile bridge is REQUIRED on the reducer intent path, even
	// though BuildSecurityAlertReconciliationsWithQuarantine tolerates a nil
	// extractor so this family's in-package tests can build without importing
	// the reducer root. A nil seam here is not "no manifest evidence available",
	// it is a forgotten wire: every lockfile-only alert silently reconciles as
	// provider_only, that wrong decision is committed as durable truth, and no
	// error, counter, or deferral marks it (the pending-impact defer keys on
	// DependencyEvidenceID, which is exactly what this extractor populates). Fail
	// closed. The reducer root's
	// TestSecurityAlertReconciliationRegistrationCarriesTheManifestConsumptionSeam
	// guards the other side of the same seam.
	if h.ExtractManifestConsumptions == nil {
		return reducercontract.Result{}, fmt.Errorf("security alert reconciliation manifest consumption extractor is required")
	}

	passStart := h.now()
	// On the cap attempt settlement is read before any evidence loads, so a
	// finding that commits during the load is never claimed absent (#8956).
	earlyImpactState, err := h.probeImpactProducerBeforeLoad(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	// Early re-wake defer (Design 2a, #13034): bounded heuristic for an
	// intent whose last failure was ImpactNotReadyFailureClass while the
	// early probe still sees in-flight impact work inside the wait bound.
	// It defers before loading triggers, scanning projection, active
	// evidence, or partial ready writes (even if a full pass would have
	// completed without a pending impact decision); settled probes, first
	// attempts, and bound-exceeded probes fall through to the full pass.
	if intent.Failure != nil && intent.Failure.FailureClass == ImpactNotReadyFailureClass &&
		earlyImpactState.ok && earlyImpactState.state.InFlight() > 0 {
		now := h.now()
		if !impactProducerWaitBoundExceeded(earlyImpactState.state, now) {
			h.recordImpactWait(ctx, ImpactWaitDeferredInFlight)
			h.logImpactWait(ctx, slog.LevelInfo,
				"security alert reconciliation deferred: supply chain impact in flight for the same scope generation",
				intent, ImpactWaitDeferredInFlight, earlyImpactState.state, now)
			return reducercontract.Result{}, impactInFlightError{
				scopeID:      intent.ScopeID,
				generationID: intent.GenerationID,
			}
		}
	}
	partition := parseSecurityAlertPartitionSpec(intent.Payload)
	loadStart := h.now()
	envelopes, triggerLoad, err := h.loadTriggerEnvelopes(ctx, intent, partition)
	loadDur := h.now().Sub(loadStart)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load security alert facts: %w", err)
	}
	// Projected before evaluation, so an impact-wait deferral below never
	// skips it; a retried pass re-projects idempotently.
	scanningQuarantined, err := h.projectSupplyChainAlerts(ctx, intent, partition)
	if err != nil {
		return reducercontract.Result{}, err
	}

	decisions, quarantined, batchCount, alertsLoaded, manifestLoad, extraLoadDur, matchDur, err := h.evaluateEnvelopes(ctx, envelopes, partition.active)
	loadDur += extraLoadDur
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = factdecode.DedupeQuarantined(quarantined, scanningQuarantined)
	// Per-fact isolation: a malformed security_alert.repository_alert fact (one
	// missing its required repository_id identity anchor) is quarantined as a
	// visible input_invalid dead-letter — counter + structured error log — while
	// every valid sibling alert still produces its reconciliation decision.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainSecurityAlertReconciliation, intent.ScopeID, intent.GenerationID, quarantined)
	impactWait, err := h.resolveImpactWait(ctx, intent, decisions, earlyImpactState)
	if err != nil {
		if !isSecurityAlertImpactWaitDeferral(err) {
			return reducercontract.Result{}, err
		}
		// Incremental readback (#12475): when an org-wide pass carries already-final
		// decisions (matched, dismissed, fixed, stale, provider_only, unsupported,
		// ambiguous) alongside decisions waiting on a backlogged supply_chain_impact
		// item, persist the ready decisions before deferring so reducer_readback
		// flips available instead of starving at zero facts across 30-minute cycles.
		readyDecisions, waitingCount := splitReadyDecisions(decisions)
		var writeDur time.Duration
		written := 0
		outcome := "deferred"
		if len(readyDecisions) > 0 {
			writeStart := h.now()
			writeResult, writeErr := h.Writer.WriteSecurityAlertReconciliations(ctx, SecurityAlertReconciliationWrite{
				IntentID:     intent.IntentID,
				ScopeID:      intent.ScopeID,
				GenerationID: intent.GenerationID,
				SourceSystem: intent.SourceSystem,
				Cause:        intent.Cause,
				Decisions:    readyDecisions,
			})
			writeDur = h.now().Sub(writeStart)
			if writeErr != nil {
				return reducercontract.Result{}, errors.Join(fmt.Errorf("write ready security alert reconciliations: %w", writeErr), err)
			}
			written = writeResult.FactsWritten
			if written == 0 {
				written = len(readyDecisions)
			}
			outcome = "partial_write_deferred"
		}
		h.logReconciliationProgress(ctx, intent, reconciliationPassTelemetry{
			partition:        partition,
			triggerLoad:      triggerLoad,
			manifestLoad:     manifestLoad,
			batches:          batchCount,
			alertsLoaded:     alertsLoaded,
			alertsAdmitted:   len(decisions),
			decisionsWritten: written,
			waitingImpact:    waitingCount,
			loadDuration:     loadDur,
			matchDuration:    matchDur,
			writeDuration:    writeDur,
			totalDuration:    h.now().Sub(passStart),
			outcome:          outcome,
		})
		return reducercontract.Result{}, err
	}
	writeStart := h.now()
	writeResult, err := h.Writer.WriteSecurityAlertReconciliations(ctx, SecurityAlertReconciliationWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Decisions:    decisions,
		// Empty unless the handler gave up (#8956): a settled producer is a
		// genuine no-match and its rows keep the pre-#8956 payload.
		ImpactWaitOutcome: impactWait.giveUp,
	})
	writeDur := h.now().Sub(writeStart)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write security alert reconciliations: %w", err)
	}
	written := writeResult.FactsWritten
	if written == 0 {
		written = len(decisions)
	}
	passStats := reconciliationPassTelemetry{
		partition:        partition,
		triggerLoad:      triggerLoad,
		manifestLoad:     manifestLoad,
		batches:          batchCount,
		alertsLoaded:     alertsLoaded,
		alertsAdmitted:   len(decisions),
		decisionsWritten: written,
		loadDuration:     loadDur,
		matchDuration:    matchDur,
		writeDuration:    writeDur,
		totalDuration:    h.now().Sub(passStart),
		outcome:          "succeeded",
	}
	h.logReconciliationProgress(ctx, intent, passStats)

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainSecurityAlertReconciliation,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: securityAlertReconciliationSummary(decisions, writeResult.CanonicalWrites) +
			impactWait.summarySuffix(),
		CanonicalWrites: writeResult.CanonicalWrites,
		SubDurations:    passStats.subDurations(),
		SubSignals:      passStats.subSignals(impactWait.subSignals(factdecode.InputInvalidSubSignals(inputInvalidCount))),
	}, nil
}

func (h SecurityAlertReconciliationHandler) evaluateEnvelopes(
	ctx context.Context,
	envelopes []facts.Envelope,
	partitioned bool,
) ([]SecurityAlertReconciliationDecision, []factdecode.QuarantinedFact, int, int, string, time.Duration, time.Duration, error) {
	var (
		loadDur      time.Duration
		matchDur     time.Duration
		manifestLoad = manifestLoadNone
	)
	triggerAlerts := ExtractProviderSecurityAlerts(envelopes)
	if len(triggerAlerts) == 0 {
		loadStart := h.now()
		active, err := h.loadActiveEvidence(ctx, securityAlertReconciliationFilter(envelopes))
		if err != nil {
			return nil, nil, 1, 0, manifestLoad, h.now().Sub(loadStart), 0, fmt.Errorf("load active security alert reconciliation evidence: %w", err)
		}
		envelopes = append(envelopes, active...)
		repositories, repoErr := h.loadActiveSecurityAlertRepositoryFacts(ctx, envelopes)
		if repoErr != nil {
			return nil, nil, 1, 0, manifestLoad, h.now().Sub(loadStart), 0, fmt.Errorf("load active security alert repository facts: %w", repoErr)
		}
		envelopes = append(envelopes, repositories...)
		var manifestDependencies []facts.Envelope
		manifestDependencies, manifestLoad, err = h.loadActiveSecurityAlertManifestDependencyFactsFleet(ctx, envelopes)
		if err != nil {
			return nil, nil, 1, 0, manifestLoad, h.now().Sub(loadStart), 0, fmt.Errorf("load active security alert manifest dependency facts: %w", err)
		}
		envelopes = append(envelopes, manifestDependencies...)
		envelopes = dedupeSecurityAlertReconciliationEnvelopes(envelopes)
		loadDur = h.now().Sub(loadStart)

		matchStart := h.now()
		decisions, quarantined, err := BuildSecurityAlertReconciliationsWithQuarantine(envelopes, h.ExtractManifestConsumptions)
		matchDur = h.now().Sub(matchStart)
		if err != nil {
			return nil, nil, 1, 0, manifestLoad, loadDur, matchDur, fmt.Errorf("build security alert reconciliations: %w", err)
		}
		return decisions, quarantined, 1, len(decisions) + len(quarantined), manifestLoad, loadDur, matchDur, nil
	}

	// Load active repository facts ONCE before per-batch active-evidence loads
	// (#12420, #12475). Provider alerts carry provider-scoped repository_ids
	// while supply_chain_impact_finding_supports stores canonical repository ids.
	repoLoadStart := h.now()
	repositories, repoErr := h.loadActiveSecurityAlertRepositoryFacts(ctx, envelopes)
	loadDur += h.now().Sub(repoLoadStart)
	if repoErr != nil {
		return nil, nil, 0, len(triggerAlerts), manifestLoad, loadDur, 0, fmt.Errorf("load active security alert repository facts: %w", repoErr)
	}
	repoIndex := newSecurityAlertActiveRepoIndex(repositories)

	batches := splitTriggerEnvelopesIntoBatches(envelopes)
	allDecisions := make([]SecurityAlertReconciliationDecision, 0, len(triggerAlerts))
	var allQuarantined []factdecode.QuarantinedFact
	manifestCache := make(map[string][]facts.Envelope)

	for _, batchEnvelopes := range batches {
		batchLoadStart := h.now()
		filter := securityAlertReconciliationFilterWithRepoIndex(batchEnvelopes, repoIndex)
		active, err := h.loadActiveEvidence(ctx, filter)
		if err != nil {
			return nil, nil, 0, 0, manifestLoad, 0, 0,
				fmt.Errorf("load active security alert reconciliation evidence: %w", err)
		}
		active = stripForeignActiveSecurityAlerts(active, batchEnvelopes)
		combined := make([]facts.Envelope, 0, len(batchEnvelopes)+len(active)+len(repositories))
		combined = append(combined, batchEnvelopes...)
		combined = append(combined, active...)
		combined = append(combined, repositories...)
		manifestDependencies, batchManifestLoad, err := h.loadActiveSecurityAlertManifestDependencyFacts(
			ctx, combined, repoIndex, manifestCache,
		)
		if err != nil {
			return nil, nil, 0, 0, batchManifestLoad, 0, 0,
				fmt.Errorf("load active security alert manifest dependency facts: %w", err)
		}
		if manifestLoad == manifestLoadNone || batchManifestLoad == manifestLoadPackageFleet {
			manifestLoad = batchManifestLoad
		}
		combined = append(combined, manifestDependencies...)
		combined = dedupeSecurityAlertReconciliationEnvelopes(combined)
		loadDur += h.now().Sub(batchLoadStart)

		matchStart := h.now()
		decisions, quarantined, err := BuildSecurityAlertReconciliationsWithQuarantine(combined, h.ExtractManifestConsumptions)
		matchDur += h.now().Sub(matchStart)
		if err != nil {
			return nil, nil, len(batches), len(triggerAlerts), manifestLoad, loadDur, matchDur, fmt.Errorf("build security alert reconciliations: %w", err)
		}
		allDecisions = append(allDecisions, decisions...)
		allQuarantined = append(allQuarantined, quarantined...)
	}
	if len(batches) > 1 {
		sortSecurityAlertReconciliationDecisions(allDecisions)
	}
	return allDecisions, allQuarantined, len(batches), len(triggerAlerts) + len(allQuarantined), manifestLoad, loadDur, matchDur, nil
}

func securityAlertReconciliationTriggerKinds() []string {
	return []string{
		facts.SecurityAlertRepositoryAlertFactKind,
		chain.PackageRegistryPackageFactKind,
	}
}

func (h SecurityAlertReconciliationHandler) loadActiveEvidence(
	ctx context.Context,
	filter SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(activeSecurityAlertReconciliationFactLoader)
	if !ok || securityAlertFilterEmpty(filter) {
		return nil, nil
	}
	envelopes, err := loader.ListActiveSecurityAlertReconciliationFacts(ctx, filter)
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return envelopes, nil
}

func (h SecurityAlertReconciliationHandler) loadActiveSecurityAlertRepositoryFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(activeRepositoryFactLoader)
	if !ok || securityAlertHasPackageSourceRepositoryFact(envelopes) {
		return nil, nil
	}
	_, hasReconciliationLoader := h.FactLoader.(activeSecurityAlertReconciliationFactLoader)
	_, hasManifestLoader := h.FactLoader.(activePackageManifestDependencyFactLoader)
	_, hasScopedManifestLoader := h.FactLoader.(activeRepositoryManifestDependencyFactLoader)
	if !hasReconciliationLoader && !hasManifestLoader && !hasScopedManifestLoader {
		return nil, nil
	}
	if len(ExtractProviderSecurityAlerts(envelopes)) == 0 {
		return nil, nil
	}
	repositories, err := loader.ListActiveRepositoryFacts(telemetry.ContextWithRepositoryCatalogDomain(ctx, string(reducercontract.DomainSecurityAlertReconciliation)))
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return repositories, nil
}

func isSecurityAlertImpactWaitDeferral(err error) bool {
	var inFlight impactInFlightError
	if errors.As(err, &inFlight) {
		return true
	}
	var retryable retryableSecurityAlertReconciliationEvidenceError
	return errors.As(err, &retryable)
}

func impactProducingSecurityAlertReconciliation(intent reducercontract.Intent) bool {
	return strings.EqualFold(strings.TrimSpace(intent.SourceSystem), "package_registry") ||
		strings.EqualFold(strings.TrimSpace(intent.Cause), "package registry identity observed") ||
		strings.EqualFold(strings.TrimSpace(intent.SourceSystem), "security_alert") ||
		strings.EqualFold(strings.TrimSpace(intent.Cause), "provider security alert evidence observed")
}

// firstWaitingPackage names the first package whose decision waits on impact
// evidence (decisionWaitsOnImpactEvidence), so a defer or give-up never blames a
// decision that already carries impact evidence.
func firstWaitingPackage(decisions []SecurityAlertReconciliationDecision) string {
	for _, decision := range decisions {
		if decisionWaitsOnImpactEvidence(decision) {
			return strings.TrimSpace(decision.PackageID)
		}
	}
	return ""
}

type retryableSecurityAlertReconciliationEvidenceError struct {
	packageID string
}

func (e retryableSecurityAlertReconciliationEvidenceError) Error() string {
	if strings.TrimSpace(e.packageID) == "" {
		return "security alert reconciliation waiting for package impact evidence"
	}
	return fmt.Sprintf("security alert reconciliation waiting for package impact evidence: %s", e.packageID)
}

func (retryableSecurityAlertReconciliationEvidenceError) Retryable() bool {
	return true
}

// ExpectedWait marks the pending-impact defer as a designed wait, so the
// reducer records an attempt with budget left as deferred at WARN, not failed
// at ERROR (#8826). It does not change the retry budget: the queue still counts
// every attempt.
func (retryableSecurityAlertReconciliationEvidenceError) ExpectedWait() bool {
	return true
}

func (retryableSecurityAlertReconciliationEvidenceError) FailureClass() string {
	return "security_alert_reconciliation_waiting_for_impact"
}

func securityAlertFilterEmpty(f SecurityAlertReconciliationFactFilter) bool {
	return len(f.RepositoryIDs) == 0 && len(f.PackageIDs) == 0 &&
		len(f.CVEIDs) == 0 && len(f.GHSAIDs) == 0
}

func securityAlertReconciliationSummary(
	decisions []SecurityAlertReconciliationDecision,
	canonicalWrites int,
) string {
	counts := make(map[SecurityAlertReconciliationStatus]int, 6)
	for _, decision := range decisions {
		counts[decision.Status]++
	}
	return fmt.Sprintf(
		"security alert reconciliations evaluated=%d matched=%d unmatched=%d stale=%d dismissed=%d fixed=%d provider_only=%d canonical_writes=%d",
		len(decisions),
		counts[SecurityAlertReconciliationMatched],
		counts[SecurityAlertReconciliationUnmatched],
		counts[SecurityAlertReconciliationStale],
		counts[SecurityAlertReconciliationDismissed],
		counts[SecurityAlertReconciliationFixed],
		counts[SecurityAlertReconciliationProviderOnly],
		canonicalWrites,
	)
}
