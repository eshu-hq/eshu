// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ghactionsruntime

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestClaimedSourceRunCarriesWorkflowIdentityFromRunsAPI drives the real
// GitHubClient against a GitHub-shaped /actions/runs response and proves the
// emitted ci.run carries the run's workflow_id and repository-relative
// workflow_path (#12974), so cicd_runs_current can answer which workflow file
// (for example .github/workflows/deploy-prod.yml) produced a deploy run.
func TestClaimedSourceRunCarriesWorkflowIdentityFromRunsAPI(t *testing.T) {
	t.Parallel()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/repo/actions/runs":
			_, _ = w.Write([]byte(`{"total_count":1,"workflow_runs":[{"id":1001,"workflow_id":161335,"path":".github/workflows/deploy-prod.yml@main","run_attempt":1,"run_number":88,"name":"Deploy prod","event":"push","status":"completed","conclusion":"success","head_branch":"main","head_sha":"0123456789abcdef0123456789abcdef01234567","run_started_at":"2026-06-07T14:59:00Z","updated_at":"2026-06-07T15:00:00Z","html_url":"https://github.com/example/repo/actions/runs/1001","repository":{"full_name":"example/repo","html_url":"https://github.com/example/repo"}}]}`))
		case "/repos/example/repo/actions/runs/1001/jobs":
			_, _ = w.Write([]byte(`{"total_count":0,"jobs":[]}`))
		case "/repos/example/repo/actions/runs/1001/artifacts":
			_, _ = w.Write([]byte(`{"total_count":0,"artifacts":[]}`))
		case "/repos/example/repo/deployments":
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	const scopeID = "ci-cd:github-actions:example/repo"
	source, err := NewClaimedSource(SourceConfig{
		CollectorInstanceID: "ci-cd-primary",
		Client:              GitHubClient{HTTPClient: server.Client()},
		Targets: []TargetConfig{{
			ScopeID:             scopeID,
			Repository:          "example/repo",
			Token:               "token",
			APIBaseURL:          server.URL,
			AllowedRepositories: []string{"example/repo"},
			MaxRuns:             1,
			MaxJobs:             10,
			MaxArtifacts:        10,
		}},
	})
	if err != nil {
		t.Fatalf("NewClaimedSource() error = %v", err)
	}
	collected, ok, err := source.NextClaimed(t.Context(), workflow.WorkItem{
		CollectorKind:       scope.CollectorCICDRun,
		CollectorInstanceID: "ci-cd-primary",
		ScopeID:             scopeID,
		GenerationID:        "generation-1",
		CurrentFencingToken: 1,
	})
	if err != nil || !ok {
		t.Fatalf("NextClaimed() ok=%v err=%v, want facts", ok, err)
	}
	run := requireFactKind(t, drainFacts(t, collected.Facts), facts.CICDRunFactKind)
	if got, want := run.Payload["workflow_id"], "161335"; got != want {
		t.Fatalf("ci.run workflow_id = %#v, want %#v", got, want)
	}
	if got, want := run.Payload["workflow_path"], ".github/workflows/deploy-prod.yml"; got != want {
		t.Fatalf("ci.run workflow_path = %#v, want %#v", got, want)
	}
}
