// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
)

func TestSummarizeRepoTerraformConfigFingerprintsAndCandidates(t *testing.T) {
	t.Parallel()

	baseRows := []RepoTerraformConfigRow{
		{
			RepoID:        "repo-infra",
			RelativePath:  "envs/prod/main.tf",
			StableFactKey: "file:envs/prod/main.tf",
			Payload: []byte(`{
				"terraform_backends": [{"backend_kind": "s3", "bucket": "tf-state-prod", "bucket_is_literal": true, "key": "app/terraform.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}],
				"terraform_resources": [{"resource_type": "aws_s3_bucket", "resource_name": "assets", "address": "aws_s3_bucket.assets"}],
				"terraform_variables": [],
				"terraform_locals": []
			}`),
		},
	}

	baseSummary, err := SummarizeRepoTerraformConfig("/tmp/repo-infra", baseRows)
	if err != nil {
		t.Fatalf("SummarizeRepoTerraformConfig(base) error = %v", err)
	}
	if !baseSummary.HasTerraformConfig {
		t.Fatal("HasTerraformConfig = false, want true")
	}
	if baseSummary.ConfigFingerprint == "" {
		t.Fatal("ConfigFingerprint is empty")
	}
	if got, want := len(baseSummary.Backends), 1; got != want {
		t.Fatalf("len(Backends) = %d, want %d", got, want)
	}
	wantHash := terraformstate.ScopeLocatorHash(terraformstate.BackendS3, "s3://tf-state-prod/app/terraform.tfstate")
	if baseSummary.Backends[0].LocatorHash != wantHash {
		t.Fatalf("Backends[0].LocatorHash = %q, want %q", baseSummary.Backends[0].LocatorHash, wantHash)
	}

	// Reordered JSON keys / different file slice order must yield identical fingerprint.
	reorderedRows := []RepoTerraformConfigRow{
		{
			RepoID:        "repo-infra",
			RelativePath:  "envs/prod/main.tf",
			StableFactKey: "file:envs/prod/main.tf",
			Payload: []byte(`{
				"terraform_resources": [{"address": "aws_s3_bucket.assets", "resource_name": "assets", "resource_type": "aws_s3_bucket"}],
				"terraform_backends": [{"region_is_literal": true, "region": "us-east-1", "key_is_literal": true, "key": "app/terraform.tfstate", "bucket_is_literal": true, "bucket": "tf-state-prod", "backend_kind": "s3"}],
				"terraform_variables": [{"name": "unused_var", "default": "v1"}],
				"terraform_locals": []
			}`),
		},
	}
	reorderedSummary, err := SummarizeRepoTerraformConfig("/tmp/repo-infra", reorderedRows)
	if err != nil {
		t.Fatalf("SummarizeRepoTerraformConfig(reordered) error = %v", err)
	}
	if reorderedSummary.ConfigFingerprint != baseSummary.ConfigFingerprint {
		t.Fatalf("unchanged TerraformBackend/TerraformResource fingerprint drifted: %q vs %q", reorderedSummary.ConfigFingerprint, baseSummary.ConfigFingerprint)
	}

	// Changing TerraformResource must change fingerprint.
	changedResourceRows := []RepoTerraformConfigRow{
		{
			RepoID:        "repo-infra",
			RelativePath:  "envs/prod/main.tf",
			StableFactKey: "file:envs/prod/main.tf",
			Payload: []byte(`{
				"terraform_backends": [{"backend_kind": "s3", "bucket": "tf-state-prod", "bucket_is_literal": true, "key": "app/terraform.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}],
				"terraform_resources": [{"resource_type": "aws_s3_bucket", "resource_name": "assets_v2", "address": "aws_s3_bucket.assets_v2"}],
				"terraform_variables": [],
				"terraform_locals": []
			}`),
		},
	}
	changedResourceSummary, err := SummarizeRepoTerraformConfig("/tmp/repo-infra", changedResourceRows)
	if err != nil {
		t.Fatalf("SummarizeRepoTerraformConfig(changedResource) error = %v", err)
	}
	if changedResourceSummary.ConfigFingerprint == baseSummary.ConfigFingerprint {
		t.Fatal("ConfigFingerprint did not change after modifying TerraformResource")
	}

	// Changing TerraformBackend must change fingerprint.
	changedBackendRows := []RepoTerraformConfigRow{
		{
			RepoID:        "repo-infra",
			RelativePath:  "envs/prod/main.tf",
			StableFactKey: "file:envs/prod/main.tf",
			Payload: []byte(`{
				"terraform_backends": [{"backend_kind": "s3", "bucket": "tf-state-prod-v2", "bucket_is_literal": true, "key": "app/terraform.tfstate", "key_is_literal": true, "region": "us-east-1", "region_is_literal": true}],
				"terraform_resources": [{"resource_type": "aws_s3_bucket", "resource_name": "assets", "address": "aws_s3_bucket.assets"}],
				"terraform_variables": [],
				"terraform_locals": []
			}`),
		},
	}
	changedBackendSummary, err := SummarizeRepoTerraformConfig("/tmp/repo-infra", changedBackendRows)
	if err != nil {
		t.Fatalf("SummarizeRepoTerraformConfig(changedBackend) error = %v", err)
	}
	if changedBackendSummary.ConfigFingerprint == baseSummary.ConfigFingerprint {
		t.Fatal("ConfigFingerprint did not change after modifying TerraformBackend")
	}

	// Empty rows report HasTerraformConfig=false.
	emptySummary, err := SummarizeRepoTerraformConfig("/tmp/repo-infra", nil)
	if err != nil {
		t.Fatalf("SummarizeRepoTerraformConfig(empty) error = %v", err)
	}
	if emptySummary.HasTerraformConfig {
		t.Fatal("HasTerraformConfig = true for empty rows, want false")
	}
}
