// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	correlationmodel "github.com/eshu-hq/eshu/go/internal/correlation/model"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	admissiondecision "github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// DeployableUnitEdgeWriteUnverifiedFailureClass classifies a
// deployable_unit_correlation run whose CORRELATES_DEPLOYABLE_UNIT edge write
// reported success but whose edge the post-write verification did not find,
// although both endpoint Repository nodes exist (#8283). That is not a timing
// state, so the class counts toward the retry budget and a repeat
// dead-letters loudly; a missing endpoint node instead returns the
// non-counting SharedEdgeTargetNotReadyFailureClass.
const DeployableUnitEdgeWriteUnverifiedFailureClass = contractfailure.DeployableUnitEdgeWriteUnverifiedFailureClass

// ErrDeployableUnitEdgeVerificationUnavailable is returned by a
// DeployableUnitEdgeVerifier whose graph executor cannot run read probes. The
// handler then treats the run as unverified: it still succeeds, but records
// no reopen fingerprint, so the next maintenance pass re-opens it (#8283).
var ErrDeployableUnitEdgeVerificationUnavailable = contractfailure.ErrDeployableUnitEdgeVerificationUnavailable

// DeployableUnitEdgeVerifier aliases the Layer 0 contract.
type DeployableUnitEdgeVerifier = contractwrite.DeployableUnitEdgeVerifier

// verifyDeployableUnitEdges proves the admitted edge rows the write just
// MERGEd are present in the graph (#8283, verified success). The canonical
// upsert MATCHes both endpoint Repository nodes, so a write whose endpoint did
// not exist yet reports success while writing nothing; recording the reopen
// fingerprint after such a run would keep the item closed with its edge
// missing. It reports verified=true only when there was nothing to write or
// every admitted edge was found. A nil EdgeVerifier, a verifier that reports
// ErrDeployableUnitEdgeVerificationUnavailable, or admitted rows with no
// EdgeWriter, reports verified=false with no error: the run still succeeds,
// but records no fingerprint, so the next maintenance pass re-opens it.
func (h DeployableUnitCorrelationHandler) verifyDeployableUnitEdges(
	ctx context.Context,
	rows []model.Row,
) (bool, error) {
	admitted := AdmittedDeployableUnitRows(rows)
	if len(admitted) == 0 {
		return true, nil
	}
	if h.EdgeWriter == nil || h.EdgeVerifier == nil {
		logDeployableUnitUnverifiedRun(h.Logger, "no edge verifier wired")
		return false, nil
	}
	if err := h.EdgeVerifier.VerifyDeployableUnitEdges(ctx, admitted, deployableUnitCorrelationEvidenceSource); err != nil {
		if errors.Is(err, ErrDeployableUnitEdgeVerificationUnavailable) {
			logDeployableUnitUnverifiedRun(h.Logger, "edge verification unavailable")
			return false, nil
		}
		return false, fmt.Errorf("verify deployable unit correlation edges: %w", err)
	}
	return true, nil
}

// logDeployableUnitUnverifiedRun records the fail-open unverified path at
// debug level so a fleet whose executor never verifies stays attributable
// (#8283): the run succeeds and records no reopen fingerprint, keeping the
// unconditional reopen. A nil logger keeps the pre-existing silent behavior.
func logDeployableUnitUnverifiedRun(logger *slog.Logger, reason string) {
	if logger == nil {
		return
	}
	logger.Debug("deployable unit correlation run unverified: recording no reopen fingerprint", "reason", reason)
}

func (h DeployableUnitCorrelationHandler) writeDeployableUnitAdmissionDecisions(
	ctx context.Context,
	intent reducercontract.Intent,
	evaluation engine.Evaluation,
	canonicalWrites int,
) error {
	if h.AdmissionDecisionWriter == nil {
		return nil
	}
	now := admissiondecision.AdmissionNow(h.AdmissionDecisionNow)
	writes := make([]admissiondecision.AdmissionDecisionWrite, 0, len(evaluation.Results))
	for _, result := range evaluation.Results {
		candidate := result.Candidate
		repoID := deployableUnitEvidenceValue(candidate, "repo_id")
		if repoID == "" {
			continue
		}
		deploymentRepoIDs := deployableUnitEvidenceValues(candidate, "deployment_repo_id")
		if len(deploymentRepoIDs) == 0 {
			deploymentRepoIDs = []string{""}
		}
		for _, deploymentRepoID := range deploymentRepoIDs {
			writes = append(writes, deployableUnitAdmissionDecision(
				intent,
				result,
				repoID,
				deploymentRepoID,
				canonicalWrites,
				now,
			))
		}
	}
	return admissiondecision.WriteAdmissionDecisions(ctx, h.AdmissionDecisionWriter, writes)
}

func deployableUnitAdmissionDecision(
	intent reducercontract.Intent,
	result engine.Result,
	repoID string,
	deploymentRepoID string,
	canonicalWrites int,
	now time.Time,
) admissiondecision.AdmissionDecisionWrite {
	candidate := result.Candidate
	state := admissiondecision.AdmissionStateRejected
	canonical := admissiondecision.AdmissionCanonicalWrite{
		Eligible:      false,
		Written:       false,
		TargetKind:    reducercontract.DomainDeployableUnitEdges,
		SkippedReason: "candidate was not admitted",
	}
	switch candidate.State {
	case correlationmodel.CandidateStateAmbiguous:
		state = admissiondecision.AdmissionStateAmbiguous
		canonical.SkippedReason = "ambiguous competing candidates"
	case correlationmodel.CandidateStateAdmitted:
		if strings.TrimSpace(deploymentRepoID) == "" {
			state = admissiondecision.AdmissionStateMissingEvidence
			canonical.SkippedReason = "deployment repository evidence missing"
		} else {
			state = admissiondecision.AdmissionStateAdmitted
			canonical.Eligible = true
			canonical.Written = canonicalWrites > 0
			canonical.TargetID = admissiondecision.StableAdmissionDecisionID(
				string(reducercontract.DomainDeployableUnitCorrelation),
				intent.GenerationID,
				repoID,
				deploymentRepoID,
				candidate.CorrelationKey,
			)
			if !canonical.Written {
				canonical.SkippedReason = "deployable unit edge writer unavailable"
			} else {
				canonical.SkippedReason = ""
			}
		}
	case correlationmodel.CandidateStateRejected,
		correlationmodel.CandidateStateProvisional,
		correlationmodel.CandidateStateMissingEvidence,
		correlationmodel.CandidateStateConflict,
		correlationmodel.CandidateStateStale,
		correlationmodel.CandidateStateSuperseded:
		// Keep default AdmissionStateRejected and non-eligible canonical write.
	}
	anchorID := strings.TrimSpace(repoID)
	candidateID := admissiondecision.StableAdmissionDecisionID(
		string(reducercontract.DomainDeployableUnitCorrelation),
		intent.GenerationID,
		candidate.CorrelationKey,
		deploymentRepoID,
	)
	decision := admissiondecision.NewAdmissionDecision(
		reducercontract.DomainDeployableUnitCorrelation,
		state,
		string(candidate.State),
		intent.ScopeID,
		intent.GenerationID,
		"repository",
		anchorID,
		"deployable_unit",
		candidateID,
		now,
	)
	decision.ConfidenceScore = candidate.Confidence
	decision.ConfidenceBucket = admissiondecision.AdmissionConfidenceBucket(candidate.Confidence)
	rulePack := strings.TrimSpace(result.RulePack)
	if rulePack == "" {
		rulePack = deployableUnitFallbackPackName
	}
	decision.ConfidenceBasis = rulePack
	decision.SourceHandles = deployableUnitAdmissionSourceHandles(candidate, intent.ScopeID)
	decision.CanonicalWrite = canonical
	decision.RecommendedAction = deployableUnitAdmissionNextAction(state, candidate)

	evidence := make([]admissiondecision.AdmissionDecisionEvidence, 0, len(candidate.Evidence))
	for _, atom := range candidate.Evidence {
		sourceHandle := admissiondecision.StableAdmissionDecisionID(
			decision.DecisionID,
			atom.ID,
			atom.EvidenceType,
		)
		evidence = append(evidence, admissiondecision.NewAdmissionDecisionEvidence(
			decision,
			sourceHandle,
			atom.EvidenceType,
			map[string]any{
				"key":        atom.Key,
				"scope_id":   atom.ScopeID,
				"confidence": atom.Confidence,
			},
			now,
		))
	}
	return admissiondecision.AdmissionDecisionWrite{Decision: decision, Evidence: evidence}
}

func deployableUnitAdmissionSourceHandles(
	candidate correlationmodel.Candidate,
	scopeID string,
) []admissiondecision.AdmissionDecisionSourceHandle {
	handles := make([]admissiondecision.AdmissionDecisionSourceHandle, 0, len(candidate.Evidence))
	seen := make(map[string]struct{})
	for _, atom := range candidate.Evidence {
		id := admissiondecision.StableAdmissionDecisionID(atom.ID, atom.EvidenceType, atom.Key)
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		handles = append(handles, admissiondecision.AdmissionDecisionSourceHandle{
			Kind:    atom.EvidenceType,
			ID:      id,
			ScopeID: payload.FirstNonBlank(atom.ScopeID, scopeID),
		})
	}
	return handles
}

func deployableUnitAdmissionNextAction(
	state admissiondecision.AdmissionState,
	candidate correlationmodel.Candidate,
) admissiondecision.AdmissionNextAction {
	switch state {
	case admissiondecision.AdmissionStateAdmitted:
		return admissiondecision.AdmissionNextAction{Action: "none"}
	case admissiondecision.AdmissionStateMissingEvidence:
		return admissiondecision.AdmissionNextAction{
			Action: "add_deployment_repository_evidence",
			Reason: "deployable unit candidate was admitted but has no deployment repository target",
		}
	default:
		return admissiondecision.AdmissionNextAction{
			Action: "inspect_deployable_unit_evidence",
			Reason: deployableUnitDecisionReason(candidate),
		}
	}
}
