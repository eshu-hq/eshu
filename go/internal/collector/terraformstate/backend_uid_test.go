// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformstate

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/content"
)

func TestEvaluateBackendConfigPopulatesBackendUID(t *testing.T) {
	t.Parallel()

	const repoID = "repository:r_mono"
	expectedFallbackS3 := content.CanonicalEntityID(repoID, "envs/prod/main.tf", "TerraformBackend", "s3", 12)
	expectedLocal := content.CanonicalEntityID(repoID, "envs/local/main.tf", "TerraformBackend", "local", 5)

	res := EvaluateBackendConfig(repoID, BackendConfigContext{
		RepoLocalPath: "/workspace/mono",
		Backends: []map[string]any{
			{
				"backend_kind":      "s3",
				"name":              "s3",
				"uid":               "explicit-backend-uid",
				"path":              "/workspace/mono/envs/dev/main.tf",
				"line_number":       4,
				"bucket":            "state-bucket",
				"bucket_is_literal": true,
				"key":               "dev/terraform.tfstate",
				"key_is_literal":    true,
				"region":            "us-east-1",
				"region_is_literal": true,
			},
			{
				"backend_kind":      "s3",
				"name":              "s3",
				"path":              "/workspace/mono/envs/prod/main.tf",
				"line_number":       12,
				"bucket":            "var.state_bucket",
				"bucket_is_literal": false,
				"key":               "prod/terraform.tfstate",
				"key_is_literal":    true,
				"region":            "us-east-1",
				"region_is_literal": true,
			},
			{
				"backend_kind": "local",
				"name":         "local",
				"path":         "/workspace/mono/envs/local/main.tf",
				"line_number":  5,
			},
		},
		Variables: []map[string]any{
			{
				"name":    "state_bucket",
				"path":    "/workspace/mono/envs/prod/variables.tf",
				"default": "prod-state-bucket",
			},
		},
	})

	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %+v", res.Warnings)
	}
	if len(res.Candidates) != 3 {
		t.Fatalf("len(Candidates) = %d, want 3", len(res.Candidates))
	}
	if got := res.Candidates[0].BackendUID; got != "explicit-backend-uid" {
		t.Fatalf("Candidates[0].BackendUID = %q, want %q", got, "explicit-backend-uid")
	}
	if got := res.Candidates[1].BackendUID; got != expectedFallbackS3 {
		t.Fatalf("Candidates[1].BackendUID = %q, want %q", got, expectedFallbackS3)
	}
	if got := res.Candidates[2].BackendUID; got != expectedLocal {
		t.Fatalf("Candidates[2].BackendUID = %q, want %q", got, expectedLocal)
	}
}
