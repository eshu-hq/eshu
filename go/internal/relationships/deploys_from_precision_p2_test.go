// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These tests are the issue #12708 P2 follow-ups: absolute-path same-repo
// drop, structural length >= 4 floor, and Helm values slash requirement.

func TestKustomizeAbsolutePathRefsEmitNoEdges(t *testing.T) {
	t.Parallel()

	refs := []string{"/payments-service", "/overlays/payments-service", "//payments-service"}
	for _, ref := range refs {
		src := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - " + ref + "\n"
		t.Run("raw "+ref, func(t *testing.T) {
			t.Parallel()
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("absolute ref %q produced evidence: %v", ref, evidencePairs(evidence))
			}
		})
		t.Run("structured "+ref, func(t *testing.T) {
			t.Parallel()
			parsed := parseFixtureForTest(t, "kustomization.yaml", src)
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{"relative_path": "kustomization.yaml", "parsed_file_data": parsed},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("absolute ref %q structured produced evidence: %v", ref, evidencePairs(evidence))
			}
		})
	}
}

func TestScopedShortAliasLengthFloorRejects(t *testing.T) {
	t.Parallel()

	t.Run("bare abc", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
helmCharts:
  - name: abc
images:
  - name: abc
`
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("bare abc produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("relative path ../abc/base", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../abc/base
`
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("relative ../abc/base produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("registry ghcr.io/acme/abc", func(t *testing.T) {
		t.Parallel()
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("ghcr.io/acme/abc:1.0"),
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("registry abc produced evidence: %v", evidencePairs(evidence))
		}
	})
}

func TestHelmValuesBareImageRepositoryRequiresSlash(t *testing.T) {
	t.Parallel()

	t.Run("bare emits zero", func(t *testing.T) {
		t.Parallel()
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("marketing-campaigns"),
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("bare image.repository produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("scoped emits edge", func(t *testing.T) {
		t.Parallel()
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("ghcr.io/acme/marketing-campaigns"),
			},
		}}, precisionCatalog()), "HELM_VALUES_REFERENCE->repo-marketing")
	})
}
