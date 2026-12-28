// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"
	"time"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// remoteStateKeyFixture drives enrichRemoteStateFromHCLAndStateKeys for one
// redacted data.terraform_remote_state.stack_a read in repo-consumer. The fake
// queryer answers, in order: the consumer commit's HCL terraform_data_sources,
// optional state-snapshot scope contexts (when the read's bucket is not exact),
// the canonical backend scan, and optional backend var-input files (when any
// owner S3 backend still has an unresolved bucket/key).
func runRemoteStateKeyFixture(t *testing.T, dataSources string, backendRows [][]any) tfstatecloud.RemoteStateReadEvidence {
	t.Helper()

	return runRemoteStateKeyFixtureWithContext(t, dataSources, nil, backendRows, nil)
}

func runRemoteStateKeyFixtureWithContext(
	t *testing.T,
	dataSources string,
	scopeContextRows [][]any,
	backendRows [][]any,
	varInputRows [][]any,
) tfstatecloud.RemoteStateReadEvidence {
	t.Helper()

	responses := []queueFakeRows{
		{rows: [][]any{{[]byte(dataSources)}}},
	}
	if !strings.Contains(dataSources, `"bucket_is_literal":true`) {
		responses = append(responses, queueFakeRows{rows: scopeContextRows})
	}
	responses = append(responses, queueFakeRows{rows: backendRows})
	hasUnresolvedOwner := false
	for _, row := range backendRows {
		if len(row) >= 6 {
			if raw, ok := row[5].([]byte); ok && strings.Contains(string(raw), `"bucket_is_literal":false`) {
				hasUnresolvedOwner = true
				break
			}
		}
	}
	if hasUnresolvedOwner {
		responses = append(responses, queueFakeRows{rows: varInputRows})
	}

	db := &fakeExecQueryer{queryResponses: responses}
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
	err := store.enrichRemoteStateFromHCLAndStateKeys(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey},
		resolutions,
		nil,
		&evidence,
	)
	if err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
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
	// fallback loads (empty) live scope context, then sees only a literal
	// bucket that disagrees.
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{[]byte(literal)}}},
		{rows: [][]any{backendRow("repo-owner", "tfstate-b", true)}},
		{rows: nil},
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
	if err := store.enrichRemoteStateFromHCLAndStateKeys(context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey}, resolutions, nil, &evidence); err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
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

func TestHCLRemoteStateIndexedAddressesEnrichedFromHCL(t *testing.T) {
	t.Parallel()

	literal := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
		`"remote_state_config":{"bucket":"tfstate-a","key":"stack-a/terraform.tfstate"},` +
		`"remote_state_locator":{"bucket":"tfstate-a","bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
		`"path":"main.tf","line_number":10}]`

	cases := []struct {
		name         string
		address      string
		wantResolved bool
	}{
		{name: "numeric index", address: "data.terraform_remote_state.stack_a[0]", wantResolved: true},
		{name: "string key prod", address: `data.terraform_remote_state.stack_a["prod"]`, wantResolved: true},
		{name: "string key region", address: `data.terraform_remote_state.stack_a["us-east-1"]`, wantResolved: true},
		{name: "malformed index fails closed", address: `data.terraform_remote_state.stack_a[unterminated`, wantResolved: false},
		{name: "unmatched indexed name fails closed", address: `data.terraform_remote_state.other[0]`, wantResolved: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			responses := []queueFakeRows{{rows: [][]any{{[]byte(literal)}}}}
			if tc.wantResolved {
				responses = append(responses, queueFakeRows{rows: [][]any{backendRow("repo-owner", "tfstate-a", true)}})
			}
			db := &fakeExecQueryer{queryResponses: responses}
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
				Address:      tc.address,
			}}}
			if err := store.enrichRemoteStateFromHCLAndStateKeys(
				context.Background(),
				map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey},
				resolutions,
				nil,
				&evidence,
			); err != nil {
				t.Fatalf("enrichRemoteStateFromHCLAndStateKeys(%q) error = %v", tc.address, err)
			}
			got := evidence.RemoteStateReads[0]
			if tc.wantResolved {
				if got.Ambiguous || got.TargetBackendUID != "tb-repo-owner" {
					t.Fatalf("address %q: read = %#v, want TargetBackendUID=tb-repo-owner", tc.address, got)
				}
			} else {
				if got.TargetBackendUID != "" {
					t.Fatalf("address %q: read = %#v, want empty TargetBackendUID", tc.address, got)
				}
			}
		})
	}
}

func TestHCLRemoteStateIndexedModuleAndResourceEnrichedFromHCL(t *testing.T) {
	t.Parallel()

	literal := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
		`"remote_state_config":{"bucket":"tfstate-a","key":"stack-a/terraform.tfstate"},` +
		`"remote_state_locator":{"bucket":"tfstate-a","bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
		`"path":"modules/app/main.tf","line_number":10}]`

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		// 1. BuildModulePrefixMap query (module.app -> ./modules/app)
		{rows: [][]any{{
			fixtureModuleCallsArray(fixtureModuleCallRow("app", "./modules/app", "main.tf")),
		}}},
		// 2. HCL terraform_data_sources
		{rows: [][]any{{[]byte(literal)}}},
		// 3. Backend resolution for s3://tfstate-a/stack-a/terraform.tfstate
		{rows: [][]any{backendRow("repo-owner", "tfstate-a", true)}},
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
		StateScopeID:  "state-scope-consumer",
		Address:       `module.app[0].data.terraform_remote_state.stack_a["prod"]`,
		ModuleAddress: "module.app[0]",
	}}}
	if err := store.enrichRemoteStateFromHCLAndStateKeys(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer": scopeKey},
		resolutions,
		nil,
		&evidence,
	); err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
	}
	got := evidence.RemoteStateReads[0]
	if got.Ambiguous || got.TargetBackendUID != "tb-repo-owner" {
		t.Fatalf("indexed module read = %#v, want TargetBackendUID=tb-repo-owner", got)
	}
}

func TestHCLRemoteStateInterpolatedBucketDisambiguatesMultiEnvViaTfvarsAndScopeContext(t *testing.T) {
	t.Parallel()

	owners := [][]any{
		backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false),
		backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
	}
	varInputs := [][]any{
		{
			"repository:repo-net-qa",
			"gen-repo-net-qa",
			"repo-net-qa",
			"envs/qa.tfvars",
			"aws_profile = \"acme-qa\"\naccount_id = \"111122223333\"\n",
			[]byte(`[]`),
		},
		{
			"repository:repo-net-prod",
			"gen-repo-net-prod",
			"repo-net-prod",
			"envs/prod/terragrunt.hcl",
			"",
			[]byte(`[{"name":"aws_profile","value":"acme-prod","path":"envs/prod/terragrunt.hcl"},{"name":"aws_account_id","value":"999988887777","path":"envs/prod/terragrunt.hcl"}]`),
		},
	}

	t.Run("QA reader resolves to QA owner", func(t *testing.T) {
		t.Parallel()
		got := runRemoteStateKeyFixtureWithContext(
			t,
			interpolatedBucketDataSource,
			[][]any{{"state-scope-consumer", "s3://acme-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`)}},
			owners,
			varInputs,
		)
		if got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa" {
			t.Fatalf("QA read = %#v, want TargetBackendUID=tb-repo-net-qa", got)
		}
		if got.LocatorHash != expectedLocatorHash("acme-qa-terraform-state", "stack-a/terraform.tfstate") {
			t.Fatalf("QA LocatorHash = %q, want exact s3://acme-qa-terraform-state/stack-a/terraform.tfstate hash", got.LocatorHash)
		}
		if got.ResolutionMode != string(tfstatebackend.StateKeyModeUniqueKeyFallback) {
			t.Fatalf("QA ResolutionMode = %q, want unique_key_fallback", got.ResolutionMode)
		}
	})

	t.Run("prod reader resolves to prod Terragrunt owner", func(t *testing.T) {
		t.Parallel()
		got := runRemoteStateKeyFixtureWithContext(
			t,
			interpolatedBucketDataSource,
			[][]any{{"state-scope-consumer", "s3://acme-prod-terraform-state/app/terraform.tfstate", "prod", []byte(`{}`)}},
			owners,
			varInputs,
		)
		if got.Ambiguous || got.TargetBackendUID != "tb-repo-net-prod" {
			t.Fatalf("prod read = %#v, want TargetBackendUID=tb-repo-net-prod", got)
		}
		if got.LocatorHash != expectedLocatorHash("acme-prod-terraform-state", "stack-a/terraform.tfstate") {
			t.Fatalf("prod LocatorHash = %q, want exact s3://acme-prod-terraform-state/stack-a/terraform.tfstate hash", got.LocatorHash)
		}
	})

	t.Run("staging reader against QA and prod owners fails closed", func(t *testing.T) {
		t.Parallel()
		got := runRemoteStateKeyFixtureWithContext(
			t,
			interpolatedBucketDataSource,
			[][]any{{"state-scope-consumer", "s3://acme-staging-terraform-state/app/terraform.tfstate", "staging", []byte(`{}`)}},
			owners,
			varInputs,
		)
		if !got.Ambiguous || got.TargetBackendUID != "" {
			t.Fatalf("staging read = %#v, want Ambiguous=true and empty TargetBackendUID", got)
		}
	})

	t.Run("genuine ambiguity with two QA owners fails closed", func(t *testing.T) {
		t.Parallel()
		dupQAOwners := [][]any{
			backendRow("repo-net-qa-1", "${var.aws_profile}-terraform-state", false),
			backendRow("repo-net-qa-2", "${var.aws_profile}-terraform-state", false),
		}
		dupQAVars := [][]any{
			{"repository:repo-net-qa-1", "gen-repo-net-qa-1", "repo-net-qa-1", "qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
			{"repository:repo-net-qa-2", "gen-repo-net-qa-2", "repo-net-qa-2", "qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
		}
		got := runRemoteStateKeyFixtureWithContext(
			t,
			interpolatedBucketDataSource,
			[][]any{{"state-scope-consumer", "s3://acme-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`)}},
			dupQAOwners,
			dupQAVars,
		)
		if !got.Ambiguous || got.TargetBackendUID != "" {
			t.Fatalf("duplicate QA read = %#v, want Ambiguous=true and empty TargetBackendUID", got)
		}
	})
}

func TestHCLRemoteStateRecoversReaderCommitViaTfvarsWhenLocatorLookupMissed(t *testing.T) {
	t.Parallel()

	consumerScopeID := "state_snapshot:s3:" + expectedLocatorHash("acme-qa-terraform-state", "app/terraform.tfstate")
	scopeKey, ok := parseStateSnapshotScopeLocator(consumerScopeID)
	if !ok {
		t.Fatalf("parseStateSnapshotScopeLocator(%q) = false", consumerScopeID)
	}

	consumerBackend := []any{
		"repo-app-qa",
		"repository:repo-app-qa",
		"gen-repo-app-qa",
		time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC),
		"/repos/repo-app-qa",
		[]byte(`[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app-qa/backend.tf","line_number":2,"uid":"tb-app-qa"}]`),
	}
	qaNetBackend := backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false)
	prodNetBackend := backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false)
	allBackends := [][]any{consumerBackend, qaNetBackend, prodNetBackend}
	allVarInputs := [][]any{
		{"repository:repo-app-qa", "gen-repo-app-qa", "repo-app-qa", "qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
		{"repository:repo-net-qa", "gen-repo-net-qa", "repo-net-qa", "qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
		{"repository:repo-net-prod", "gen-repo-net-prod", "repo-net-prod", "prod.tfvars", "aws_profile = \"acme-prod\"\n", []byte(`[]`)},
	}

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		// 1. loadStateScopeContexts for unresolved reader state scope
		{rows: [][]any{{consumerScopeID, "s3://acme-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`)}}},
		// 2. ResolveStateKeyOwners (reader's own backend): canonical rows + var inputs
		{rows: allBackends},
		{rows: allVarInputs},
		// 3. loadHCLRemoteStateLocators for recovered repo-app-qa commit
		{rows: [][]any{{[]byte(interpolatedBucketDataSource)}}},
		// 4. applyRemoteStateKeyFallback (target stack-a): canonical rows + var inputs (scope context already cached!)
		{rows: allBackends},
		{rows: allVarInputs},
	}}
	store := CrossStackStore{
		DB:              db,
		DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
		scopeKey: {Err: tfstatebackend.ErrNoConfigRepoOwnsBackend},
	}
	evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: consumerScopeID,
		Address:      `data.terraform_remote_state.stack_a["qa"]`,
	}}}

	if err := store.enrichRemoteStateFromHCLAndStateKeys(
		context.Background(),
		map[string]tfstatebackend.BackendLocatorKey{consumerScopeID: scopeKey},
		resolutions,
		nil,
		&evidence,
	); err != nil {
		t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
	}
	got := evidence.RemoteStateReads[0]
	if got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa" {
		t.Fatalf("read = %#v, want TargetBackendUID=tb-repo-net-qa", got)
	}
}

func TestBackendVarInputsQuerySupportsContentFactsAndSkeletonTfvars(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"fact.fact_kind IN ('file', 'content')",
		"fact.payload->>'content_path'",
		"fact.payload->>'content_body'",
		"fact.fact_kind = 'file'",
	} {
		if !strings.Contains(listBackendVarInputFilesForGenerationsQuery, want) {
			t.Errorf("listBackendVarInputFilesForGenerationsQuery missing %q", want)
		}
	}

	owners := [][]any{
		backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false),
		backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
	}
	varInputs := [][]any{
		{
			"repository:repo-net-qa",
			"gen-repo-net-qa",
			"repo-net-qa",
			"envs/qa.tfvars",
			"REDACTED_secret_literal\naws_profile = \"acme-qa\"\ndb_pass = REDACTED_password_literal\n",
			[]byte(`[]`),
		},
		{
			"repository:repo-net-prod",
			"gen-repo-net-prod",
			"repo-net-prod",
			"envs/prod.tfvars",
			"aws_profile = \"acme-prod\"\n",
			[]byte(`[]`),
		},
	}
	got := runRemoteStateKeyFixtureWithContext(
		t,
		interpolatedBucketDataSource,
		[][]any{{"state-scope-consumer", "s3://acme-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`)}},
		owners,
		varInputs,
	)
	if got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa" {
		t.Fatalf("skeleton tfvars read = %#v, want TargetBackendUID=tb-repo-net-qa", got)
	}
}

func TestHCLRemoteStateLiveSnapshotScopeContextOverridesHCLPathHeuristic(t *testing.T) {
	t.Parallel()

	sharedModuleDataSource := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
		`"remote_state_config":{"key":"stack-a/terraform.tfstate"},` +
		`"remote_state_locator":{"bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
		`"path":"modules/shared/data.tf","line_number":10}]`

	owners := [][]any{
		backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false),
		backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
	}
	varInputs := [][]any{
		{"repository:repo-net-qa", "gen-repo-net-qa", "repo-net-qa", "envs/qa.tfvars", "aws_profile = \"acme-qa\"\n", []byte(`[]`)},
		{"repository:repo-net-prod", "gen-repo-net-prod", "repo-net-prod", "envs/prod.tfvars", "aws_profile = \"acme-prod\"\n", []byte(`[]`)},
	}

	got := runRemoteStateKeyFixtureWithContext(
		t,
		sharedModuleDataSource,
		[][]any{{"state-scope-consumer", "s3://app-qa-terraform-state/app/terraform.tfstate", "qa", []byte(`{}`)}},
		owners,
		varInputs,
	)
	if got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa" {
		t.Fatalf("modules/shared/data.tf in QA snapshot = %#v, want TargetBackendUID=tb-repo-net-qa", got)
	}
}

// TestRemoteStateKeyFallbackSkipsScopeContextForBlankScope pins that a
// fallback read with no state scope loads no scope context: the only staged
// query response is the canonical backend scan, so any scope-context query
// would consume it and fail.
func TestRemoteStateKeyFallbackSkipsScopeContextForBlankScope(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{backendRow("repo-owner", "tfstate-a", true)}},
	}}
	store := CrossStackStore{
		DB:              db,
		BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
	}
	reads := []tfstatecloud.RemoteStateReadEvidence{{
		StateScopeID: "",
		Address:      "data.terraform_remote_state.stack_a",
	}}
	requests := map[int]tfstatebackend.StateKeyRequest{
		0: {
			Key:            tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
			Bucket:         "tfstate-a",
			BucketExact:    true,
			ConsumerRepoID: "repo-consumer",
		},
	}
	if err := store.applyRemoteStateKeyFallback(context.Background(), requests, map[string]stateSnapshotScopeContext{}, reads); err != nil {
		t.Fatalf("applyRemoteStateKeyFallback() error = %v", err)
	}
	if reads[0].Ambiguous || reads[0].TargetBackendUID != "tb-repo-owner" {
		t.Fatalf("blank-scope read = %#v, want TargetBackendUID=tb-repo-owner", reads[0])
	}
}

// TestExactBucketFallbackPreservesTargetBucketOverConsumerContext pins that
// when a remote-state read carries an exact literal target bucket (either from
// unredacted live Terraform state or literal HCL), applyRemoteStateKeyFallback
// never overwrites its target-bucket context with the consumer's own
// state_snapshot scope context (preventing cross-environment false links from
// a QA consumer reading a prod bucket).
func TestExactBucketFallbackPreservesTargetBucketOverConsumerContext(t *testing.T) {
	t.Parallel()

	t.Run("unredacted_qa_consumer_reading_prod_bucket", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			owners [][]any
		}{
			{
				name: "competing_qa_and_prod_owners",
				owners: [][]any{
					backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false),
					backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
				},
			},
			{
				name: "sole_prod_owner",
				owners: [][]any{
					backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db := &fakeExecQueryer{queryResponses: []queueFakeRows{
					// State-key fallback canonical scan + (empty) var inputs.
					// Notably no loadStateScopeContexts query is issued because
					// BucketExact is true.
					{rows: tc.owners},
					{rows: nil},
				}}
				store := CrossStackStore{
					DB:              db,
					BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
				}
				reads := []tfstatecloud.RemoteStateReadEvidence{{
					StateScopeID: "state-scope-consumer-qa",
					Address:      "data.terraform_remote_state.stack_a",
				}}
				reqs := map[int]tfstatebackend.StateKeyRequest{
					0: {
						Key:            tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
						Bucket:         "acme-prod-terraform-state",
						BucketExact:    true,
						ConsumerRepoID: "repo-consumer-qa",
					},
				}
				// Even with a cached QA consumer snapshot context, the exact
				// target bucket ("acme-prod-terraform-state") must win.
				cached := map[string]stateSnapshotScopeContext{
					"state-scope-consumer-qa": {
						bucket:      "acme-qa-terraform-state",
						environment: "qa",
					},
				}
				if err := store.applyRemoteStateKeyFallback(context.Background(), reqs, cached, reads); err != nil {
					t.Fatalf("applyRemoteStateKeyFallback() error = %v", err)
				}
				if got := reads[0]; got.Ambiguous || got.TargetBackendUID != "tb-repo-net-prod" {
					t.Fatalf("exact-bucket unredacted read = %#v, want tb-repo-net-prod", got)
				}
				if len(db.queries) != 2 {
					t.Fatalf("expected 2 DB queries (canonical + var inputs, no scope-context load), got %d", len(db.queries))
				}
			})
		}
	})

	t.Run("literal_hcl_prod_bucket_not_overridden_by_qa_consumer_snapshot", func(t *testing.T) {
		t.Parallel()
		exactProdHCL := `[{"name":"terraform_remote_state.stack_a","data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",` +
			`"remote_state_config":{"bucket":"acme-prod-terraform-state","key":"stack-a/terraform.tfstate"},` +
			`"remote_state_locator":{"bucket":"acme-prod-terraform-state","bucket_is_literal":true,"key":"stack-a/terraform.tfstate","key_is_literal":true},` +
			`"path":"envs/qa/main.tf","line_number":10}]`
		owners := [][]any{
			backendRow("repo-net-qa", "${var.aws_profile}-terraform-state", false),
			backendRow("repo-net-prod", "${var.aws_profile}-terraform-state", false),
		}
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{
			// 1. HCL terraform_data_sources for the consumer commit.
			{rows: [][]any{{[]byte(exactProdHCL)}}},
			// 2. Exact-locator canonical scan (owners have unresolved buckets).
			{rows: owners},
			{rows: nil},
			// 3. State-key fallback canonical scan + (empty) var inputs (no
			// scope-context query issued for BucketExact).
			{rows: owners},
			{rows: nil},
		}}
		store := CrossStackStore{
			DB:              db,
			DriftLoader:     PostgresDriftEvidenceLoader{DB: db},
			BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
		}
		scopeKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: "consumer-hash"}
		resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{
			scopeKey: {Anchor: tfstatebackend.CommitAnchor{RepoID: "repo-consumer-qa", ScopeID: "repository:repo-consumer-qa", CommitID: "gen-consumer"}},
		}
		evidence := tfstatecloud.CrossStackEvidence{RemoteStateReads: []tfstatecloud.RemoteStateReadEvidence{{
			StateScopeID: "state-scope-consumer-qa",
			Address:      "data.terraform_remote_state.stack_a",
		}}}
		if err := store.enrichRemoteStateFromHCLAndStateKeys(context.Background(),
			map[string]tfstatebackend.BackendLocatorKey{"state-scope-consumer-qa": scopeKey}, resolutions, nil, &evidence); err != nil {
			t.Fatalf("enrichRemoteStateFromHCLAndStateKeys() error = %v", err)
		}
		if got := evidence.RemoteStateReads[0]; got.Ambiguous || got.TargetBackendUID != "tb-repo-net-prod" {
			t.Fatalf("literal-prod HCL read = %#v, want tb-repo-net-prod", got)
		}
	})

	t.Run("partial_scope_context_does_not_overwrite_prepopulated_reader_bucket_or_account", func(t *testing.T) {
		t.Parallel()
		t.Run("preserves_reader_bucket_when_scope_bucket_empty", func(t *testing.T) {
			t.Parallel()
			owners := [][]any{
				backendRow("repo-net-qa-blue", "acme-qa-blue-terraform-state", true),
				backendRow("repo-net-qa-green", "acme-qa-green-terraform-state", true),
			}
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: owners}}}
			store := CrossStackStore{
				DB:              db,
				BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
			}
			reads := []tfstatecloud.RemoteStateReadEvidence{{
				StateScopeID: "state-scope-qa-blue",
				Address:      "data.terraform_remote_state.stack_a",
			}}
			reqs := map[int]tfstatebackend.StateKeyRequest{
				0: {
					Key:            tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					BucketExact:    false,
					ConsumerRepoID: "repo-consumer-qa",
					ReaderBucket:   "acme-qa-blue-terraform-state",
				},
			}
			cached := map[string]stateSnapshotScopeContext{
				"state-scope-qa-blue": {bucket: "", account: "", environment: "qa"},
			}
			if err := store.applyRemoteStateKeyFallback(context.Background(), reqs, cached, reads); err != nil {
				t.Fatalf("applyRemoteStateKeyFallback() error = %v", err)
			}
			if got := reads[0]; got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa-blue" {
				t.Fatalf("read with pre-populated ReaderBucket = %#v, want tb-repo-net-qa-blue", got)
			}
		})
		t.Run("preserves_reader_account_when_scope_account_empty", func(t *testing.T) {
			t.Parallel()
			owners := [][]any{
				backendRow("repo-net-qa-a", "111122223333-qa-terraform-state", true),
				backendRow("repo-net-qa-b", "222233334444-qa-terraform-state", true),
			}
			db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: owners}}}
			store := CrossStackStore{
				DB:              db,
				BackendResolver: tfstatebackend.NewResolver(PostgresTerraformBackendQuery{DB: db}),
			}
			reads := []tfstatecloud.RemoteStateReadEvidence{{
				StateScopeID: "state-scope-qa-a",
				Address:      "data.terraform_remote_state.stack_a",
			}}
			reqs := map[int]tfstatebackend.StateKeyRequest{
				0: {
					Key:               tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"},
					BucketExact:       false,
					ConsumerRepoID:    "repo-consumer-qa",
					ReaderAccount:     "111122223333",
					ReaderEnvironment: "qa",
				},
			}
			cached := map[string]stateSnapshotScopeContext{
				"state-scope-qa-a": {bucket: "acme-qa-terraform-state", account: "", environment: "qa"},
			}
			if err := store.applyRemoteStateKeyFallback(context.Background(), reqs, cached, reads); err != nil {
				t.Fatalf("applyRemoteStateKeyFallback() error = %v", err)
			}
			if got := reads[0]; got.Ambiguous || got.TargetBackendUID != "tb-repo-net-qa-a" {
				t.Fatalf("read with pre-populated ReaderAccount = %#v, want tb-repo-net-qa-a", got)
			}
		})
	})
}
