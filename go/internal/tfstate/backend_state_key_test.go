// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import "testing"

// TestEvaluateBackendStateKeys pins issue #12701: an S3 backend whose key
// resolves exactly yields a state-key candidate even when its bucket does
// not resolve, so the cross-repo (backend_kind, key) fallback can still see
// the owner. Unresolvable keys, workspace prefixes, and other backend kinds
// yield nothing.
func TestEvaluateBackendStateKeys(t *testing.T) {
	t.Parallel()

	got := EvaluateBackendStateKeys("repo-a", BackendConfigContext{
		Backends: []map[string]any{
			{
				"backend_kind": "s3", "bucket": "${var.env}-tfstate", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true, "path": "backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "var.bucket", "bucket_is_literal": false,
				"key": "stack-b/terraform.tfstate", "key_is_literal": true, "path": "b/backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "fixed", "bucket_is_literal": true,
				"key": "${var.key}", "key_is_literal": false, "path": "c/backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "fixed", "bucket_is_literal": true,
				"key": "d/terraform.tfstate", "key_is_literal": true, "workspace_key_prefix": "env", "path": "d/backend.tf", "line_number": 2,
			},
			{"backend_kind": "gcs", "bucket": "fixed", "bucket_is_literal": true, "path": "e/backend.tf", "line_number": 2},
		},
		Variables: []map[string]any{
			{"name": "bucket", "default": "resolved-bucket", "path": "b/variables.tf"},
		},
	})
	if len(got) != 2 {
		t.Fatalf("EvaluateBackendStateKeys() = %#v, want 2 candidates", got)
	}
	if got[0].StateKey != "stack-a/terraform.tfstate" || got[0].BucketExact || got[0].Bucket != "" {
		t.Fatalf("candidate[0] = %#v, want unresolved bucket with literal key", got[0])
	}
	if got[0].BackendKind != BackendS3 || got[0].BackendUID == "" {
		t.Fatalf("candidate[0] = %#v, want s3 kind and a backend uid", got[0])
	}
	if got[1].StateKey != "stack-b/terraform.tfstate" || !got[1].BucketExact || got[1].Bucket != "resolved-bucket" {
		t.Fatalf("candidate[1] = %#v, want bucket resolved from the variable default", got[1])
	}
}

func TestEvaluateBackendStateKeysTfvarsAndTerragruntInputs(t *testing.T) {
	t.Parallel()

	t.Run("multi-environment tfvars resolve distinct buckets and environments", func(t *testing.T) {
		t.Parallel()

		got := EvaluateBackendStateKeys("repo-network", BackendConfigContext{
			Backends: []map[string]any{{
				"backend_kind": "s3",
				"bucket":       "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true,
				"path": "backend.tf", "line_number": 2,
			}},
			Tfvars: []map[string]any{
				{
					"path":    "envs/qa.tfvars",
					"content": "aws_profile = \"acme-qa\"\naccount_id = \"111122223333\"\n",
				},
				{
					"path":    "envs/prod.tfvars.json",
					"content": `{"aws_profile":"acme-prod","account_id":"999988887777"}`,
				},
			},
		})
		if len(got) != 2 {
			t.Fatalf("EvaluateBackendStateKeys() = %#v, want 2 environment candidates", got)
		}
		byBucket := make(map[string]BackendStateKeyCandidate, len(got))
		for _, cand := range got {
			if !cand.BucketExact || cand.StateKey != "stack-a/terraform.tfstate" {
				t.Fatalf("candidate = %#v, want exact bucket and stack-a/terraform.tfstate", cand)
			}
			byBucket[cand.Bucket] = cand
		}
		if qa := byBucket["acme-qa-terraform-state"]; qa.Environment != "qa" || qa.Account != "111122223333" {
			t.Fatalf("qa candidate = %#v, want env=qa account=111122223333", qa)
		}
		if prod := byBucket["acme-prod-terraform-state"]; prod.Environment != "prod" || prod.Account != "999988887777" {
			t.Fatalf("prod candidate = %#v, want env=prod account=999988887777", prod)
		}
	})

	t.Run("terragrunt inputs resolve interpolated bucket and key", func(t *testing.T) {
		t.Parallel()

		got := EvaluateBackendStateKeys("repo-tg", BackendConfigContext{
			Backends: []map[string]any{{
				"backend_kind": "s3",
				"bucket":       "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "${var.stack}/terraform.tfstate", "key_is_literal": false,
				"path": "envs/qa/stack-a/backend.tf", "line_number": 2,
			}},
			TerragruntInputs: []map[string]any{
				{"name": "aws_profile", "value": `"acme-qa"`, "path": "envs/qa/terragrunt.hcl"},
				{"name": "stack", "value": "stack-a", "path": "envs/qa/stack-a/terragrunt.hcl"},
				{"name": "aws_account_id", "value": "111122223333", "path": "envs/qa/terragrunt.hcl"},
			},
		})
		if len(got) != 1 {
			t.Fatalf("EvaluateBackendStateKeys() = %#v, want 1 Terragrunt candidate", got)
		}
		cand := got[0]
		if !cand.BucketExact || cand.Bucket != "acme-qa-terraform-state" || cand.StateKey != "stack-a/terraform.tfstate" {
			t.Fatalf("candidate = %#v, want bucket=acme-qa-terraform-state key=stack-a/terraform.tfstate", cand)
		}
		if cand.Environment != "qa" || cand.Account != "111122223333" {
			t.Fatalf("candidate = %#v, want env=qa account=111122223333", cand)
		}
	})

	t.Run("absolute backend path normalized against RepoLocalPath matches relative tfvars", func(t *testing.T) {
		t.Parallel()

		got := EvaluateBackendStateKeys("repo-abs", BackendConfigContext{
			RepoLocalPath: "/repos/repo-abs",
			Backends: []map[string]any{{
				"backend_kind": "s3",
				"bucket":       "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true,
				"path": "/repos/repo-abs/backend.tf", "line_number": 2,
			}},
			Tfvars: []map[string]any{{
				"path":    "envs/qa.tfvars",
				"content": "aws_profile = \"acme-qa\"\n",
			}},
		})
		if len(got) != 1 || !got[0].BucketExact || got[0].Bucket != "acme-qa-terraform-state" || got[0].Environment != "qa" {
			t.Fatalf("EvaluateBackendStateKeys(abs path) = %#v, want exact bucket acme-qa-terraform-state env=qa", got)
		}
	})

	t.Run("negative: redacted values and unrelated sibling stack tfvars do not leak", func(t *testing.T) {
		t.Parallel()

		got := EvaluateBackendStateKeys("repo-neg", BackendConfigContext{
			Backends: []map[string]any{{
				"backend_kind": "s3",
				"bucket":       "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true,
				"path": "stacks/net/backend.tf", "line_number": 2,
			}},
			Tfvars: []map[string]any{
				{
					"path":    "stacks/net/qa.tfvars",
					"content": "aws_profile = \"redacted:hmac-sha256:secret\"\n",
				},
				{
					"path":    "stacks/other/prod.tfvars",
					"content": "aws_profile = \"acme-prod\"\n",
				},
			},
		})
		if len(got) != 1 {
			t.Fatalf("EvaluateBackendStateKeys() = %#v, want 1 unresolved candidate", got)
		}
		if got[0].BucketExact || got[0].Bucket != "" {
			t.Fatalf("candidate = %#v, want unresolved bucket when only redacted or sibling-stack tfvars exist", got[0])
		}
	})
}
