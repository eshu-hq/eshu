// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"testing"
	"time"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// remoteStateKeyFixture drives enrichRedactedRemoteStateFromHCL for one
// redacted data.terraform_remote_state.stack_a read in repo-consumer. The fake
// queryer answers, in order: the consumer commit's HCL terraform_data_sources,
// then the canonical backend scan the state-key fallback reads.
func runRemoteStateKeyFixture(t *testing.T, dataSources string, backendRows [][]any) tfstatecloud.RemoteStateReadEvidence {
	t.Helper()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{[]byte(dataSources)}}},
		{rows: backendRows},
	}}
	store := CrossStackStore{
		DB:              db,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	scopeKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "consumer-hash"}
	resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
		scopeKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-consumer", ScopeID: "repository:repo-consumer", CommitID: "gen-consumer"}},
	}
	evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: "state-scope-consumer",
		Address:      "data.terraform_remote_state.stack_a",
	}}}
	err := store.enrichRedactedRemoteStateFromHCL(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey},
		resolutions,
		&evidence,
	)
	if err != nil {
		t.Fatalf("enrichRedactedRemoteStateFromHCL() error = %v", err)
	}
	return evidence.RemoteStateReads[0]
}

func backendRow(repo, bucket string, bucketLiteral bool) []any {
	return []any{
		repo,
		"repository:" + repo,
		"gen-" + repo,
		time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC),
		"/repos/" + repo,
		[]byte(`[{"backend_kind":"s3","bucket":"` + bucket + `","bucket_is_literal":` + boolJSON(bucketLiteral) +
			`,"key":"stack-a/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,` +
			`"path":"/repos/` + repo + `/backend.tf","line_number":3,"uid":"tb-` + repo + `"}]`),
	}
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

const interpolatedBucketDataSource = `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
	`"remote_state_config":{"key":"stack-a/terraform.tfstate"},` +
	`"remote_state_locator":{"bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
	`"path":"main.tf","line_number":10}]`

func TestHCLRemoteStateInterpolatedBucketResolvesUniqueKeyOwner(t *testing.T) {
	t.Parallel()

	got := runRemoteStateKeyFixture(t, interpolatedBucketDataSource, [][]any{
		backendRow("repo-owner", "${var.aws_profile}-terraform-state", false),
		backendRow("repo-consumer", "${var.aws_profile}-terraform-state", false),
	})
	if got.Ambiguous {
		t.Fatalf("read = %#v, want resolved, not ambiguous", got)
	}
	if got.TargetBackendUID != "tb-repo-owner" || got.BackendKind != "s3" {
		t.Fatalf("read = %#v, want target tb-repo-owner over s3", got)
	}
	if got.LocatorHash != StateKeyLocatorHash("s3", "stack-a/terraform.tfstate") {
		t.Fatalf("read.LocatorHash = %q, want the key-scoped hash for an unresolved owner bucket", got.LocatorHash)
	}
	if got.ResolutionMode != string(tfstatebackend.StateKeyModeUniqueKeyFallback) {
		t.Fatalf("read.ResolutionMode = %q, want unique_key_fallback", got.ResolutionMode)
	}
}

func TestHCLRemoteStateInterpolatedBucketAmbiguousKeyOwnersFailClosed(t *testing.T) {
	t.Parallel()

	got := runRemoteStateKeyFixture(t, interpolatedBucketDataSource, [][]any{
		backendRow("repo-owner-1", "${var.env}-tfstate", false),
		backendRow("repo-owner-2", "tfstate-prod", true),
	})
	if !got.Ambiguous || got.TargetBackendUID != "" {
		t.Fatalf("read = %#v, want ambiguous with no target", got)
	}
}

func TestHCLRemoteStateSelfOwnedKeyStaysUnresolved(t *testing.T) {
	t.Parallel()

	got := runRemoteStateKeyFixture(t, interpolatedBucketDataSource, [][]any{
		backendRow("repo-consumer", "${var.env}-tfstate", false),
	})
	if got.Ambiguous || got.TargetBackendUID != "" {
		t.Fatalf("read = %#v, want unresolved: a stack never owns its own remote read", got)
	}
}

func TestHCLRemoteStateLiteralBucketMismatchNeverMatches(t *testing.T) {
	t.Parallel()

	literal := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
		`"remote_state_config":{"bucket":"tfstate-a","key":"stack-a/terraform.tfstate"},` +
		`"remote_state_locator":{"bucket":"tfstate-a","bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
		`"path":"main.tf","line_number":10}]`
	// The exact locator read (s3://tfstate-a/...) finds no owner; the key
	// fallback then sees only a literal bucket that disagrees.
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{[]byte(literal)}}},
		{rows: [][]any{backendRow("repo-owner", "tfstate-b", true)}},
		{rows: [][]any{backendRow("repo-owner", "tfstate-b", true)}},
	}}
	store := CrossStackStore{
		DB:              db,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	scopeKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "consumer-hash"}
	resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
		scopeKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-consumer", ScopeID: "repository:repo-consumer", CommitID: "gen-consumer"}},
	}
	evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: "state-scope-consumer",
		Address:      "data.terraform_remote_state.stack_a",
	}}}
	if err := store.enrichRedactedRemoteStateFromHCL(context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey}, resolutions, &evidence); err != nil {
		t.Fatalf("enrichRedactedRemoteStateFromHCL() error = %v", err)
	}
	got := evidence.RemoteStateReads[0]
	if got.Ambiguous || got.TargetBackendUID != "" {
		t.Fatalf("read = %#v, want unresolved for disagreeing literal buckets", got)
	}
}

func TestHCLRemoteStateLiteralBucketResolvesExactOwner(t *testing.T) {
	t.Parallel()

	literal := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
		`"remote_state_config":{"bucket":"tfstate-a","key":"stack-a/terraform.tfstate"},` +
		`"remote_state_locator":{"bucket":"tfstate-a","bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
		`"path":"main.tf","line_number":10}]`
	got := runRemoteStateKeyFixture(t, literal, [][]any{backendRow("repo-owner", "tfstate-a", true)})
	if got.Ambiguous || got.TargetBackendUID != "tb-repo-owner" {
		t.Fatalf("read = %#v, want exact-locator owner tb-repo-owner", got)
	}
	if got.ResolutionMode != "" && got.ResolutionMode != string(tfstatebackend.StateKeyModeExactLocator) {
		t.Fatalf("read.ResolutionMode = %q, want exact", got.ResolutionMode)
	}
}
