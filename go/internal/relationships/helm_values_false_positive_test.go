// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestHelmValuesGenericScalarsEmitNoEvidence is the issue #12640 regression
// test: a Helm values file containing only generic scalar values (mode:
// install, output: report, storage: s3) must not produce HELM_VALUES_REFERENCE
// evidence even when the catalog contains repositories literally named
// "install", "report", and "s3". The raw YAML scalar scanner matched every
// `key: value` scalar against the catalog, so generic words became bogus
// DEPLOYS_FROM edges. Values evidence must come exclusively from the
// structured helm_values.image_repositories bucket.
func TestHelmValuesGenericScalarsEmitNoEvidence(t *testing.T) {
	t.Parallel()

	content := "mode: install\noutput: report\nstorage: s3\n"
	catalog := []CatalogEntry{
		{RepoID: "repo-install", Aliases: []string{"install"}},
		{RepoID: "repo-report", Aliases: []string{"report"}},
		{RepoID: "repo-s3", Aliases: []string{"s3"}},
	}

	for _, filePath := range []string{
		"charts/app/values.yaml",
		"charts/app/values.yml",
		"charts/app/values.prod.yaml",
		"charts/app/values-prod.yaml",
	} {
		t.Run(filePath, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				{
					ScopeID: "repo-deploy",
					Payload: map[string]any{
						"relative_path": filePath,
						"content":       content,
					},
				},
			}

			evidence := DiscoverEvidence(envelopes, catalog)
			for _, item := range evidence {
				if item.EvidenceKind == EvidenceKindHelmValues {
					t.Fatalf("generic scalars in %q produced bogus %q evidence: %+v", filePath, EvidenceKindHelmValues, item)
				}
			}
			if len(evidence) != 0 {
				t.Fatalf("generic scalars in %q produced %d evidence facts, want 0: %+v", filePath, len(evidence), evidence)
			}
		})
	}
}

// TestHelmValuesWithoutParsedDataEmitsNoEvidence pins the accuracy-over-recall
// rule from issue #12640: a values file whose raw content names a real catalog
// repo emits NO evidence when parsed structured data is absent. Only the
// structured helm_values.image_repositories bucket may produce
// HELM_VALUES_REFERENCE evidence.
func TestHelmValuesWithoutParsedDataEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"relative_path": "charts/app/values.yaml",
				"content":       "image:\n  repository: payments-service\n",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	for _, item := range evidence {
		if item.EvidenceKind == EvidenceKindHelmValues {
			t.Fatalf("raw values content without parsed data produced %q evidence: %+v", EvidenceKindHelmValues, item)
		}
	}
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0: %+v", len(evidence), evidence)
	}
}

// TestHelmValuesStructuredImageRepositoryEmitsSingleEdge is the positive proof
// for issue #12640: a values file with structured
// parsed_file_data.helm_values[].image_repositories pointing at a real catalog
// repo still emits exactly one HELM_VALUES_REFERENCE -> DEPLOYS_FROM edge.
func TestHelmValuesStructuredImageRepositoryEmitsSingleEdge(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name":               "values",
							"image_repositories": "ghcr.io/example/payments-service:1.2.3",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len(evidence) = %d, want 1: %+v", len(evidence), evidence)
	}
	item := evidence[0]
	if item.EvidenceKind != EvidenceKindHelmValues {
		t.Fatalf("EvidenceKind = %q, want %q", item.EvidenceKind, EvidenceKindHelmValues)
	}
	if item.RelationshipType != RelDeploysFrom {
		t.Fatalf("RelationshipType = %q, want %q", item.RelationshipType, RelDeploysFrom)
	}
	if item.TargetRepoID != "repo-payments" {
		t.Fatalf("TargetRepoID = %q, want %q", item.TargetRepoID, "repo-payments")
	}
	if item.SourceRepoID != "repo-deploy" {
		t.Fatalf("SourceRepoID = %q, want %q", item.SourceRepoID, "repo-deploy")
	}
}

// TestHelmValuesStructuredUnmatchedImageRepositoryEmitsNoEvidence covers the
// unresolvable-reference case: structured image repositories that match no
// catalog entry must emit nothing rather than a best-effort edge.
func TestHelmValuesStructuredUnmatchedImageRepositoryEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name":               "values",
							"image_repositories": "ghcr.io/example/unrelated-service:1.2.3",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0: %+v", len(evidence), evidence)
	}
}

// TestHelmValuesStructuredEmptyImageRepositoriesEmitsNoEvidence covers the
// degenerate structured row: a helm_values bucket with no image_repositories
// must emit nothing.
func TestHelmValuesStructuredEmptyImageRepositoriesEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name": "values",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0: %+v", len(evidence), evidence)
	}
}

// TestHelmValuesStructuredAmbiguousImageRepositoryIsBounded verifies that when
// a structured image_repositories string references multiple distinct catalog
// repos in a single file, each matching repo produces deterministic
// HELM_VALUES_REFERENCE evidence without pulling in unrelated generic scalars.
func TestHelmValuesStructuredAmbiguousImageRepositoryIsBounded(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"content":       "mode: install\nstorage: s3\n",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name":               "values",
							"image_repositories": "ghcr.io/org/payments-service,ghcr.io/org/billing-service",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-billing", Aliases: []string{"billing-service"}},
		{RepoID: "repo-install", Aliases: []string{"install"}},
		{RepoID: "repo-s3", Aliases: []string{"s3"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len(evidence) = %d, want 2: %+v", len(evidence), evidence)
	}
	targets := map[string]bool{}
	for _, ev := range evidence {
		if ev.EvidenceKind != EvidenceKindHelmValues {
			t.Errorf("EvidenceKind = %q, want %q", ev.EvidenceKind, EvidenceKindHelmValues)
		}
		targets[ev.TargetRepoID] = true
	}
	if !targets["repo-payments"] || !targets["repo-billing"] {
		t.Fatalf("targets = %+v, want repo-payments and repo-billing only", targets)
	}
	if targets["repo-install"] || targets["repo-s3"] {
		t.Fatalf("bogus scalar targets leaked into evidence: %+v", targets)
	}
}
