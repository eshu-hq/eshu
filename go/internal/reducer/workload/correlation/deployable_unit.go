// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
)

const deployableUnitCorrelationFallbackThreshold = 0.90

// DeployableUnitCorrelationHandler reduces one intent into evidence-backed
// candidate evaluation and admitted exact deployable-unit correlation edges.
//
// Bump reducercontract.DeployableUnitCorrelationLogicVersion with any change
// that can write a different graph or admission decision from the same facts
// and resolved input. That covers this handler and everything its output
// passes through: workload.ExtractWorkloadCandidates, ExtractDeployableUnitCorrelationRows
// and workload.ApplyResolvedDeploymentSources, evaluateDeployableUnitCandidates with
// the correlation rule packs and engine it calls, the admission-decision
// mapping, and the edge row shape materializeDeployableUnitEdges writes. The
// reopen gate (#8283) re-runs only items whose input changed or whose recorded
// version differs, so a logic fix without a bump never reaches unchanged items.
//
// A success records its reopen fingerprint only after EdgeVerifier reads
// every admitted edge back (verified success): an edge lost at write time
// fails the run instead of closing the item. An edge lost after a verified
// write is repaired by the #8316 paths: both Repository deleters invalidate
// the item's fingerprint right after the graph commit (push), and the
// maintenance pass gap reconciliation deletes the fingerprint rows of
// admitted anchors the graph left edgeless, so the same pass re-opens them.
type DeployableUnitCorrelationHandler struct {
	FactLoader              load.FactLoader
	ResolvedLoader          workload.ResolvedRelationshipLoader
	PhasePublisher          readiness.PhasePublisher
	EdgeWriter              model.EdgeWriter
	AdmissionDecisionWriter decision.AdmissionDecisionWriter
	AdmissionDecisionNow    func() time.Time
	// ResolutionActiveLookup backs the resolution-readiness gate
	// (ownResolutionGenerationReady): the intent defers while its own
	// relationship generation is inactive, so evaluation never succeeds on
	// a partial resolved set. Nil keeps the gate open for test wiring.
	// This is the shared relationship-generation fence also backing the
	// repo-dependency lane, so main.go wires the same lookup value here.
	ResolutionActiveLookup accepted.RelationshipGenerationActiveLookup
	// ResolutionsCompleteLookup backs the corpus-wide resolution-readiness
	// gate: the intent defers while any active scope's current relationship
	// generation is inactive, because the by-repos resolved read merges
	// foreign scopes the own-generation check cannot see (#6184). Nil keeps
	// the gate open for test wiring; main.go wires the Postgres lookup here.
	ResolutionsCompleteLookup accepted.RelationshipGenerationsCompleteLookup
	// IncompleteScopesLookup best-effort names the scopes holding the fence
	// on a deferral, so the error is actionable instead of opaque (#6730).
	// Nil-safe: a nil lookup or a lookup error simply omits the holder list.
	IncompleteScopesLookup accepted.RelationshipGenerationsIncompleteScopesLookup
	// ResolutionProducerLookup reads the own generation's deployment_mapping
	// producer when the own gate is closed (#7597). Nil keeps the plain
	// deferral for test wiring; see crossrepo.EvaluateOwnGate.
	ResolutionProducerLookup repo.ProducerLookup
	// CanonicalQuiescence keeps graph writes behind repository projection.
	CanonicalQuiescence dependency.CanonicalCodeQuiescenceChecker
	// ReopenFingerprintRecorder stores the fenced read's input fingerprint
	// on success, after every graph write, so the deferred-maintenance reopen
	// leaves an unchanged item succeeded (#8283). Nil records nothing and
	// every success keeps its unconditional reopen.
	ReopenFingerprintRecorder reducercontract.DeployableUnitReopenFingerprintRecorder
	// EdgeVerifier proves every admitted edge landed before the admission
	// decisions and the reopen fingerprint are written (#8283). Nil skips
	// verification and therefore records no fingerprint.
	EdgeVerifier DeployableUnitEdgeVerifier
	// Logger receives the bound-expiry WARN emitted when a shared-edge target
	// stays absent past the wait bound (#7268). main.go wires the reducer's
	// structured logger so the WARN carries its trace and service fields; nil
	// falls back to slog.Default(), kept for test wiring only.
	Logger *slog.Logger
}

// Handle executes the deployable-unit correlation reduction path.
func (h DeployableUnitCorrelationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainDeployableUnitCorrelation {
		return reducercontract.Result{}, fmt.Errorf(
			"deployable unit correlation handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("deployable unit correlation fact loader is required")
	}

	// Fail fast and retain the ownership key used by empty-result retraction.
	entityKeys, err := deployableUnitCorrelationEntityKeys(intent)
	if err != nil {
		return reducercontract.Result{}, err
	}

	envelopes, err := workload.LoadWorkloadCandidateFacts(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for deployable unit correlation: %w", err)
	}

	// Extracted once and reused for both the resolved-relationship lookup and
	// the row extraction below -- workload.ExtractWorkloadCandidates re-derives the
	// same candidates from the same envelopes each time it runs, so calling
	// it twice per intent was pure wasted CPU on this reducer path (#5993
	// review).
	candidates, _ := workload.ExtractWorkloadCandidates(envelopes)

	// Fail closed before the resolved-relationship read: both feeds are partial
	// until resolutions complete corpus-wide, and success is never reopened.
	// A dead-lettered own producer counts instead of deferring (#7597).
	gate := repo.EvaluateOwnGate(ctx, h.ResolutionActiveLookup, h.ResolutionProducerLookup,
		intent, len(candidates) > 0, time.Now().UTC())
	if gate.Err != nil {
		return reducercontract.Result{}, gate.Err
	}
	if !gate.Ready {
		return reducercontract.Result{}, deployableUnitCorrelationResolutionNotReadyError{
			scopeID: intent.ScopeID, generationID: intent.GenerationID, producerDetail: gate.ProducerDetail,
		}
	}
	if err := dependency.DeployableUnitCanonicalReposReady(ctx, h.CanonicalQuiescence, intent, len(candidates) > 0); err != nil {
		return reducercontract.Result{}, err
	}
	// The corpus fence and the foreign read share one statement snapshot when
	// the store offers it (#6740); see the workload loader for the rationale.
	read, err := readDeployableUnitRestrictedInput(ctx, h.ResolvedLoader, h.ResolutionsCompleteLookup, intent, candidates)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load resolved relationships for deployable unit correlation: %w", err)
	}
	if err := deployableUnitCorpusFenceDeferral(ctx, h.IncompleteScopesLookup, intent, read); err != nil {
		return reducercontract.Result{}, err
	}
	resolved := read.resolved
	if h.ResolvedLoader != nil {
		// A second, independent pass over resolved purely for diagnostics
		// (#6149 follow-up item 6) -- ExtractDeployableUnitCorrelationRows
		// below stays side-effect-free for Ifá's direct-call contract, so
		// this logs from Handle itself rather than from inside that seam.
		workload.LogDeploymentSourceGuardStats(ctx, string(intent.Domain), intent.ScopeID, intent.GenerationID, resolved)
	}

	// Same pure seam Ifá's deployable_unit_edges vacuity guard calls (#5993),
	// so production and the conformance proof cannot silently diverge. `nil`
	// preserves the pre-refactor behavior exactly: CreatedAt was always real
	// time.Now().UTC(), never h.AdmissionDecisionNow (a distinct clock for a
	// distinct field, admission_decision_mapping_test.go's fixed-clock cases
	// must stay unaffected by this row's CreatedAt).
	edgeRows, evaluation, selection, err := ExtractDeployableUnitCorrelationRows(intent, candidates, resolved, nil)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if len(evaluation.Results) == 0 {
		if err := h.retractDeployableUnitEdges(
			ctx,
			deployableUnitRetractRowsFromFacts(intent, envelopes, entityKeys),
		); err != nil {
			return reducercontract.Result{}, err
		}
		if err := readiness.PublishIntentGraphPhase(
			ctx,
			h.PhasePublisher,
			intent,
			readiness.KeyspaceDeployableUnitUID,
			readiness.PhaseDeployableUnitCorrelation,
			time.Now().UTC(),
		); err != nil {
			return reducercontract.Result{}, err
		}
		if err := h.recordReopenFingerprint(ctx, intent, read); err != nil {
			return reducercontract.Result{}, err
		}
		// Refine the raw filter reason before logging so a foreign-key zero
		// reads as foreign_key_expected, mirroring the workload-materialization
		// path (#7384 Q4): the filter itself reports no_key_match and only a
		// caller holding the scope repository set can tell the two apart.
		selection.Reason = refineCandidateSelectionReason(selection, intent.EntityKeys, repositoryGraphIDsFromEnvelopes(envelopes))
		logDeployableUnitCorrelationCompleted(ctx, h.Logger, intent, selection, 0)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          reducercontract.DomainDeployableUnitCorrelation,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "no deployable unit candidates found (" + string(selection.Reason) + ")",
		}, nil
	}

	summary := correlation.BuildSummary(evaluation)
	evaluatedCandidateCount := len(evaluation.Results)
	canonicalWrites, err := h.materializeDeployableUnitEdges(ctx, edgeRows)
	if err != nil {
		return reducercontract.Result{}, workload.BoundSharedEdgeTargetDeferral(err, intent, time.Now().UTC(), h.Logger)
	}
	verified, err := h.verifyDeployableUnitEdges(ctx, edgeRows)
	if err != nil {
		return reducercontract.Result{}, workload.BoundSharedEdgeTargetDeferral(err, intent, time.Now().UTC(), h.Logger)
	}
	if err := h.writeDeployableUnitAdmissionDecisions(ctx, intent, evaluation, canonicalWrites); err != nil {
		return reducercontract.Result{}, err
	}
	if err := readiness.PublishIntentGraphPhase(
		ctx,
		h.PhasePublisher,
		intent,
		readiness.KeyspaceDeployableUnitUID,
		readiness.PhaseDeployableUnitCorrelation,
		time.Now().UTC(),
	); err != nil {
		return reducercontract.Result{}, err
	}
	if verified {
		if err := h.recordReopenFingerprint(ctx, intent, read); err != nil {
			return reducercontract.Result{}, err
		}
	}

	// Same refinement as the zero path above: a no-op for key_match, kept
	// at both log call sites so the two cannot drift apart.
	selection.Reason = refineCandidateSelectionReason(selection, intent.EntityKeys, repositoryGraphIDsFromEnvelopes(envelopes))
	logDeployableUnitCorrelationCompleted(ctx, h.Logger, intent, selection, len(edgeRows))
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainDeployableUnitCorrelation,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: deployableUnitCorrelationSummary(evaluatedCandidateCount, summary),
		CanonicalWrites: canonicalWrites,
	}, nil
}

func evaluateDeployableUnitCandidates(
	intent reducercontract.Intent,
	candidates []workload.WorkloadCandidate,
) (engine.Evaluation, error) {
	var merged engine.Evaluation

	for _, candidate := range candidates {
		pack := deployableUnitRulePack(candidate)
		modelCandidates := deployableUnitModelCandidates(intent, candidate)
		evaluation, err := engine.Evaluate(pack, modelCandidates)
		if err != nil {
			return engine.Evaluation{}, fmt.Errorf(
				"evaluate deployable unit candidate %q: %w",
				candidate.RepoName,
				err,
			)
		}
		merged.OrderedRuleNames = append(merged.OrderedRuleNames, evaluation.OrderedRuleNames...)
		merged.Results = append(merged.Results, evaluation.Results...)
	}

	return merged, nil
}

func deployableUnitRulePack(candidate workload.WorkloadCandidate) rules.RulePack {
	switch {
	case workload.HasProvenance(
		candidate.Provenance,
		"argocd_application_source",
		"argocd_applicationset_deploy_source",
		"argocd_applicationset_template_source",
	):
		return rules.ArgoCDRulePack()
	case workload.HasProvenance(candidate.Provenance, "kustomize_resource"):
		return rules.KustomizeRulePack()
	case workload.HasProvenance(candidate.Provenance, "helm_deployment"):
		return rules.HelmRulePack()
	case workload.HasProvenance(candidate.Provenance, "jenkins_pipeline") &&
		workload.HasProvenance(candidate.Provenance, "dockerfile_runtime"):
		return rules.JenkinsRulePack()
	case workload.HasProvenance(candidate.Provenance, "github_actions_workflow") &&
		workload.HasProvenance(candidate.Provenance, "dockerfile_runtime"):
		return rules.GitHubActionsRulePack()
	case workload.HasProvenance(candidate.Provenance, "dockerfile_runtime"):
		return rules.DockerfileRulePack()
	case workload.HasProvenance(candidate.Provenance, "docker_compose_runtime"):
		return rules.DockerComposeRulePack()
	case workload.HasProvenance(candidate.Provenance, "cloudformation_template"):
		return rules.CloudFormationRulePack()
	case workload.HasProvenance(candidate.Provenance, "jenkins_pipeline"):
		return rules.JenkinsRulePack()
	case workload.HasProvenance(candidate.Provenance, "github_actions_workflow"):
		return rules.GitHubActionsRulePack()
	default:
		return rules.RulePack{
			Name:                   "deployable-unit-fallback",
			MinAdmissionConfidence: deployableUnitCorrelationFallbackThreshold,
			Rules: []rules.Rule{
				{Name: "extract-normalized-deployable-unit-key", Kind: rules.RuleKindExtractKey, Priority: 10},
				{Name: "match-evidence-within-bounded-scope", Kind: rules.RuleKindMatch, Priority: 20, MaxMatches: 8},
				{Name: "derive-admission-shape", Kind: rules.RuleKindDerive, Priority: 30},
				{Name: "admit-strong-runtime-evidence", Kind: rules.RuleKindAdmit, Priority: 40},
				{Name: "explain-correlation-decision", Kind: rules.RuleKindExplain, Priority: 50},
			},
		}
	}
}

func deployableUnitModelCandidates(
	intent reducercontract.Intent,
	candidate workload.WorkloadCandidate,
) []correlationmodel.Candidate {
	unitKeys := deployableUnitKeys(candidate)
	modelCandidates := make([]correlationmodel.Candidate, 0, len(unitKeys))
	for _, unitKey := range unitKeys {
		modelCandidates = append(modelCandidates, deployableUnitModelCandidate(intent, candidate, unitKey, len(unitKeys) > 1))
	}
	return modelCandidates
}

func deployableUnitModelCandidate(
	intent reducercontract.Intent,
	candidate workload.WorkloadCandidate,
	unitKey string,
	ambiguous bool,
) correlationmodel.Candidate {
	evidence := make([]correlationmodel.EvidenceAtom, 0, len(candidate.Provenance)+len(candidate.ResourceKinds)+len(candidate.Namespaces)+2)
	confidence := workload.NormalizedCandidateConfidence(candidate.Confidence)
	if ambiguous && !deployableUnitMatchesPrimaryIdentity(candidate, unitKey) {
		confidence = boundedAmbiguousDeployableUnitConfidence(confidence)
	}
	evidence = append(evidence, correlationmodel.EvidenceAtom{
		ID:           fmt.Sprintf("%s:%s:repo", intent.IntentID, candidate.RepoID),
		SourceSystem: intent.SourceSystem,
		EvidenceType: "repository_identity",
		ScopeID:      intent.ScopeID,
		Key:          "repo_id",
		Value:        candidate.RepoID,
		Confidence:   confidence,
	})
	evidence = append(evidence, correlationmodel.EvidenceAtom{
		ID:           fmt.Sprintf("%s:%s:unit", intent.IntentID, candidate.RepoID),
		SourceSystem: intent.SourceSystem,
		EvidenceType: "deployable_unit_key",
		ScopeID:      intent.ScopeID,
		Key:          "deployable_unit_key",
		Value:        unitKey,
		Confidence:   confidence,
	})
	evidence = append(evidence, deployableUnitStructuralEvidence(intent, candidate, unitKey, confidence)...)
	for idx, provenance := range candidate.Provenance {
		evidence = append(evidence, correlationmodel.EvidenceAtom{
			ID:           fmt.Sprintf("%s:%s:%d", intent.IntentID, candidate.RepoID, idx),
			SourceSystem: intent.SourceSystem,
			EvidenceType: strings.TrimSpace(provenance),
			ScopeID:      intent.ScopeID,
			Key:          "repo_name",
			Value:        candidate.RepoName,
			Confidence:   confidence,
		})
	}
	for idx, kind := range candidate.ResourceKinds {
		evidence = append(evidence, correlationmodel.EvidenceAtom{
			ID:           fmt.Sprintf("%s:%s:resource-kind:%d", intent.IntentID, candidate.RepoID, idx),
			SourceSystem: intent.SourceSystem,
			EvidenceType: "resource_kind",
			ScopeID:      intent.ScopeID,
			Key:          "resource_kind",
			Value:        kind,
			Confidence:   confidence,
		})
	}
	for idx, namespace := range candidate.Namespaces {
		evidence = append(evidence, correlationmodel.EvidenceAtom{
			ID:           fmt.Sprintf("%s:%s:namespace:%d", intent.IntentID, candidate.RepoID, idx),
			SourceSystem: intent.SourceSystem,
			EvidenceType: "namespace",
			ScopeID:      intent.ScopeID,
			Key:          "namespace",
			Value:        namespace,
			Confidence:   confidence,
		})
	}
	for idx, deploymentRepoID := range workload.CandidateDeploymentRepoIDs(candidate) {
		evidence = append(evidence, correlationmodel.EvidenceAtom{
			ID:           fmt.Sprintf("%s:%s:deploy-repo:%d", intent.IntentID, candidate.RepoID, idx),
			SourceSystem: intent.SourceSystem,
			EvidenceType: "deployment_repo",
			ScopeID:      intent.ScopeID,
			Key:          "deployment_repo_id",
			Value:        deploymentRepoID,
			Confidence:   confidence,
		})
	}

	return correlationmodel.Candidate{
		ID:             fmt.Sprintf("deployable-unit:%s:%s", candidate.RepoID, unitKey),
		Kind:           "deployable_unit",
		CorrelationKey: fmt.Sprintf("%s:%s", candidate.RepoID, unitKey),
		Confidence:     confidence,
		State:          correlationmodel.CandidateStateProvisional,
		Evidence:       evidence,
	}
}

func deployableUnitStructuralEvidence(
	intent reducercontract.Intent,
	candidate workload.WorkloadCandidate,
	unitKey string,
	confidence float64,
) []correlationmodel.EvidenceAtom {
	evidence := make([]correlationmodel.EvidenceAtom, 0, 4)
	for _, provenance := range candidate.Provenance {
		var (
			evidenceType string
			key          string
			value        string
		)
		switch {
		case strings.HasPrefix(provenance, "dockerfile_runtime"):
			evidenceType = "dockerfile"
			key = "image"
			value = unitKey
		case strings.HasPrefix(provenance, "docker_compose_runtime"):
			evidenceType = "docker_compose"
			key = "service"
			value = unitKey
		case strings.HasPrefix(provenance, "argocd_application"):
			evidenceType = "argocd"
			key = "application"
			value = unitKey
		case strings.HasPrefix(provenance, "kustomize_resource"):
			evidenceType = "kustomize"
			key = "resource"
			value = unitKey
		case strings.HasPrefix(provenance, "helm_deployment"):
			evidenceType = "helm"
			key = "release"
			value = unitKey
		case strings.HasPrefix(provenance, "jenkins_pipeline"):
			evidenceType = "jenkins"
			key = "repository"
			value = candidate.RepoName
		case strings.HasPrefix(provenance, "github_actions_workflow"):
			evidenceType = "github_actions"
			key = "repository"
			value = candidate.RepoName
		case strings.HasPrefix(provenance, "terraform"):
			evidenceType = "terraform_config"
			key = "module"
			value = unitKey
		case strings.HasPrefix(provenance, "cloudformation_template"):
			evidenceType = "cloudformation"
			key = "stack"
			value = unitKey
		default:
			continue
		}
		evidence = append(evidence, correlationmodel.EvidenceAtom{
			ID:           fmt.Sprintf("%s:%s:struct:%s:%s", intent.IntentID, candidate.RepoID, evidenceType, key),
			SourceSystem: intent.SourceSystem,
			EvidenceType: evidenceType,
			ScopeID:      intent.ScopeID,
			Key:          key,
			Value:        value,
			Confidence:   confidence,
		})
	}
	return evidence
}

// recordReopenFingerprint stores the input fingerprint of a run that is about
// to succeed, fenced on its exact claim (#8283). It runs after every graph
// write, so a crash before it leaves the previous row, which no longer
// matches and re-opens the item. An unclaimed run (no ClaimedAt) records
// nothing: without a claim there is nothing to fence the write on.
func (h DeployableUnitCorrelationHandler) recordReopenFingerprint(
	ctx context.Context,
	intent reducercontract.Intent,
	read corpusFencedResolvedRead,
) error {
	if h.ReopenFingerprintRecorder == nil || !read.fingerprinted || intent.ClaimedAt == nil {
		return nil
	}
	if err := h.ReopenFingerprintRecorder.RecordDeployableUnitReopenFingerprint(
		ctx, intent.IntentID, intent.ClaimedAt.UTC(), read.fingerprint,
	); err != nil {
		return fmt.Errorf("record deployable unit reopen fingerprint: %w", err)
	}
	return nil
}
