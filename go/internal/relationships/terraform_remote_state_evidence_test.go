// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

const stackAKey = "stack-a/terraform.tfstate"

var stackAStateKey = tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: stackAKey}

func remoteStateDataSources(dataType string, locator map[string]any) []any {
	return []any{map[string]any{
		"name": dataType + ".stack_a", "data_type": dataType, "data_name": "stack_a",
		"backend": "s3", "path": "data.tf", "line_number": float64(1),
		"remote_state_locator": locator,
	}}
}

func literalLocator(bucket, key string) map[string]any {
	return map[string]any{"bucket": bucket, "bucket_is_literal": true, "key": key, "key_is_literal": true}
}

func interpolatedLocator(key string) map[string]any {
	return map[string]any{
		"bucket": "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
		"key": key, "key_is_literal": true,
	}
}

func stateKeyOwner(repoID, bucket string, exact bool) tfstatebackend.StateKeyOwner {
	return tfstatebackend.StateKeyOwner{
		Row:      tfstatebackend.TerraformBackendRow{RepoID: repoID, ScopeID: "scope-" + repoID, CommitID: "gen-" + repoID, BackendKind: "s3"},
		StateKey: stackAKey, Bucket: bucket, BucketExact: exact,
	}
}

func readerIndex(t *testing.T, locator map[string]any, owners ...tfstatebackend.StateKeyOwner) TerraformRemoteStateIndex {
	t.Helper()
	reads := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", locator))
	return TerraformRemoteStateIndex{
		Reads:  reads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: owners},
	}
}

func TestExtractTerraformRemoteStateReads(t *testing.T) {
	t.Parallel()

	reads := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(reads) != 1 {
		t.Fatalf("reads = %#v, want one", reads)
	}
	want := TerraformRemoteStateRead{
		ReaderRepoID: "repo-reader", FilePath: "data.tf", DataName: "stack_a",
		Request: tfstatebackend.StateKeyRequest{Key: stackAStateKey, ConsumerRepoID: "repo-reader"},
	}
	if reads[0] != want {
		t.Fatalf("read = %#v, want %#v", reads[0], want)
	}
	exact := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", literalLocator("tfstate-prod", stackAKey)))
	if len(exact) != 1 || !exact[0].Request.BucketExact || exact[0].Request.Bucket != "tfstate-prod" {
		t.Fatalf("literal-bucket read = %#v, want an exact tfstate-prod bucket", exact)
	}

	observed := ExtractTerraformRemoteStateReads("repo-reader", "git:rdr", "rdr-1", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(observed) != 1 || observed[0].ReaderScopeID != "git:rdr" || observed[0].ReaderGenerationID != "rdr-1" {
		t.Fatalf("observed reads = %#v, want one read carrying partition (git:rdr, rdr-1)", observed)
	}

	skipped := map[string][]any{
		"non remote-state data source": remoteStateDataSources("aws_s3_object", interpolatedLocator(stackAKey)),
		"interpolated reader key": remoteStateDataSources("terraform_remote_state", map[string]any{
			"bucket": "tfstate-prod", "bucket_is_literal": true, "key": "${var.stack}/terraform.tfstate", "key_is_literal": false,
		}),
		"non-s3 backend": {map[string]any{
			"data_type": "terraform_remote_state", "data_name": "x", "backend": "gcs",
			"remote_state_locator": literalLocator("b", stackAKey),
		}},
	}
	for name, rows := range skipped {
		if got := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", rows); len(got) != 0 {
			t.Fatalf("%s: reads = %#v, want none", name, got)
		}
	}
	if got := ExtractTerraformRemoteStateReads("", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey))); len(got) != 0 {
		t.Fatalf("blank reader repo: reads = %#v, want none", got)
	}
}

func TestResolveTerraformRemoteStateEvidenceModes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		owner    tfstatebackend.StateKeyOwner
		locator  map[string]any
		wantMode string
	}{
		{"literal bucket and key", stateKeyOwner("repo-owner", "tfstate-prod", true), literalLocator("tfstate-prod", stackAKey), "exact_locator"},
		{"interpolated reader bucket", stateKeyOwner("repo-owner", "tfstate-prod", true), interpolatedLocator(stackAKey), "unique_key_fallback"},
		{"unresolved owner bucket", stateKeyOwner("repo-owner", "", false), literalLocator("tfstate-prod", stackAKey), "unique_key_fallback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveTerraformRemoteStateEvidence(readerIndex(t, tc.locator, tc.owner), nil)
			if len(got.Evidence) != 1 {
				t.Fatalf("evidence = %#v, want one", got.Evidence)
			}
			fact := got.Evidence[0]
			if fact.EvidenceKind != EvidenceKindTerraformRemoteState || fact.RelationshipType != RelReadsConfigFrom {
				t.Fatalf("kind/type = %q/%q", fact.EvidenceKind, fact.RelationshipType)
			}
			if fact.SourceRepoID != "repo-reader" || fact.TargetRepoID != "repo-owner" {
				t.Fatalf("edge = %s -> %s, want repo-reader -> repo-owner", fact.SourceRepoID, fact.TargetRepoID)
			}
			if fact.Confidence != DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformRemoteState) {
				t.Fatalf("Confidence = %v, want the registry prior", fact.Confidence)
			}
			wantDetails := map[string]any{
				"path": "data.tf", "matched_value": stackAKey, "backend_kind": "s3", "state_key": stackAKey,
				"data_source_name": "stack_a", "resolution_mode": tc.wantMode, "extractor": "terraform",
			}
			for key, want := range wantDetails {
				if fact.Details[key] != want {
					t.Fatalf("Details[%q] = %#v, want %#v", key, fact.Details[key], want)
				}
			}
			if got.Forward.Linked != 1 || got.Reverse != (TerraformRemoteStateResolutionStats{}) {
				t.Fatalf("stats forward=%+v reverse=%+v, want forward Linked=1", got.Forward, got.Reverse)
			}
		})
	}
}

func TestResolveTerraformRemoteStateEvidenceFailsClosed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		locator   map[string]any
		owners    []tfstatebackend.StateKeyOwner
		wantStats TerraformRemoteStateResolutionStats
	}{
		{"no owner", interpolatedLocator(stackAKey), nil, TerraformRemoteStateResolutionStats{Unresolved: 1}},
		{
			"literal buckets disagree", literalLocator("tfstate-b", stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-owner", "tfstate-a", true)},
			TerraformRemoteStateResolutionStats{Unresolved: 1},
		},
		{
			"self-owned key", interpolatedLocator(stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-reader", "tfstate-prod", true)},
			TerraformRemoteStateResolutionStats{Unresolved: 1},
		},
		{
			"two non-self owners", interpolatedLocator(stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-owner", "", false), stateKeyOwner("repo-other", "tfstate-prod", true)},
			TerraformRemoteStateResolutionStats{Ambiguous: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveTerraformRemoteStateEvidence(readerIndex(t, tc.locator, tc.owners...), nil)
			if len(got.Evidence) != 0 {
				t.Fatalf("evidence = %#v, want none", got.Evidence)
			}
			if got.Forward != tc.wantStats {
				t.Fatalf("forward stats = %+v, want %+v", got.Forward, tc.wantStats)
			}
		})
	}
}

func TestResolveTerraformRemoteStateEvidenceScope(t *testing.T) {
	t.Parallel()

	index := readerIndex(t, interpolatedLocator(stackAKey), stateKeyOwner("repo-owner", "tfstate-prod", true))

	forward := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-reader": {}})
	if len(forward.Evidence) != 1 || forward.Forward.Linked != 1 || forward.Reverse.Linked != 0 {
		t.Fatalf("reader-scoped = %+v, want one forward link", forward)
	}

	reverse := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-owner": {}})
	if len(reverse.Evidence) != 1 || reverse.Reverse.Linked != 1 || reverse.Forward.Linked != 0 {
		t.Fatalf("owner-scoped = %+v, want one reverse link", reverse)
	}
	if reverse.Evidence[0].SourceRepoID != "repo-reader" {
		t.Fatalf("reverse evidence source = %q, want the reader", reverse.Evidence[0].SourceRepoID)
	}

	if unrelated := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-other": {}}); len(unrelated.Evidence) != 0 {
		t.Fatalf("unrelated-scoped evidence = %#v, want none", unrelated.Evidence)
	}
}

// TestDiscoverEvidenceEmitsNoStaticRemoteState pins the #12701 arbiter
// ruling: static discovery never emits remote-state evidence, because it sees
// a partial owner set and evaluates no variables. Only the canonical
// post-activation step does.
func TestDiscoverEvidenceEmitsNoStaticRemoteState(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{ScopeID: "repo-owner", FactKind: "file", Payload: map[string]any{
			"repo_id": "repo-owner", "relative_path": "backend.tf",
			"parsed_file_data": map[string]any{"terraform_backends": []any{map[string]any{
				"backend_kind": "s3", "bucket": "tfstate-prod", "bucket_is_literal": true,
				"key": stackAKey, "key_is_literal": true,
			}}},
		}},
		{ScopeID: "repo-reader", FactKind: "file", Payload: map[string]any{
			"repo_id": "repo-reader", "relative_path": "data.tf",
			"parsed_file_data": map[string]any{
				"terraform_data_sources": remoteStateDataSources("terraform_remote_state", literalLocator("tfstate-prod", stackAKey)),
			},
		}},
	}
	catalog := []CatalogEntry{{RepoID: "repo-owner", Aliases: []string{"repo-owner"}}, {RepoID: "repo-reader", Aliases: []string{"repo-reader"}}}
	for _, fact := range DiscoverEvidence(envelopes, catalog) {
		if fact.EvidenceKind == EvidenceKindTerraformRemoteState {
			t.Fatalf("static discovery emitted %#v, want no TERRAFORM_REMOTE_STATE evidence", fact)
		}
	}
}

func TestResolveTerraformRemoteStateEvidenceDisambiguatesByEnvironmentAndFailsClosed(t *testing.T) {
	t.Parallel()

	qaOwner := stateKeyOwner("repo-net-qa", "acme-qa-terraform-state", true)
	qaOwner.Environment = "qa"
	prodOwner := stateKeyOwner("repo-net-prod", "acme-prod-terraform-state", true)
	prodOwner.Environment = "prod"

	qaReads := ExtractTerraformRemoteStateReads("repo-app-qa", "git:qa", "gen-qa", "envs/qa/data.tf",
		remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(qaReads) != 1 || qaReads[0].Request.ReaderEnvironment != "qa" {
		t.Fatalf("qaReads = %#v, want ReaderEnvironment=qa", qaReads)
	}
	qaRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  qaReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, prodOwner}},
	}, nil)
	if len(qaRes.Evidence) != 1 || qaRes.Evidence[0].TargetRepoID != "repo-net-qa" {
		t.Fatalf("qa resolution = %+v, want link to repo-net-qa", qaRes)
	}

	// Negative: staging reader against qa + prod owners must fail closed as ambiguous.
	stagingReads := ExtractTerraformRemoteStateReads("repo-app-staging", "git:stg", "gen-stg", "envs/staging/data.tf",
		remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	stagingRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  stagingReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, prodOwner}},
	}, nil)
	if len(stagingRes.Evidence) != 0 || stagingRes.Forward.Ambiguous != 1 {
		t.Fatalf("staging resolution = %+v, want 0 evidence and Ambiguous=1", stagingRes)
	}

	// Negative: two qa owners remain genuinely ambiguous and fail closed.
	qaOwnerDup := stateKeyOwner("repo-net-qa-2", "acme-qa-terraform-state", true)
	qaOwnerDup.Environment = "qa"
	ambigRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  qaReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, qaOwnerDup}},
	}, nil)
	if len(ambigRes.Evidence) != 0 || ambigRes.Forward.Ambiguous != 1 {
		t.Fatalf("duplicate qa resolution = %+v, want 0 evidence and Ambiguous=1", ambigRes)
	}
}
