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
					"path": "envs/qa.tfvars",
					"tfvars_scalar_values": map[string]any{
						"aws_profile": "acme-qa",
						"account_id":  "111122223333",
					},
				},
				{
					"path": "envs/prod.tfvars.json",
					"tfvars_scalar_values": map[string]any{
						"aws_profile": "acme-prod",
						"account_id":  "999988887777",
					},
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
				"path":                 "envs/qa.tfvars",
				"tfvars_scalar_values": map[string]any{"aws_profile": "acme-qa"},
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
					"path":                 "stacks/net/qa.tfvars",
					"tfvars_scalar_values": map[string]any{"aws_profile": "redacted:hmac-sha256:secret"},
				},
				{
					"path":                 "stacks/other/prod.tfvars",
					"tfvars_scalar_values": map[string]any{"aws_profile": "acme-prod"},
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
					"tfvars_scalar_values": map[string]any{
						"aws_profile": "acme-qa",
						"account_id":  "111122223333",
					},
				},
				{
					"content_path":         "envs/bad.tfvars",
					"tfvars_scalar_values": map[string]any{"aws_profile": "REDACTED_secret_literal"},
				},
				{
					"content_path":         "envs/bad2.tfvars",
					"tfvars_scalar_values": map[string]any{"aws_profile": "acme-REDACTED_api_token"},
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

func TestExtractScopeContextAndEvaluateBackendStateKeysIgnoreInstanceIDVars(t *testing.T) {
	t.Parallel()

	acct, env := ExtractScopeContext("", "s3:0123456789abcdef0123456789abcdef", "backend.tf", map[string]string{
		"instance_id":           "orders-prod-111122223333",
		"collector_instance_id": "terraform-state-222233334444-qa",
	})
	if acct != "" || env != "" {
		t.Fatalf("ExtractScopeContext() = (%q, %q), want (\"\", \"\") when only instance_id vars are set", acct, env)
	}

	got := EvaluateBackendStateKeys("repo-db", BackendConfigContext{
		Backends: []map[string]any{{
			"backend_kind": "s3",
			"bucket":       "acme-terraform-state", "bucket_is_literal": true,
			"key": "stack-db/terraform.tfstate", "key_is_literal": true,
			"path": "backend.tf", "line_number": 2,
		}},
		Variables: []map[string]any{
			{"name": "instance_id", "default": "db-prod-111122223333", "path": "variables.tf"},
			{"name": "collector_instance_id", "default": "worker-qa-222233334444", "path": "variables.tf"},
		},
		Tfvars: []map[string]any{{
			"path":                 "defaults.tfvars",
			"tfvars_scalar_values": map[string]any{"instance_id": "orders-staging-333344445555"},
		}},
	})
	if len(got) == 0 {
		t.Fatal("EvaluateBackendStateKeys() returned 0 candidates, want >=1")
	}
	for _, cand := range got {
		if cand.Account != "" || cand.Environment != "" {
			t.Fatalf("EvaluateBackendStateKeys() stamped instance_id onto owner candidate: %#v", cand)
		}
	}
}

func TestApplyCollectorInstanceHints(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		bucket      string
		sourceKey   string
		filePath    string
		vars        map[string]string
		instanceIDs []string
		wantAcct    string
		wantEnv     string
	}{
		{
			name:        "instance_id supplies env when hashed sourceKey carries none",
			sourceKey:   "s3:0123456789abcdef0123456789abcdef",
			instanceIDs: []string{"", "terraform-state-tier-qa"},
			wantEnv:     "qa",
		},
		{
			name:        "collector_instance_id supplies account and env",
			sourceKey:   "s3:0123456789abcdef0123456789abcdef",
			instanceIDs: []string{"terraform-state-111122223333-prod"},
			wantAcct:    "111122223333",
			wantEnv:     "prod",
		},
		{
			name:        "explicit environment var overrides instance_id",
			vars:        map[string]string{"environment": "prod"},
			instanceIDs: []string{"terraform-state-tier-qa"},
			wantEnv:     "prod",
		},
		{
			name:        "explicit aws_profile overrides instance_id",
			vars:        map[string]string{"aws_profile": "acme-staging"},
			instanceIDs: []string{"terraform-state-tier-qa"},
			wantEnv:     "staging",
		},
		{
			name:        "explicit account_id accepts env from non-contradicting collector_instance_id",
			vars:        map[string]string{"account_id": "999988887777"},
			instanceIDs: []string{"terraform-state-tier-qa"},
			wantAcct:    "999988887777",
			wantEnv:     "qa",
		},
		{
			name:        "explicit account_id rejects env from contradicting-account collector_instance_id",
			vars:        map[string]string{"account_id": "999988887777"},
			instanceIDs: []string{"terraform-state-111122223333-qa"},
			wantAcct:    "999988887777",
			wantEnv:     "",
		},
		{
			name:        "bucket env rejects account from contradicting-env collector_instance_id",
			sourceKey:   "s3://acme-qa-terraform-state/app/terraform.tfstate",
			instanceIDs: []string{"terraform-state-111122223333-prod"},
			wantAcct:    "",
			wantEnv:     "qa",
		},
		{
			name:        "bucket env rejects account when collector_instance_id carries conflicting env tokens",
			sourceKey:   "s3://acme-qa-terraform-state/app/terraform.tfstate",
			instanceIDs: []string{"terraform-state-111122223333-dev-prod"},
			wantAcct:    "",
			wantEnv:     "qa",
		},
		{
			name:        "explicit account_id rejects env when collector_instance_id carries conflicting account tokens",
			vars:        map[string]string{"account_id": "111122223333"},
			instanceIDs: []string{"terraform-state-111122223333-222233334444-qa"},
			wantAcct:    "111122223333",
			wantEnv:     "",
		},
		{
			name:        "bucket env accepts account from matching-env collector_instance_id",
			sourceKey:   "s3://acme-qa-terraform-state/app/terraform.tfstate",
			instanceIDs: []string{"terraform-state-111122223333-qa"},
			wantAcct:    "111122223333",
			wantEnv:     "qa",
		},
		{
			name:        "real S3 bucket and locator override instance_id",
			bucket:      "acme-prod-terraform-state",
			sourceKey:   "s3://acme-prod-terraform-state/stack-alpha/terraform.tfstate",
			instanceIDs: []string{"terraform-state-tier-qa"},
			wantEnv:     "prod",
		},
		{
			name:        "filePath overrides instance_id",
			filePath:    "envs/staging/main.tf",
			instanceIDs: []string{"terraform-state-tier-qa"},
			wantEnv:     "staging",
		},
		{
			name:        "conflicting env tokens inside instance_id fail closed",
			instanceIDs: []string{"terraform-state-dev-prod"},
			wantEnv:     "",
		},
		{
			name:        "conflicting env in first identifier fails closed even when second has single env",
			instanceIDs: []string{"terraform-state-dev-prod", "terraform-state-tier-qa"},
			wantEnv:     "",
		},
		{
			name:        "conflicting env in second identifier fails closed even when first has single env",
			instanceIDs: []string{"terraform-state-tier-qa", "terraform-state-dev-prod"},
			wantEnv:     "",
		},
		{
			name:        "conflicting account tokens inside instance_id fail closed while keeping unambiguous env",
			instanceIDs: []string{"terraform-state-111122223333-222233334444-qa"},
			wantAcct:    "",
			wantEnv:     "qa",
		},
		{
			name:        "conflicting account in first identifier fails closed even when second has single account",
			instanceIDs: []string{"terraform-state-111122223333-222233334444", "terraform-state-111122223333"},
			wantAcct:    "",
		},
		{
			name:        "conflicting account in second identifier fails closed even when first has single account",
			instanceIDs: []string{"terraform-state-111122223333", "terraform-state-111122223333-222233334444"},
			wantAcct:    "",
		},
		{
			name:        "disagreeing instance_id and collector_instance_id fail closed",
			instanceIDs: []string{"terraform-state-tier-prod", "terraform-state-tier-qa"},
			wantEnv:     "",
		},
		{
			name:        "token-free identifier paired with single-token identifier accepts token",
			instanceIDs: []string{"terraform-state-default", "terraform-state-tier-qa"},
			wantEnv:     "qa",
		},
		{
			name:        "redacted instance_id is ignored",
			instanceIDs: []string{"redacted:hmac-sha256:qa"},
			wantEnv:     "",
		},
		{
			name:        "both account and env already resolved returns unchanged",
			vars:        map[string]string{"account_id": "111122223333", "environment": "prod"},
			instanceIDs: []string{"terraform-state-999988887777-qa"},
			wantAcct:    "111122223333",
			wantEnv:     "prod",
		},
		{
			name:        "instance_id without env or account yields empty",
			instanceIDs: []string{"terraform-state-default"},
			wantEnv:     "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			baseAcct, baseEnv := ExtractScopeContext(tc.bucket, tc.sourceKey, tc.filePath, tc.vars)
			gotAcct, gotEnv := ApplyCollectorInstanceHints(baseAcct, baseEnv, tc.instanceIDs...)
			if gotAcct != tc.wantAcct || gotEnv != tc.wantEnv {
				t.Fatalf("ApplyCollectorInstanceHints(%q, %q, %v) = (%q, %q), want (%q, %q)",
					baseAcct, baseEnv, tc.instanceIDs, gotAcct, gotEnv, tc.wantAcct, tc.wantEnv)
			}
		})
	}
}
