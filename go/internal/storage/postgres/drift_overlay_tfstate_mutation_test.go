// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

func TestOverlayEnvelope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
		wantKind string
		wantKey  string
	}{
		{"empty defaults to file", "", "file", "relative_path"},
		{"blank defaults to file", "  ", "file", "relative_path"},
		{"file uses relative path", "file", "file", "relative_path"},
		{"content uses content path", "content", "content", "content_path"},
		{"other kind uses relative path", "repository", "repository", "relative_path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := overlayEnvelope(driftOverlayRow{
				factID: "f-1", scopeID: "scope-a", generationID: "gen-1",
				factKind: tc.factKind, stableKey: "k-1", relativePath: "envs/prod.tfvars",
			})
			if env.FactKind != tc.wantKind {
				t.Fatalf("FactKind = %q, want %q", env.FactKind, tc.wantKind)
			}
			if got := env.Payload[tc.wantKey]; got != "envs/prod.tfvars" {
				t.Fatalf("Payload[%q] = %v, want envs/prod.tfvars (payload %#v)", tc.wantKey, got, env.Payload)
			}
			if len(env.Payload) != 1 {
				t.Fatalf("Payload = %#v, want exactly one path key", env.Payload)
			}
		})
	}
}

func driftRegionBackendContext() []byte {
	return []byte(`{"terraform_variables":[{"name":"aws_region","path":"variables.tf"}],` +
		`"terraform_backends":[{"backend_kind":"s3","bucket":"app-tfstate-prod","bucket_is_literal":true,` +
		`"key":"services/api/terraform.tfstate","key_is_literal":true,"region":"var.aws_region",` +
		`"region_is_literal":false,"path":"/repos/repo-a/backend.tf","line_number":2,"uid":"tb-a"}],` +
		`"terraform_locals":[]}`)
}

func driftBucketBackendContext() []byte {
	return []byte(`{"terraform_variables":[],` +
		`"terraform_backends":[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,` +
		`"key":"stack-a/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,` +
		`"path":"/repos/repo-a/backend.tf","line_number":2,"uid":"tb-a"}],` +
		`"terraform_locals":[]}`)
}

func driftCanonicalRow(observed time.Time, ctx []byte) []any {
	return []any{
		"repo-a", "repository:repo-a", "gen-a", observed, "/repos/repo-a", ctx,
		"f-a", "file:repo-a:backend.tf", false, "backend.tf",
	}
}

func driftVarRow(observed time.Time, repoID, content string) []any {
	return []any{
		"c-a", "repository:repo-a", "gen-a", "content", "content:repo-a:envs/prod.tfvars", false,
		"envs/prod.tfvars", repoID, content, []byte(`[]`), observed,
	}
}

// TestDriftLocatorsFetchTfvarsForRegionOnly pins
// loadDriftCanonicalGroupsOnSnapshot(ctx, snapshot, true) on the locator
// path: bucket and key are literal, only region needs *.tfvars.
func TestDriftLocatorsFetchTfvarsForRegionOnly(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	hash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://app-tfstate-prod/services/api/terraform.tfstate")
	fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{driftCanonicalRow(observed, driftRegionBackendContext())}},
		{},
		{rows: [][]any{driftVarRow(observed, "repo-a", "aws_region = \"us-east-1\"\n")}},
	}}
	overlay := TerraformDriftOverlay{Store: NewFactStore(fake)}
	rows, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", hash)
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
	}
	if len(rows) != 1 || rows[0].RepoID != "repo-a" || rows[0].LocatorHash != hash {
		t.Fatalf("rows = %#v, want one repo-a owner for %s", rows, hash)
	}
	if len(fake.queries) != 3 {
		t.Fatalf("queries = %d, want canonical + targets + var-input queries", len(fake.queries))
	}
	if !strings.Contains(fake.queries[2].query, "terragrunt_inputs") {
		t.Fatalf("third query must be the var-input query, got: %s", fake.queries[2].query)
	}
}

// TestDriftStateKeysSkipTfvarsForRegionOnly pins
// loadDriftCanonicalGroupsOnSnapshot(ctx, snapshot, false) on the
// state-key path: bucket and key suffice, so no var-input query is issued
// when only region is dynamic. The fake stages no third response, so any
// extra query fails the test.
func TestDriftStateKeysSkipTfvarsForRegionOnly(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "services/api/terraform.tfstate"}
	fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{driftCanonicalRow(observed, driftRegionBackendContext())}},
		{},
	}}
	overlay := TerraformDriftOverlay{Store: NewFactStore(fake)}
	got, err := overlay.ListTerraformBackendsByStateKeys(context.Background(), []tfstatebackend.BackendStateKey{key})
	if err != nil {
		t.Fatalf("ListTerraformBackendsByStateKeys() error = %v, want nil", err)
	}
	owners := got[key]
	if len(owners) != 1 || owners[0].Row.RepoID != "repo-a" || !owners[0].BucketExact {
		t.Fatalf("owners = %#v, want one exact repo-a owner", got)
	}
	if len(fake.queries) != 2 {
		t.Fatalf("queries = %d, want canonical + targets only (no var-input query)", len(fake.queries))
	}
	for _, q := range fake.queries {
		if strings.Contains(q.query, "terragrunt_inputs") {
			t.Fatalf("state-key path must not issue the var-input query, got: %s", q.query)
		}
	}
}

// TestDriftVarInputRepoDisambiguation pins the repo match in
// enrichDriftGroupsVarInputsOnSnapshot: a var-input row applies to a group
// when the row repo is blank or equals the group repo, and never when both
// are set and disagree.
func TestDriftVarInputRepoDisambiguation(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	hash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://acme-qa-terraform-state/stack-a/terraform.tfstate")
	cases := []struct {
		name   string
		repoID string
		want   int
	}{
		{"matching repo applies", "repo-a", 1},
		{"blank row repo applies", "", 1},
		{"mismatched repo does not apply", "repo-other", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{driftCanonicalRow(observed, driftBucketBackendContext())}},
				{},
				{rows: [][]any{driftVarRow(observed, tc.repoID, "aws_profile = \"acme-qa\"\n")}},
			}}
			overlay := TerraformDriftOverlay{Store: NewFactStore(fake)}
			rows, err := overlay.ListTerraformBackendsByLocator(context.Background(), "s3", hash)
			if err != nil {
				t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
			}
			if len(rows) != tc.want {
				t.Fatalf("rows = %#v, want %d owner(s)", rows, tc.want)
			}
		})
	}
}
