// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These tests pin the #13512 Gap 3 root cause and fix: on live ops-qa every
// ci.deployment_event carried environment, sha, and a log_url naming the
// exact workflow run (https://github.com/<org>/<repo>/actions/runs/<run_id>/job/<job_id>),
// yet reducer_ci_cd_run_correlation stayed environment=unknown for 642/676
// rows because attachDeploymentEventsToRuns joined ONLY on sha == the run's
// commit_sha and never read log_url. A deployment's sha is the deployed
// commit, which routinely differs from the deploying run's head sha (merge
// commits, release branches, re-deploys), so the sha-only join silently
// dropped the provider's own run link.

const (
	logURLRunSHA    = "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	logURLDeploySHA = "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"
)

func logURLRunEnvelope(factID, runID, attempt, sha string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: facts.CICDRunFactKind,
		Payload: map[string]any{
			"provider":      "github_actions",
			"run_id":        runID,
			"run_attempt":   attempt,
			"commit_sha":    sha,
			"repository_id": "repository:r_logurl",
		},
	}
}

func logURLDeployEnvelope(factID, sha, logURL string) facts.Envelope {
	payload := map[string]any{
		"provider":      "github_actions",
		"deployment_id": "9001",
		"status_id":     "77001",
		"environment":   "production",
		"sha":           sha,
		"state":         "success",
		"repository_id": "repository:r_logurl",
	}
	if logURL != "" {
		payload["log_url"] = logURL
	}
	return facts.Envelope{FactID: factID, FactKind: facts.CICDDeploymentEventFactKind, Payload: payload}
}

func decisionForRun(t *testing.T, decisions []CICDRunCorrelationDecision, runID string) CICDRunCorrelationDecision {
	t.Helper()
	for _, decision := range decisions {
		if decision.RunID == runID {
			return decision
		}
	}
	t.Fatalf("no decision for run %s in %v", runID, decisions)
	return CICDRunCorrelationDecision{}
}

// TestDeploymentEventLogURLRunIDAttachesWhenSHADiffers is the positive case:
// the deployment sha differs from the run's head sha, but the provider's
// log_url names the run exactly, so the environment must populate.
func TestDeploymentEventLogURLRunIDAttachesWhenSHADiffers(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1", "16476063595", "1", logURLRunSHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA,
			"https://github.com/example-org/example-app/actions/runs/16476063595/job/46577893193"),
	}
	decisions, quarantined, skipped, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %v, want none", quarantined)
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d, want 0", skipped)
	}
	decision := decisionForRun(t, decisions, "16476063595")
	if decision.Environment != "prod" || decision.EnvironmentEvidence != "deploy_event" {
		t.Fatalf("environment = %q via %q, want prod via deploy_event", decision.Environment, decision.EnvironmentEvidence)
	}
}

// TestDeploymentEventLogURLRunIDWinsOverSHAMatch is the negative case for the
// sha fan-out: when log_url names run B, the event must not also attach to
// run A merely because A's head sha equals the deployment sha. The
// provider's direct run link outranks the indirect sha guess.
func TestDeploymentEventLogURLRunIDWinsOverSHAMatch(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-a", "111", "1", logURLDeploySHA),
		logURLRunEnvelope("run-b", "222", "1", logURLRunSHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA,
			"https://github.com/example-org/example-app/actions/runs/222/job/46577893193"),
	}
	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if got := decisionForRun(t, decisions, "111"); got.Environment != "" {
		t.Fatalf("run 111 environment = %q, want empty: log_url named run 222, sha fan-out must not also attach", got.Environment)
	}
	if got := decisionForRun(t, decisions, "222"); got.Environment != "prod" {
		t.Fatalf("run 222 environment = %q, want prod", got.Environment)
	}
}

// TestDeploymentEventLogURLAmbiguousAttemptFallsBackToSHA is the ambiguous
// case: log_url carries no attempt, so a run_id with two attempts in scope
// cannot be resolved exactly. The attach falls back to the existing sha
// fan-out rather than guessing an attempt.
func TestDeploymentEventLogURLAmbiguousAttemptFallsBackToSHA(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1a", "333", "1", logURLDeploySHA),
		logURLRunEnvelope("run-1b", "333", "2", logURLDeploySHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA,
			"https://github.com/example-org/example-app/actions/runs/333/job/46577893193"),
	}
	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	for _, decision := range decisions {
		if decision.Environment != "prod" {
			t.Fatalf("run %s attempt %s environment = %q, want prod via sha fallback", decision.RunID, decision.RunAttempt, decision.Environment)
		}
	}
}

// TestDeploymentEventMalformedLogURLFallsBackToSHA pins that a log_url with
// no parseable /actions/runs/<id> segment changes nothing: the sha join
// behaves exactly as before.
func TestDeploymentEventMalformedLogURLFallsBackToSHA(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1", "444", "1", logURLDeploySHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA, "https://example.invalid/not/a/run"),
	}
	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if got := decisionForRun(t, decisions, "444"); got.Environment != "prod" {
		t.Fatalf("environment = %q, want prod via sha fallback", got.Environment)
	}
}

// TestDeploymentEventLogURLRepositoryMismatchFailsClosed pins that the
// repository gate still applies on the exact log_url path: an event whose
// repository disagrees with the named run's repository attaches nowhere and
// counts as skipped, instead of falling back to a sha attach the provider
// link contradicts.
func TestDeploymentEventLogURLRepositoryMismatchFailsClosed(t *testing.T) {
	t.Parallel()

	event := logURLDeployEnvelope("deploy-1", logURLDeploySHA,
		"https://github.com/example-org/other-app/actions/runs/555/job/46577893193")
	event.Payload["repository_id"] = "repository:r_other"
	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1", "555", "1", logURLDeploySHA),
		event,
	}
	decisions, _, skipped, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1 repository-mismatch skip", skipped)
	}
	if got := decisionForRun(t, decisions, "555"); got.Environment != "" {
		t.Fatalf("environment = %q, want empty: repository mismatch must fail closed", got.Environment)
	}
}
