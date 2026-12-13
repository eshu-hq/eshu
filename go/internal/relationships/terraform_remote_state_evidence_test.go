// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func remoteStateBackendEnvelope(repoID, bucket string, bucketLiteral bool, key string) facts.Envelope {
	return facts.Envelope{
		ScopeID:  repoID,
		FactKind: "file",
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": "backend.tf",
			"parsed_file_data": map[string]any{
				"terraform_backends": []any{map[string]any{
					"backend_kind": "s3", "path": "backend.tf", "line_number": float64(2),
					"bucket": bucket, "bucket_is_literal": bucketLiteral,
					"key": key, "key_is_literal": true,
				}},
			},
		},
	}
}

func remoteStateReaderEnvelope(repoID string, dataType string, locator map[string]any) facts.Envelope {
	return facts.Envelope{
		ScopeID:  repoID,
		FactKind: "file",
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": "data.tf",
			"parsed_file_data": map[string]any{
				"terraform_data_sources": []any{map[string]any{
					"name": dataType + ".stack_a", "data_type": dataType, "data_name": "stack_a",
					"backend": "s3", "path": "data.tf", "line_number": float64(1),
					"remote_state_locator": locator,
				}},
			},
		},
	}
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

const stackAKey = "stack-a/terraform.tfstate"

var remoteStateCatalog = []CatalogEntry{
	{RepoID: "repo-owner", Aliases: []string{"repo-owner"}},
	{RepoID: "repo-reader", Aliases: []string{"repo-reader"}},
	{RepoID: "repo-other", Aliases: []string{"repo-other"}},
}

func remoteStateEvidence(t *testing.T, envelopes []facts.Envelope) ([]EvidenceFact, TerraformRemoteStateResolutionStats) {
	t.Helper()
	all, stats := DiscoverEvidenceWithStats(envelopes, remoteStateCatalog)
	var out []EvidenceFact
	for _, fact := range all {
		if fact.EvidenceKind == EvidenceKindTerraformRemoteState {
			out = append(out, fact)
		}
	}
	return out, stats.TerraformRemoteStateResolution
}

func TestTerraformRemoteStateEvidenceResolvesOwner(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		ownerBucket  string
		ownerLiteral bool
		locator      map[string]any
		wantMode     string
	}{
		{"literal bucket and key", "tfstate-prod", true, literalLocator("tfstate-prod", stackAKey), "exact_locator"},
		{"interpolated reader bucket, literal owner bucket", "tfstate-prod", true, interpolatedLocator(stackAKey), "unique_key_fallback"},
		{"both buckets interpolated", "${var.aws_profile}-terraform-state", false, interpolatedLocator(stackAKey), "unique_key_fallback"},
		{"literal reader bucket, interpolated owner bucket", "${var.env}-tfstate", false, literalLocator("tfstate-prod", stackAKey), "unique_key_fallback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, stats := remoteStateEvidence(t, []facts.Envelope{
				remoteStateBackendEnvelope("repo-owner", tc.ownerBucket, tc.ownerLiteral, stackAKey),
				remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", tc.locator),
			})
			if len(got) != 1 {
				t.Fatalf("evidence = %#v, want exactly one TERRAFORM_REMOTE_STATE fact", got)
			}
			fact := got[0]
			if fact.SourceRepoID != "repo-reader" || fact.TargetRepoID != "repo-owner" {
				t.Fatalf("edge = %s -> %s, want repo-reader -> repo-owner", fact.SourceRepoID, fact.TargetRepoID)
			}
			if fact.RelationshipType != RelReadsConfigFrom {
				t.Fatalf("RelationshipType = %q, want %q", fact.RelationshipType, RelReadsConfigFrom)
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
			if stats.Linked != 1 {
				t.Fatalf("stats = %+v, want Linked=1", stats)
			}
		})
	}
}

func TestTerraformRemoteStateEvidenceNegatives(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{"unknown state key", []facts.Envelope{
			remoteStateBackendEnvelope("repo-owner", "tfstate-prod", true, stackAKey),
			remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", interpolatedLocator("stack-z/terraform.tfstate")),
		}},
		{"literal buckets disagree", []facts.Envelope{
			remoteStateBackendEnvelope("repo-owner", "tfstate-a", true, stackAKey),
			remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", literalLocator("tfstate-b", stackAKey)),
		}},
		{"self-referencing stack", []facts.Envelope{
			remoteStateBackendEnvelope("repo-reader", "tfstate-prod", true, stackAKey),
			remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", interpolatedLocator(stackAKey)),
		}},
		{"non remote-state data source", []facts.Envelope{
			remoteStateBackendEnvelope("repo-owner", "tfstate-prod", true, stackAKey),
			remoteStateReaderEnvelope("repo-reader", "aws_s3_object", interpolatedLocator(stackAKey)),
		}},
		{"interpolated reader key", []facts.Envelope{
			remoteStateBackendEnvelope("repo-owner", "tfstate-prod", true, stackAKey),
			remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", map[string]any{
				"bucket": "tfstate-prod", "bucket_is_literal": true, "key": "${var.stack}/terraform.tfstate", "key_is_literal": false,
			}),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := remoteStateEvidence(t, tc.envelopes); len(got) != 0 {
				t.Fatalf("evidence = %#v, want none", got)
			}
		})
	}
}

func TestTerraformRemoteStateEvidenceAmbiguousOwnersFailClosed(t *testing.T) {
	t.Parallel()

	got, stats := remoteStateEvidence(t, []facts.Envelope{
		remoteStateBackendEnvelope("repo-owner", "${var.env}-tfstate", false, stackAKey),
		remoteStateBackendEnvelope("repo-other", "tfstate-prod", true, stackAKey),
		remoteStateReaderEnvelope("repo-reader", "terraform_remote_state", interpolatedLocator(stackAKey)),
	})
	if len(got) != 0 {
		t.Fatalf("evidence = %#v, want none for two non-self key owners", got)
	}
	if stats.Ambiguous != 1 || stats.Linked != 0 {
		t.Fatalf("stats = %+v, want Ambiguous=1 Linked=0", stats)
	}
}
