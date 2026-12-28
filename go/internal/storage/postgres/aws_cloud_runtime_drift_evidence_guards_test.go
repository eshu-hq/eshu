// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

const guardsStateScope = "state_snapshot:s3:hash-guards"

func guardsExternalModules() map[string]tfstate.ExternalModuleCall {
	return map[string]tfstate.ExternalModuleCall{
		"module.app": {
			ModuleAddress:  "module.app",
			ModuleSource:   "terraform-aws-modules/autoscaling/aws",
			Classification: "external_registry",
			ModuleUID:      "mod-app",
		},
	}
}

func guardsStateByARN(address string) map[string][]awsRuntimeStateResourceRow {
	return map[string][]awsRuntimeStateResourceRow{
		"arn:aws:s3:::guards-bucket": {{
			scopeID:      guardsStateScope,
			generationID: "state-gen-1",
			resource:     &cloudruntime.ResourceRow{Address: address, ResourceType: "aws_s3_bucket"},
		}},
	}
}

func guardsConfig(byAddress map[string]*cloudruntime.ResourceRow) awsRuntimeConfigRows {
	return awsRuntimeConfigRows{
		byAddress:       byAddress,
		externalModules: guardsExternalModules(),
		anchor:          tfstatebackend.CommitAnchor{RepoID: "stack-infra", ScopeID: "repository:stack-infra", CommitID: "gen-1"},
	}
}

func TestAttachModuleBackedConfigRowsHappyPathAddsRow(t *testing.T) {
	t.Parallel()

	const address = "module.app.aws_s3_bucket.this[0]"
	configByScope := map[string]awsRuntimeConfigRows{
		guardsStateScope: guardsConfig(map[string]*cloudruntime.ResourceRow{}),
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{}

	if err := loader.attachModuleBackedConfigRows(context.Background(), guardsStateByARN(address), configByScope); err != nil {
		t.Fatalf("attachModuleBackedConfigRows() error = %v, want nil", err)
	}
	got := configByScope[guardsStateScope].byAddress[address]
	if got == nil || got.ModuleBacking == nil || got.ModuleBacking.ModuleUID != "mod-app" || got.Address != "module.app" {
		t.Fatalf("byAddress[%q] = %+v, want module-backed row for mod-app at module.app", address, got)
	}
}

func TestAttachModuleBackedConfigRowsOwnerIssueSkips(t *testing.T) {
	t.Parallel()

	const address = "module.app.aws_s3_bucket.this[0]"
	config := guardsConfig(map[string]*cloudruntime.ResourceRow{})
	config.ownerIssue = cloudruntime.FindingKindUnknownCloudResource
	configByScope := map[string]awsRuntimeConfigRows{guardsStateScope: config}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{}

	if err := loader.attachModuleBackedConfigRows(context.Background(), guardsStateByARN(address), configByScope); err != nil {
		t.Fatalf("attachModuleBackedConfigRows() error = %v, want nil", err)
	}
	if got := configByScope[guardsStateScope].byAddress; len(got) != 0 {
		t.Fatalf("byAddress = %+v, want empty: an owner issue must skip module backing", got)
	}
}

func TestAttachModuleBackedConfigRowsAlreadyPopulatedSkips(t *testing.T) {
	t.Parallel()

	const address = "module.app.aws_s3_bucket.this[0]"
	existing := &cloudruntime.ResourceRow{Address: "aws_s3_bucket.existing", ResourceType: "aws_s3_bucket"}
	configByScope := map[string]awsRuntimeConfigRows{
		guardsStateScope: guardsConfig(map[string]*cloudruntime.ResourceRow{address: existing}),
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{}

	if err := loader.attachModuleBackedConfigRows(context.Background(), guardsStateByARN(address), configByScope); err != nil {
		t.Fatalf("attachModuleBackedConfigRows() error = %v, want nil", err)
	}
	if got := configByScope[guardsStateScope].byAddress[address]; got != existing {
		t.Fatalf("byAddress[%q] = %+v, want the pre-existing row untouched", address, got)
	}
}

func TestAttachModuleBackedConfigRowsNilResourceSkips(t *testing.T) {
	t.Parallel()

	configByScope := map[string]awsRuntimeConfigRows{
		guardsStateScope: guardsConfig(map[string]*cloudruntime.ResourceRow{}),
	}
	stateByARN := map[string][]awsRuntimeStateResourceRow{
		"arn:aws:s3:::guards-bucket": {{scopeID: guardsStateScope, generationID: "state-gen-1", resource: nil}},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{}

	if err := loader.attachModuleBackedConfigRows(context.Background(), stateByARN, configByScope); err != nil {
		t.Fatalf("attachModuleBackedConfigRows() error = %v, want nil", err)
	}
	if got := configByScope[guardsStateScope].byAddress; len(got) != 0 {
		t.Fatalf("byAddress = %+v, want empty for a nil state resource", got)
	}
}

func TestAttachModuleBackedConfigRowsMissingScopeSkips(t *testing.T) {
	t.Parallel()

	configByScope := map[string]awsRuntimeConfigRows{}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{}

	err := loader.attachModuleBackedConfigRows(
		context.Background(), guardsStateByARN("module.app.aws_s3_bucket.this[0]"), configByScope,
	)
	if err != nil {
		t.Fatalf("attachModuleBackedConfigRows() error = %v, want nil", err)
	}
	if len(configByScope) != 0 {
		t.Fatalf("configByScope = %+v, want unchanged when the state scope has no config", configByScope)
	}
}

func TestSecondaryModuleOverlaidConfigRetryGuards(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		activeGen string
		wantCalls int
		wantErr   error
	}{
		{name: "empty_active_generation_no_retry", activeGen: "", wantCalls: 1, wantErr: tfstate.ErrSecondaryModuleGenerationMismatch},
		{name: "whitespace_active_generation_no_retry", activeGen: "   ", wantCalls: 1, wantErr: tfstate.ErrSecondaryModuleGenerationMismatch},
		{name: "active_equals_requested_no_retry", activeGen: "gen-1", wantCalls: 1, wantErr: tfstate.ErrSecondaryModuleGenerationMismatch},
		{name: "active_differs_retries_and_succeeds", activeGen: "gen-live", wantCalls: 2, wantErr: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			var retryGen string
			loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
				OverlaidConfig: func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
					calls++
					if calls > 1 {
						retryGen = generationID
					}
					if generationID == "gen-live" {
						return tfstate.NewOverlaidConfig(nil, nil, nil), nil
					}
					return tfstate.OverlaidConfig{}, &DriftConfigGenerationMismatchError{
						ScopeID:          scopeID,
						AnchorGeneration: generationID,
						ActiveGeneration: tc.activeGen,
					}
				},
			}
			fn := loader.secondaryModuleOverlaidConfig()
			if fn == nil {
				t.Fatal("secondaryModuleOverlaidConfig() = nil, want a wrapper when OverlaidConfig is set")
			}
			_, err := fn(context.Background(), "repository:tf-rds", "gen-1")
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("error = %v, want nil after a successful retry", err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if calls != tc.wantCalls {
				t.Fatalf("OverlaidConfig calls = %d, want %d (retry only for a non-empty differing active generation)", calls, tc.wantCalls)
			}
			if tc.wantCalls == 2 && retryGen != "gen-live" {
				t.Fatalf("retry generation = %q, want gen-live", retryGen)
			}
		})
	}
}

func TestSecondaryModuleOverlaidConfigRetryNonMismatchError(t *testing.T) {
	t.Parallel()

	retryErr := errors.New("overlay read offline")
	calls := 0
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		OverlaidConfig: func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
			calls++
			if generationID == "gen-live" {
				return tfstate.OverlaidConfig{}, retryErr
			}
			return tfstate.OverlaidConfig{}, &DriftConfigGenerationMismatchError{
				ScopeID:          scopeID,
				AnchorGeneration: generationID,
				ActiveGeneration: "gen-live",
			}
		},
	}
	_, err := loader.secondaryModuleOverlaidConfig()(context.Background(), "repository:tf-rds", "gen-1")
	if !errors.Is(err, retryErr) {
		t.Fatalf("error = %v, want the retry error %v, not a degraded mismatch", err, retryErr)
	}
	if calls != 2 {
		t.Fatalf("OverlaidConfig calls = %d, want 2", calls)
	}
}

func TestParseStateSnapshotScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		scopeID     string
		wantBackend string
		wantLocator string
		wantOK      bool
	}{
		{name: "valid", scopeID: "state_snapshot:s3:abc", wantBackend: "s3", wantLocator: "abc", wantOK: true},
		{name: "valid_surrounding_space", scopeID: "  state_snapshot:s3:abc  ", wantBackend: "s3", wantLocator: "abc", wantOK: true},
		{name: "valid_locator_with_colon", scopeID: "state_snapshot:gcs:abc:extra", wantBackend: "gcs", wantLocator: "abc:extra", wantOK: true},
		{name: "missing_prefix", scopeID: "repository:infra", wantBackend: "", wantLocator: "", wantOK: false},
		{name: "empty", scopeID: "", wantBackend: "", wantLocator: "", wantOK: false},
		{name: "prefix_only", scopeID: "state_snapshot:", wantBackend: "", wantLocator: "", wantOK: false},
		{name: "missing_second_colon", scopeID: "state_snapshot:s3", wantBackend: "s3", wantLocator: "", wantOK: false},
		{name: "empty_backend", scopeID: "state_snapshot::abc", wantBackend: "", wantLocator: "abc", wantOK: false},
		{name: "whitespace_backend", scopeID: "state_snapshot: :abc", wantBackend: "", wantLocator: "abc", wantOK: false},
		{name: "empty_locator", scopeID: "state_snapshot:s3:", wantBackend: "s3", wantLocator: "", wantOK: false},
		{name: "whitespace_locator", scopeID: "state_snapshot:s3: ", wantBackend: "s3", wantLocator: "", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backend, locator, ok := parseStateSnapshotScope(tc.scopeID)
			if backend != tc.wantBackend || locator != tc.wantLocator || ok != tc.wantOK {
				t.Fatalf("parseStateSnapshotScope(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.scopeID, backend, locator, ok, tc.wantBackend, tc.wantLocator, tc.wantOK)
			}
		})
	}
}

func TestConfigRowFromExternalModuleResolutionResolvedRepoAttributes(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{RepoID: "stack-infra", ScopeID: "repository:stack-infra"}
	base := tfstate.ExternalModuleStateResolution{
		Matched:               true,
		ModuleAddress:         "module.rds",
		ModuleSource:          "git::https://github.com/org/tf-rds.git",
		Classification:        tfstate.ExternalModuleClassificationExternalGit,
		ModuleUID:             "mod-rds",
		ResolvedResourceAddr:  "aws_rds_cluster_instance.this",
		ResolvedResourceType:  "aws_rds_cluster_instance",
		ResolvedResourceScope: "repository:tf-rds",
	}

	withRepo := base
	withRepo.ResolvedResourceRepoID = "  tf-rds  "
	got := configRowFromExternalModuleResolution(anchor, "aws_rds_cluster_instance", withRepo)
	if got.Address != "aws_rds_cluster_instance.this" || got.ScopeID != "repository:tf-rds" || got.ResourceType != "aws_rds_cluster_instance" {
		t.Fatalf("resolved row = %+v, want the cross-repo resource identity", got)
	}
	if got.Attributes["git_repo_id"] != "tf-rds" {
		t.Fatalf("Attributes = %v, want git_repo_id=tf-rds (trimmed) for a non-empty resolved repo", got.Attributes)
	}

	for _, repoID := range []string{"", "   "} {
		withoutRepo := base
		withoutRepo.ResolvedResourceRepoID = repoID
		got := configRowFromExternalModuleResolution(anchor, "aws_rds_cluster_instance", withoutRepo)
		if got.Attributes != nil {
			t.Fatalf("Attributes = %v for resolved repo %q, want nil (no git_repo_id stamped)", got.Attributes, repoID)
		}
		if got.Address != "aws_rds_cluster_instance.this" {
			t.Fatalf("Address = %q, want the resolved resource address even without a repo id", got.Address)
		}
	}
}

func TestConfigRowFromExternalModuleResolutionFallsBackToModule(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{RepoID: "stack-infra", ScopeID: "repository:stack-infra"}
	res := tfstate.ExternalModuleStateResolution{
		Matched:        true,
		ModuleAddress:  "module.app",
		ModuleSource:   "terraform-aws-modules/autoscaling/aws",
		Classification: "external_registry",
		ModuleUID:      "mod-app",
	}
	got := configRowFromExternalModuleResolution(anchor, "aws_s3_bucket", res)
	if got.Address != "module.app" || got.ScopeID != "repository:stack-infra" || got.ResourceType != "aws_s3_bucket" {
		t.Fatalf("fallback row = %+v, want the owning module declaration in the anchor scope", got)
	}
	if got.Attributes["git_repo_id"] != "stack-infra" {
		t.Fatalf("Attributes = %v, want git_repo_id=stack-infra from the anchor", got.Attributes)
	}
	if got.ModuleBacking == nil || got.ModuleBacking.ModuleUID != "mod-app" {
		t.Fatalf("ModuleBacking = %+v, want mod-app", got.ModuleBacking)
	}
}
