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

	t.Run("skeleton-redacted content tfvars preserves clean vars and rejects REDACTED_ markers", func(t *testing.T) {
		t.Parallel()

		got := EvaluateBackendStateKeys("repo-skel", BackendConfigContext{
			Backends: []map[string]any{{
				"backend_kind": "s3",
				"bucket":       "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true,
				"path": "backend.tf", "line_number": 2,
			}},
			Tfvars: []map[string]any{
				{
					"content_path": "envs/qa.tfvars",
					"content_body": "REDACTED_secret_literal\naws_profile = \"acme-qa\"\ndb_password = REDACTED_password_literal\naccount_id = \"111122223333\"\n",
				},
				{
					"content_path": "envs/bad.tfvars",
					"content_body": "aws_profile = \"REDACTED_secret_literal\"\n",
				},
				{
					"content_path": "envs/bad2.tfvars",
					"content_body": "aws_profile = \"acme-REDACTED_api_token\"\n",
				},
			},
		})
		if len(got) != 1 {
			t.Fatalf("EvaluateBackendStateKeys() = %#v, want exactly 1 clean QA candidate", got)
		}
		cand := got[0]
		if !cand.BucketExact || cand.Bucket != "acme-qa-terraform-state" || cand.Account != "111122223333" || cand.Environment != "qa" {
			t.Fatalf("candidate = %#v, want exact bucket acme-qa-terraform-state account=111122223333 env=qa", cand)
		}
	})
}

func TestExtractEnvironmentFromStringCompoundNonProdPreProd(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{raw: "acme-non-prod-terraform-state", want: "nonprod"},
		{raw: "acme-pre-prod-terraform-state", want: "preprod"},
		{raw: "envs/pre-prod/data.tf", want: "preprod"},
		{raw: "envs/non_prod/backend.tf", want: "nonprod"},
		{raw: "acme-non-production-state", want: "nonprod"},
		{raw: "acme-pre-prd-state", want: "preprod"},
		{raw: "acme-prod-terraform-state", want: "prod"},
		{raw: "envs/production/main.tf", want: "prod"},
		{raw: "envs/non-prod/prod.tfvars", want: ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			if got := extractEnvironmentFromString(tc.raw); got != tc.want {
				t.Fatalf("extractEnvironmentFromString(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestExtractScopeContextInstanceIDFallback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		bucket    string
		sourceKey string
		filePath  string
		vars      map[string]string
		wantAcct  string
		wantEnv   string
	}{
		{
			name:      "instance_id supplies env when hashed sourceKey carries none",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			vars:      map[string]string{"instance_id": "terraform-state-tier-qa"},
			wantEnv:   "qa",
		},
		{
			name:      "collector_instance_id supplies account and env",
			sourceKey: "s3:0123456789abcdef0123456789abcdef",
			vars:      map[string]string{"collector_instance_id": "terraform-state-111122223333-prod"},
			wantAcct:  "111122223333",
			wantEnv:   "prod",
		},
		{
			name: "explicit environment var overrides instance_id",
			vars: map[string]string{
				"environment": "prod",
				"instance_id": "terraform-state-tier-qa",
			},
			wantEnv: "prod",
		},
		{
			name: "explicit aws_profile overrides instance_id",
			vars: map[string]string{
				"aws_profile": "acme-staging",
				"instance_id": "terraform-state-tier-qa",
			},
			wantEnv: "staging",
		},
		{
			name: "explicit account_id overrides collector_instance_id account",
			vars: map[string]string{
				"account_id":            "999988887777",
				"collector_instance_id": "terraform-state-111122223333-qa",
			},
			wantAcct: "999988887777",
			wantEnv:  "qa",
		},
		{
			name:      "real S3 bucket and locator override instance_id",
			bucket:    "acme-prod-terraform-state",
			sourceKey: "s3://acme-prod-terraform-state/stack-alpha/terraform.tfstate",
			vars:      map[string]string{"instance_id": "terraform-state-tier-qa"},
			wantEnv:   "prod",
		},
		{
			name:     "filePath overrides instance_id",
			filePath: "envs/staging/main.tf",
			vars:     map[string]string{"instance_id": "terraform-state-tier-qa"},
			wantEnv:  "staging",
		},
		{
			name:    "conflicting env tokens inside instance_id fail closed",
			vars:    map[string]string{"instance_id": "terraform-state-dev-prod"},
			wantEnv: "",
		},
		{
			name:     "conflicting account tokens inside instance_id fail closed",
			vars:     map[string]string{"instance_id": "terraform-state-111122223333-222233334444-qa"},
			wantAcct: "",
			wantEnv:  "qa",
		},
		{
			name: "disagreeing instance_id and collector_instance_id fail closed",
			vars: map[string]string{
				"instance_id":           "terraform-state-tier-qa",
				"collector_instance_id": "terraform-state-tier-prod",
			},
			wantEnv: "",
		},
		{
			name:    "redacted instance_id is ignored",
			vars:    map[string]string{"instance_id": "redacted:hmac-sha256:qa"},
			wantEnv: "",
		},
		{
			name:    "instance_id without env or account yields empty",
			vars:    map[string]string{"instance_id": "terraform-state-default"},
			wantEnv: "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotAcct, gotEnv := ExtractScopeContext(tc.bucket, tc.sourceKey, tc.filePath, tc.vars)
			if gotAcct != tc.wantAcct || gotEnv != tc.wantEnv {
				t.Fatalf("ExtractScopeContext(%q, %q, %q, %v) = (%q, %q), want (%q, %q)",
					tc.bucket, tc.sourceKey, tc.filePath, tc.vars, gotAcct, gotEnv, tc.wantAcct, tc.wantEnv)
			}
		})
	}
}
