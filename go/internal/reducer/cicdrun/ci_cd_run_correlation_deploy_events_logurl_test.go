// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"testing"

	cicdrunv1 "github.com/eshu-hq/eshu-sdk/factschema/cicdrun/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These tests pin the #13512 Gap 3 root cause and fix: on the live QA
// environment every ci.deployment_event carried environment, sha, and a
// log_url naming the exact workflow run
// (https://github.com/<org>/<repo>/actions/runs/<run_id>/job/<job_id>),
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
// cannot be resolved exactly. The attach falls back to sha matching, but
// only within those attempts (see
// TestDeploymentEventLogURLAmbiguousAttemptsRestrictedToNamedRun for the
// restriction proof), rather than guessing one attempt.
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
	// Seed a run in the EVENT's repository whose head sha equals the
	// deployment sha. Without the exact-link fail-closed gate the sha
	// fan-out would attach the event there, so this run staying empty is
	// what proves the gate -- deleting exactRejected turns this test red.
	sameRepoSHA := logURLRunEnvelope("run-2", "666", "1", logURLDeploySHA)
	sameRepoSHA.Payload["repository_id"] = "repository:r_other"
	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1", "555", "1", logURLDeploySHA),
		sameRepoSHA,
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
	if got := decisionForRun(t, decisions, "666"); got.Environment != "" {
		t.Fatalf("run 666 environment = %q, want empty: a gated exact link must not fall back to a same-repo sha attach", got.Environment)
	}
}

// TestDeploymentEventLogURLRunIDStrictParsing pins that only a strict
// GitHub Actions run URL yields a run id. Every rejected case would have
// produced a (forged) exact link under a loose /actions/runs/ substring
// scan; the accepted cases pin the documented suffix shapes.
func TestDeploymentEventLogURLRunIDStrictParsing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		provider string
		logURL   string
		want     string
	}{
		{name: "bare run", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123", want: "123"},
		{name: "job suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/job/456", want: "123"},
		{name: "jobs suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/jobs/456", want: "123"},
		{name: "attempts suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/attempts/2", want: "123"},
		{name: "provider case folded", provider: "GitHub_Actions", logURL: "https://github.com/org/repo/actions/runs/123", want: "123"},
		{name: "wrong host", provider: "github_actions", logURL: "https://evil.example.com/org/repo/actions/runs/123/job/456"},
		{name: "lookalike host", provider: "github_actions", logURL: "https://github.com.evil.example.com/org/repo/actions/runs/123"},
		{name: "non-https", provider: "github_actions", logURL: "http://github.com/org/repo/actions/runs/123"},
		{name: "relative url", provider: "github_actions", logURL: "/org/repo/actions/runs/123"},
		{name: "empty host", provider: "github_actions", logURL: "https:///org/repo/actions/runs/123"},
		{name: "non-numeric run id", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/abc123"},
		{name: "spoofed blob prefix", provider: "github_actions", logURL: "https://github.com/org/repo/blob/main/actions/runs/123"},
		{name: "missing owner repo", provider: "github_actions", logURL: "https://github.com/actions/runs/123"},
		{name: "unknown suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/artifacts/456"},
		{name: "non-numeric job id", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/job/abc"},
		{name: "non-github provider", provider: "gitlab_ci", logURL: "https://github.com/org/repo/actions/runs/123/job/456"},
		{name: "empty url", provider: "github_actions", logURL: ""},
		{name: "dot owner segment", provider: "github_actions", logURL: "https://github.com/./repo/actions/runs/123"},
		{name: "dot repo segment", provider: "github_actions", logURL: "https://github.com/org/../actions/runs/123"},
		{name: "empty run id before job suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs//job/456"},
		{name: "empty job id suffix", provider: "github_actions", logURL: "https://github.com/org/repo/actions/runs/123/job//"},
		{name: "explicit 443 port and trailing slash", provider: "github_actions", logURL: "https://github.com:443/org/repo/actions/runs/123/", want: "123"},
		{name: "wrong port", provider: "github_actions", logURL: "https://github.com:8443/org/repo/actions/runs/123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logURL := tc.logURL
			event := &decodedCICDDeploymentEvent{evidence: cicdrunv1.DeploymentEvent{
				Provider: tc.provider, LogURL: &logURL,
			}}
			if got := deploymentEventLogURLRunID(event); got != tc.want {
				t.Fatalf("deploymentEventLogURLRunID(%q, %q) = %q, want %q", tc.provider, tc.logURL, got, tc.want)
			}
		})
	}
}

// TestDeploymentEventLogURLValidRunNotInScopeFailsClosed pins that a valid
// log_url naming a run outside the scope never falls back to an unrelated
// run's sha: the provider link says the deployment came from run 999, so
// attaching it to run 111 on a coincidental sha match would fabricate
// deployment truth.
func TestDeploymentEventLogURLValidRunNotInScopeFailsClosed(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1", "111", "1", logURLDeploySHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA,
			"https://github.com/example-org/example-app/actions/runs/999/job/46577893193"),
	}
	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	if got := decisionForRun(t, decisions, "111"); got.Environment != "" {
		t.Fatalf("environment = %q, want empty: valid log_url run 999 is out of scope and must fail closed", got.Environment)
	}
}

// TestDeploymentEventLogURLAmbiguousAttemptsRestrictedToNamedRun pins that
// sha tie-breaking for an attempt-blind log_url stays inside the named
// run's attempts: neither attempt's head sha matches the deployment sha,
// so nothing attaches -- least of all the unrelated run whose sha does.
func TestDeploymentEventLogURLAmbiguousAttemptsRestrictedToNamedRun(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		logURLRunEnvelope("run-1a", "333", "1", logURLRunSHA),
		logURLRunEnvelope("run-1b", "333", "2", logURLRunSHA),
		logURLRunEnvelope("run-other", "444", "1", logURLDeploySHA),
		logURLDeployEnvelope("deploy-1", logURLDeploySHA,
			"https://github.com/example-org/example-app/actions/runs/333/job/46577893193"),
	}
	decisions, _, _, err := buildCICDRunCorrelationDecisionsWithQuarantine(envelopes)
	if err != nil {
		t.Fatalf("build decisions: %v", err)
	}
	for _, decision := range decisions {
		if decision.Environment != "" {
			t.Fatalf("run %s attempt %s environment = %q, want empty: sha fallback is pinned to run 333 attempts, which do not sha-match", decision.RunID, decision.RunAttempt, decision.Environment)
		}
	}
}
