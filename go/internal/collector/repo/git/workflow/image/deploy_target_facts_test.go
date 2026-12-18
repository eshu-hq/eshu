// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package image

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestEmitWorkflowImageEvidenceFactsEmitsLambdaDeployTarget(t *testing.T) {
	t.Parallel()

	ch := make(chan facts.Envelope, 16)
	w := model.NewFactStreamWriter(ch, nil, "")
	EmitWorkflowImageEvidenceFactsForContentFile(
		w, "repo-lambda", "scope-1", "gen-1", time.Unix(0, 0).UTC(),
		".github/workflows/deploy-prod.yml", "abc123",
		`env:
  LAMBDA_NAME: 'acme-user-migration-lambda'
jobs:
  deploy:
    steps:
      - name: Deploy
        run: aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
	)
	close(ch)

	var deploy []facts.Envelope
	for env := range ch {
		if env.FactKind != facts.CICDWorkflowImageEvidenceFactKind {
			t.Fatalf("fact kind = %q, want %q", env.FactKind, facts.CICDWorkflowImageEvidenceFactKind)
		}
		if env.Payload["evidence_class"] == "workflow_deploy_target" {
			deploy = append(deploy, env)
		}
	}
	if len(deploy) != 1 {
		t.Fatalf("deploy-target facts = %d, want 1", len(deploy))
	}
	payload := deploy[0].Payload
	want := map[string]any{
		"repository_id":      "repo-lambda",
		"workflow_path":      ".github/workflows/deploy-prod.yml",
		"command_kind":       "aws_lambda_update_function_code",
		"deploy_target_kind": "aws_lambda_function",
		"deploy_target_name": "acme-user-migration-lambda",
		"commit_sha":         "abc123",
		"job_name":           "deploy",
		"step_name":          "Deploy",
		"line_number":        7,
		"source_category":    "static_workflow",
	}
	for key, value := range want {
		if payload[key] != value {
			t.Fatalf("payload[%q] = %#v, want %#v (payload=%#v)", key, payload[key], value, payload)
		}
	}
	if _, ok := payload["image_ref"]; ok {
		t.Fatalf("deploy-target payload must not carry image_ref: %#v", payload)
	}
}

func TestEmitWorkflowImageEvidenceFactsSkipsNonWorkflowPaths(t *testing.T) {
	t.Parallel()

	ch := make(chan facts.Envelope, 4)
	w := model.NewFactStreamWriter(ch, nil, "")
	EmitWorkflowImageEvidenceFactsForContentFile(
		w, "repo", "scope", "gen", time.Unix(0, 0).UTC(),
		"scripts/deploy.yml", "",
		"jobs:\n  d:\n    steps:\n      - run: aws lambda update-function-code --function-name fn\n",
	)
	close(ch)
	if n := len(ch); n != 0 {
		t.Fatalf("emitted %d facts for a non-workflow path, want 0", n)
	}
}
