// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const pendingImpactSecurityAlertReconciliationMaxAttempts = 3

// SecurityAlertReconciliationFactFilter bounds active evidence loading for one
// provider-alert reconciliation intent.
type SecurityAlertReconciliationFactFilter struct {
	RepositoryIDs []string
	PackageIDs    []string
	CVEIDs        []string
	GHSAIDs       []string
}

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

	// On the cap attempt settlement is read before any evidence loads, so a
	// finding that commits during the load is never claimed absent (#8956).
	earlyImpactState, err := h.probeImpactProducerBeforeLoad(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		securityAlertReconciliationTriggerKinds(),
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load security alert facts: %w", err)
	}
	// Load active repository facts BEFORE loadActiveEvidence when trigger
	// envelopes already carry provider alerts (#12420). Provider alerts carry
	// provider-scoped repository_ids (e.g. security-alert:github:<org>/<repo>),
	// while supply_chain_impact_finding_supports stores canonical
	// repository:r_<hash> ids. Resolving matching canonical repository ids into
	// filter.RepositoryIDs preserves the #12346 repository-arm-only SQL bound
	// while ensuring the supports drain actually sees the repo's impact rows.
	repositoriesLoaded := false
	if len(ExtractProviderSecurityAlerts(envelopes)) > 0 {
		repositories, repoErr := h.loadActiveSecurityAlertRepositoryFacts(ctx, envelopes)
		if repoErr != nil {
			return reducercontract.Result{}, fmt.Errorf("load active security alert repository facts: %w", repoErr)
		}
		envelopes = append(envelopes, repositories...)
		repositoriesLoaded = true
	}
	active, err := h.loadActiveEvidence(ctx, securityAlertReconciliationFilter(envelopes))
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load active security alert reconciliation evidence: %w", err)
	}
	envelopes = append(envelopes, active...)
	if !repositoriesLoaded {
		repositories, repoErr := h.loadActiveSecurityAlertRepositoryFacts(ctx, envelopes)
		if repoErr != nil {
			return reducercontract.Result{}, fmt.Errorf("load active security alert repository facts: %w", repoErr)
		}
		envelopes = append(envelopes, repositories...)
	}
	manifestDependencies, err := h.loadActiveSecurityAlertManifestDependencyFacts(ctx, envelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load active security alert manifest dependency facts: %w", err)
	}
	envelopes = append(envelopes, manifestDependencies...)
	envelopes = dedupeSecurityAlertReconciliationEnvelopes(envelopes)

	decisions, quarantined, err := BuildSecurityAlertReconciliationsWithQuarantine(envelopes, h.ExtractManifestConsumptions)
	if err != nil {
		// A non-decode error (a fatal condition factdecode.PartitionDecodeFailures did NOT
		// quarantine, such as an unsupported schema major) fails the whole intent
		// so the durable queue triages it correctly.
		return reducercontract.Result{}, fmt.Errorf("build security alert reconciliations: %w", err)
	}
	// Per-fact isolation: a malformed security_alert.repository_alert fact (one
	// missing its required repository_id identity anchor) is quarantined as a
	// visible input_invalid dead-letter — counter + structured error log — while
	// every valid sibling alert still produces its reconciliation decision.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainSecurityAlertReconciliation, intent.ScopeID, intent.GenerationID, quarantined)
	impactWait, err := h.resolveImpactWait(ctx, intent, decisions, earlyImpactState)
	if err != nil {
		return reducercontract.Result{}, err
	}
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
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write security alert reconciliations: %w", err)
	}

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainSecurityAlertReconciliation,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: securityAlertReconciliationSummary(decisions, writeResult.CanonicalWrites) +
			impactWait.summarySuffix(),
		CanonicalWrites: writeResult.CanonicalWrites,
		SubSignals:      impactWait.subSignals(factdecode.InputInvalidSubSignals(inputInvalidCount)),
	}, nil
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
	if !ok || filter.empty() {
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
	if !hasReconciliationLoader && !hasManifestLoader {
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

func (h SecurityAlertReconciliationHandler) loadActiveSecurityAlertManifestDependencyFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(activePackageManifestDependencyFactLoader)
	if !ok {
		return nil, nil
	}
	ecosystems, packageNames := securityAlertManifestDependencyFilter(envelopes)
	if len(ecosystems) == 0 || len(packageNames) == 0 {
		return nil, nil
	}
	dependencies, err := loader.ListActivePackageManifestDependencyFacts(ctx, ecosystems, packageNames)
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return dependencies, nil
}

func securityAlertReconciliationFilter(envelopes []facts.Envelope) SecurityAlertReconciliationFactFilter {
	var repositoryIDs, packageIDs, cveIDs, ghsaIDs []string
	activeRepos := extractActiveSecurityAlertRepositories(envelopes)
	alerts := ExtractProviderSecurityAlerts(envelopes)
	for _, alert := range alerts {
		for _, repo := range activeRepos {
			if SecurityAlertRepositoryScopeMatches(alert, repo) {
				repositoryIDs = append(repositoryIDs, repo.RepositoryID)
			}
		}
	}
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case facts.SecurityAlertRepositoryAlertFactKind:
			repositoryIDs = append(repositoryIDs, payloadcore.PayloadStr(envelope.Payload, "repository_id"))
			rawPkg := payloadcore.PayloadStr(envelope.Payload, "package_id")
			packageIDs = append(packageIDs, rawPkg, canonicalSecurityAlertPackageID(rawPkg))
			cveIDs = append(cveIDs, payloadcore.PayloadStrings(envelope.Payload, "cve_id", "cve_ids")...)
			ghsaIDs = append(ghsaIDs, payloadcore.PayloadStrings(envelope.Payload, "ghsa_id", "ghsa_ids")...)
		case chain.PackageRegistryPackageFactKind:
			rawPkg := payloadcore.FirstNonBlank(
				payloadcore.PayloadStr(envelope.Payload, "package_id"),
				envelope.ScopeID,
			)
			packageIDs = append(packageIDs, rawPkg, canonicalSecurityAlertPackageID(rawPkg))
		}
	}
	return SecurityAlertReconciliationFactFilter{
		RepositoryIDs: payloadcore.UniqueSortedStrings(repositoryIDs),
		PackageIDs:    payloadcore.UniqueSortedStrings(packageIDs),
		CVEIDs:        payloadcore.UniqueSortedStrings(cveIDs),
		GHSAIDs:       payloadcore.UniqueSortedStrings(ghsaIDs),
	}
}

func extractActiveSecurityAlertRepositories(envelopes []facts.Envelope) []SecurityAlertConsumption {
	var repos []SecurityAlertConsumption
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindRepository || envelope.IsTombstone {
			continue
		}
		repoID := payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(envelope.Payload, "graph_id"),
			payloadcore.PayloadStr(envelope.Payload, "repo_id"),
			payloadcore.PayloadStr(envelope.Payload, "repository_id"),
			payloadcore.RepositoryIDFromReducerScope(envelope.ScopeID),
		)
		if repoID == "" {
			continue
		}
		seenNames := make(map[string]struct{}, 4)
		for _, field := range []string{"name", "repo_slug", "repo_name", "full_name"} {
			candidate := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, field))
			if candidate == "" {
				continue
			}
			key := strings.ToLower(candidate)
			if _, ok := seenNames[key]; ok {
				continue
			}
			seenNames[key] = struct{}{}
			repos = append(repos, SecurityAlertConsumption{
				RepositoryID:   repoID,
				RepositoryName: candidate,
			})
		}
		if len(seenNames) == 0 {
			repos = append(repos, SecurityAlertConsumption{
				RepositoryID: repoID,
			})
		}
	}
	return repos
}

func securityAlertManifestDependencyFilter(envelopes []facts.Envelope) ([]string, []string) {
	alerts := ExtractProviderSecurityAlerts(envelopes)
	if len(alerts) == 0 {
		return nil, nil
	}
	var ecosystems []string
	var packageNames []string
	for _, alert := range alerts {
		ecosystems = append(ecosystems, alert.Ecosystem)
		packageNames = append(packageNames, SecurityAlertPackageNameCandidates(alert)...)
	}
	return payloadcore.UniqueSortedStrings(ecosystems), payloadcore.UniqueSortedStrings(packageNames)
}

func dedupeSecurityAlertReconciliationEnvelopes(envelopes []facts.Envelope) []facts.Envelope {
	if len(envelopes) < 2 {
		return envelopes
	}
	seen := make(map[string]struct{}, len(envelopes))
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		key := strings.TrimSpace(envelope.FactID)
		if key == "" {
			key = strings.Join([]string{
				envelope.ScopeID,
				envelope.GenerationID,
				envelope.FactKind,
			}, "\x00")
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, envelope)
	}
	return out
}

// shouldDeferSecurityAlertReconciliationForPendingImpact reports whether the
// counting wait still applies: a decision waits on impact evidence and the
// handler has not reached its attempt cap.
func shouldDeferSecurityAlertReconciliationForPendingImpact(
	intent reducercontract.Intent,
	decisions []SecurityAlertReconciliationDecision,
) bool {
	return intent.AttemptCount < pendingImpactSecurityAlertReconciliationMaxAttempts &&
		hasPendingImpactDecision(intent, decisions)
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

func (f SecurityAlertReconciliationFactFilter) empty() bool {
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

// securityAlertHasPackageSourceRepositoryFact declares locally rather than
// importing the reducer root's hasPackageSourceRepositoryFact
// (package_source_correlation_handler.go): a short envelope-kind scan
// shared with the package-source-correlation family, which has not moved out
// of root yet (issue #6061).
func securityAlertHasPackageSourceRepositoryFact(envelopes []facts.Envelope) bool {
	for _, envelope := range envelopes {
		if envelope.FactKind == factload.FactKindRepository {
			return true
		}
	}
	return false
}
