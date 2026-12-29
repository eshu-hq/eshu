// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"slices"
	"testing"

	cicdrunv1 "github.com/eshu-hq/eshu-sdk/factschema/cicdrun/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// declaredEnvironmentRun builds run evidence with the given declared
// environment observations, one envelope per observation, fact IDs in order.
func declaredEnvironmentRun(factIDs []string, environments []*string) *cicdRunEvidence {
	sha := "abc123"
	repo := "repository:r_api"
	ev := &cicdRunEvidence{
		run:        facts.Envelope{FactID: "run-fact"},
		runDecoded: cicdrunv1.Run{Provider: "github_actions", RunID: "run-1", RepositoryID: &repo, CommitSHA: &sha},
	}
	for i, factID := range factIDs {
		ev.environments = append(ev.environments, facts.Envelope{FactID: factID})
		ev.environmentsDecoded = append(ev.environmentsDecoded, cicdrunv1.EnvironmentObservation{Environment: environments[i]})
	}
	return ev
}

// A run's first declared observation can canonicalize to nothing (a job with
// no environment gate emits environment:"" or omits it). The declared path
// must keep looking and take the first observation that names a real
// environment, attributing THAT observation's fact ID (#13512).
func TestClassifyCICDRunEvidenceSkipsBlankDeclaredEnvironment(t *testing.T) {
	t.Parallel()

	ev := declaredEnvironmentRun(
		[]string{"env-blank", "env-nil", "env-prod"},
		[]*string{strPtr("   "), nil, strPtr("production")},
	)

	decision := classifyCICDRunEvidence(ev, map[string][]cicdImageIdentity{})

	if decision.Environment != "prod" {
		t.Fatalf("Environment = %q, want %q from the first non-blank observation", decision.Environment, "prod")
	}
	if decision.EnvironmentEvidence != "declared" {
		t.Fatalf("EnvironmentEvidence = %q, want declared", decision.EnvironmentEvidence)
	}
	if !slices.Contains(decision.EvidenceFactIDs, "env-prod") {
		t.Fatalf("EvidenceFactIDs = %v, want the resolving observation env-prod", decision.EvidenceFactIDs)
	}
	if slices.Contains(decision.EvidenceFactIDs, "env-blank") || slices.Contains(decision.EvidenceFactIDs, "env-nil") {
		t.Fatalf("EvidenceFactIDs = %v, must not attribute blank observations", decision.EvidenceFactIDs)
	}
}

// When no declared observation names an environment, the run has no
// environment evidence. Stamping environment_evidence=declared beside an empty
// environment claims a provenance the run does not have.
func TestClassifyCICDRunEvidenceAllBlankDeclaredLeavesNoEnvironmentEvidence(t *testing.T) {
	t.Parallel()

	ev := declaredEnvironmentRun(
		[]string{"env-blank", "env-nil"},
		[]*string{strPtr(""), nil},
	)

	decision := classifyCICDRunEvidence(ev, map[string][]cicdImageIdentity{})

	if decision.Environment != "" {
		t.Fatalf("Environment = %q, want empty: no observation names an environment", decision.Environment)
	}
	if decision.EnvironmentEvidence != "" {
		t.Fatalf("EnvironmentEvidence = %q, want empty: no environment was declared", decision.EnvironmentEvidence)
	}
	if slices.Contains(decision.EvidenceFactIDs, "env-blank") || slices.Contains(decision.EvidenceFactIDs, "env-nil") {
		t.Fatalf("EvidenceFactIDs = %v, must not attribute blank observations", decision.EvidenceFactIDs)
	}
}

// The blank-skip must not depend on where the blank sits: a blank observation
// after the resolving one changes nothing, and one before it is skipped.
func TestClassifyCICDRunEvidenceDeclaredEnvironmentIgnoresBlankPosition(t *testing.T) {
	t.Parallel()

	orders := []struct {
		factIDs []string
		envs    []*string
	}{
		{[]string{"env-stage", "env-blank"}, []*string{strPtr("staging"), strPtr("")}},
		{[]string{"env-blank", "env-stage"}, []*string{strPtr(""), strPtr("staging")}},
	}
	for _, order := range orders {
		decision := classifyCICDRunEvidence(declaredEnvironmentRun(order.factIDs, order.envs), map[string][]cicdImageIdentity{})
		if decision.Environment != "stage" || decision.EnvironmentEvidence != "declared" {
			t.Fatalf("order %v: Environment=%q evidence=%q, want stage/declared", order.factIDs, decision.Environment, decision.EnvironmentEvidence)
		}
		if !slices.Contains(decision.EvidenceFactIDs, "env-stage") || slices.Contains(decision.EvidenceFactIDs, "env-blank") {
			t.Fatalf("order %v: EvidenceFactIDs = %v, want env-stage only", order.factIDs, decision.EvidenceFactIDs)
		}
	}
}

// A promotable deployment event still outranks every declared observation,
// including the blank-skip fallback.
func TestClassifyCICDRunEvidenceDeployEventStillBeatsDeclaredAfterBlankSkip(t *testing.T) {
	t.Parallel()

	ev := declaredEnvironmentRun(
		[]string{"env-blank", "env-stage"},
		[]*string{strPtr(""), strPtr("staging")},
	)
	ev.deploymentEvents = []*decodedCICDDeploymentEvent{
		deploymentEventEvidenceWithState("dep-prod", "abc123", "production", "success", "7", "70"),
	}

	decision := classifyCICDRunEvidence(ev, map[string][]cicdImageIdentity{})

	if decision.Environment != "prod" || decision.EnvironmentEvidence != "deploy_event" {
		t.Fatalf("Environment=%q evidence=%q, want prod/deploy_event", decision.Environment, decision.EnvironmentEvidence)
	}
	if slices.Contains(decision.EvidenceFactIDs, "env-stage") {
		t.Fatalf("EvidenceFactIDs = %v, declared observation must not be attributed when a deploy event won", decision.EvidenceFactIDs)
	}
}

// End to end through the decode pass: a blank observation loaded before the
// real one (the loader orders by observed_at, fact_id) still resolves.
func TestBuildCICDRunCorrelationDecisionsSkipsBlankDeclaredEnvironment(t *testing.T) {
	t.Parallel()

	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine([]facts.Envelope{
		{
			FactID:   "run",
			FactKind: facts.CICDRunFactKind,
			Payload: map[string]any{
				"provider": "github_actions", "run_id": "77", "run_attempt": "1",
				"commit_sha": "abc123", "repository_id": "repository:r_x",
			},
		},
		{
			FactID:   "env-build-job",
			FactKind: facts.CICDEnvironmentObservationFactKind,
			Payload: map[string]any{
				"provider": "github_actions", "run_id": "77", "run_attempt": "1",
				"environment": "",
			},
		},
		{
			FactID:   "env-deploy-job",
			FactKind: facts.CICDEnvironmentObservationFactKind,
			Payload: map[string]any{
				"provider": "github_actions", "run_id": "77", "run_attempt": "1",
				"environment": "Production",
			},
		},
	})
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if len(decisions) != 1 {
		t.Fatalf("decisions = %d, want 1", len(decisions))
	}
	if got := decisions[0].Environment; got != "prod" {
		t.Fatalf("Environment = %q, want prod", got)
	}
	if got := decisions[0].EnvironmentEvidence; got != "declared" {
		t.Fatalf("EnvironmentEvidence = %q, want declared", got)
	}
}

// The decoded and envelope slices are built in lockstep today. If they ever
// diverge so the resolving observation has no envelope, the environment still
// resolves but no empty evidence fact ID is recorded.
func TestClassifyCICDRunEvidenceDeclaredWithoutEnvelopeRecordsNoEmptyFactID(t *testing.T) {
	t.Parallel()

	ev := declaredEnvironmentRun(nil, nil)
	ev.environmentsDecoded = append(ev.environmentsDecoded, cicdrunv1.EnvironmentObservation{Environment: strPtr("production")})

	decision := classifyCICDRunEvidence(ev, map[string][]cicdImageIdentity{})

	if decision.Environment != "prod" || decision.EnvironmentEvidence != "declared" {
		t.Fatalf("Environment, EnvironmentEvidence = %q, %q; want prod, declared", decision.Environment, decision.EnvironmentEvidence)
	}
	if slices.Contains(decision.EvidenceFactIDs, "") {
		t.Fatalf("EvidenceFactIDs = %q, must not record an empty fact ID", decision.EvidenceFactIDs)
	}
}
