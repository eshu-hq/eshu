// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestGitHubActionsRunCarriesWorkflowIdentity proves ci.run carries the
// workflow definition identity (workflow_id, workflow_path) of the run's
// workflow block, so cicd_runs_current.workflow_path names the workflow file
// that ran (#12974). Before the fix both keys were dropped from ci.run and only
// ci.pipeline_definition carried them.
func TestGitHubActionsRunCarriesWorkflowIdentity(t *testing.T) {
	t.Parallel()

	envelopes, err := GitHubActionsFixtureEnvelopes(readFixture(t, "testdata/github_actions_success.json"), FixtureContext{
		ScopeID:             "github-actions://github.com/eshu-hq/eshu/ci.yml",
		GenerationID:        "123456789:2",
		CollectorInstanceID: "fixture-gh-actions",
	})
	if err != nil {
		t.Fatalf("GitHubActionsFixtureEnvelopes() error = %v", err)
	}
	run := envelopesByKind(envelopes)[facts.CICDRunFactKind][0]
	assertPayload(t, run.Payload, "workflow_id", "314159")
	assertPayload(t, run.Payload, "workflow_path", ".github/workflows/ci.yml")
}

// TestGitHubActionsRunWorkflowPathDropsRefSuffix proves a provider path that
// carries the "@<ref>" suffix GitHub documents on workflow runs
// (".github/workflows/deploy-prod.yml@main") lands on ci.run as the
// repository-relative workflow file path the ci.run contract declares.
func TestGitHubActionsRunWorkflowPathDropsRefSuffix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "plain path", path: ".github/workflows/deploy-prod.yml", want: ".github/workflows/deploy-prod.yml"},
		{name: "branch ref suffix", path: ".github/workflows/deploy-prod.yml@main", want: ".github/workflows/deploy-prod.yml"},
		{name: "full ref suffix yaml", path: ".github/workflows/deploy.yaml@refs/heads/release/v1", want: ".github/workflows/deploy.yaml"},
		{name: "dynamic workflow kept verbatim", path: "dynamic/pages/pages-build-deployment", want: "dynamic/pages/pages-build-deployment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw := []byte(`{
				"workflow": {"id": 161335, "path": "` + tt.path + `"},
				"run": {
					"id": 30433642,
					"run_attempt": 1,
					"workflow_id": 161335,
					"path": "` + tt.path + `",
					"repository": {"full_name": "acme/lambda-node-user-migration"},
					"head_sha": "acb5820ced9479c074f688cc328bf03f341a511d"
				}
			}`)
			envelopes, err := GitHubActionsFixtureEnvelopes(raw, FixtureContext{
				ScopeID:             "ci_cd_run:github_actions:acme:lambda-node-user-migration",
				GenerationID:        "30433642:1",
				CollectorInstanceID: "fixture-gh-actions",
			})
			if err != nil {
				t.Fatalf("GitHubActionsFixtureEnvelopes() error = %v", err)
			}
			run := envelopesByKind(envelopes)[facts.CICDRunFactKind][0]
			assertPayload(t, run.Payload, "workflow_id", "161335")
			assertPayload(t, run.Payload, "workflow_path", tt.want)
		})
	}
}

// TestGitHubActionsRunOmitsUnknownWorkflowIdentity pairs the positive cases:
// a run with no workflow block reports no workflow identity rather than a
// fabricated blank value.
func TestGitHubActionsRunOmitsUnknownWorkflowIdentity(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
		"run": {
			"id": 123,
			"run_attempt": 1,
			"repository": {"full_name": "eshu-hq/eshu"},
			"head_sha": "0123456789abcdef0123456789abcdef01234567"
		}
	}`)
	envelopes, err := GitHubActionsFixtureEnvelopes(raw, FixtureContext{
		ScopeID:             "github-actions://github.com/eshu-hq/eshu",
		GenerationID:        "123:1",
		CollectorInstanceID: "fixture-gh-actions",
	})
	if err != nil {
		t.Fatalf("GitHubActionsFixtureEnvelopes() error = %v", err)
	}
	run := envelopesByKind(envelopes)[facts.CICDRunFactKind][0]
	for _, key := range []string{"workflow_id", "workflow_path"} {
		if value, ok := run.Payload[key]; ok {
			t.Fatalf("ci.run payload[%q] = %#v, want key absent when the workflow is unknown", key, value)
		}
	}
}
