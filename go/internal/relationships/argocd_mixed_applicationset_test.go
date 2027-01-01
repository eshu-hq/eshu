// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const mixedAppSetContent = `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/gitops-config.git
        files:
          - path: apps/*/config.yaml
  template:
    spec:
      sources:
        - repoURL: https://github.com/acme/charts-repo.git
          chart: shared
        - repoURL: "{{ .git.repoURL }}"
          ref: values
`

func mixedAppSetEnvelopes(content string, templateSourceRepos string) []facts.Envelope {
	return []facts.Envelope{
		{
			FactKind: "file",
			ScopeID:  "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "appset.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applicationsets": []any{
						map[string]any{
							"name":                   "mixed",
							"generator_source_repos": "https://github.com/acme/gitops-config.git",
							"generator_source_paths": "apps/*/config.yaml",
							"template_source_repos":  templateSourceRepos,
						},
					},
				},
			},
		},
		{
			FactKind: "content",
			ScopeID:  "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "appset.yaml",
				"content":       content,
			},
		},
		{
			FactKind: "content",
			ScopeID:  "repo-config",
			Payload: map[string]any{
				"relative_path": "apps/app/config.yaml",
				"content":       "git:\n  repoURL: https://github.com/acme/app-repo.git\n",
			},
		},
	}
}

var mixedAppSetCatalog = []CatalogEntry{
	{RepoID: "repo-config", Aliases: []string{"gitops-config"}},
	{RepoID: "repo-charts", Aliases: []string{"charts-repo"}},
	{RepoID: "repo-app", Aliases: []string{"app-repo"}},
}

// TestMixedLiteralAndTemplatedApplicationSetKeepsTemplatedEdge proves an
// ApplicationSet carrying a literal template source AND a templated source
// still renders the templated source through the raw path, emitting both the
// literal and templated deploy-source edges with no duplicates.
func TestMixedLiteralAndTemplatedApplicationSetKeepsTemplatedEdge(t *testing.T) {
	t.Parallel()

	evidence := DiscoverEvidence(
		mixedAppSetEnvelopes(mixedAppSetContent, "https://github.com/acme/charts-repo.git"),
		mixedAppSetCatalog,
	)
	if !hasDeploySourceEdge(evidence, "repo-app") {
		t.Fatalf("templated app-repo deploy-source edge lost: %+v", evidence)
	}
	type key struct {
		kind   EvidenceKind
		source string
		target string
	}
	counts := map[key]int{}
	var sawCharts bool
	for _, ev := range evidence {
		counts[key{ev.EvidenceKind, ev.SourceRepoID, ev.TargetRepoID}]++
		if ev.SourceRepoID == "repo-charts" {
			sawCharts = true
		}
	}
	for k, n := range counts {
		if n > 1 {
			t.Errorf("duplicate evidence %v x%d: %+v", k, n, evidence)
		}
	}
	if !sawCharts {
		t.Fatalf("literal charts-repo edge missing: %+v", evidence)
	}
}

// TestPureLiteralApplicationSetStillSuppressesRawFallback proves a
// fully-literal ApplicationSet (no template expression in its content) keeps
// suppressing raw fallback, so raw-only decoys are not emitted.
func TestPureLiteralApplicationSetStillSuppressesRawFallback(t *testing.T) {
	t.Parallel()

	content := "kind: ApplicationSet\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/acme/gitops-config.git\n  template:\n    spec:\n      source:\n        repoURL: https://github.com/acme/charts-repo.git\n        # decoy https://github.com/acme/app-repo.git\n"
	evidence := DiscoverEvidence(
		mixedAppSetEnvelopes(content, "https://github.com/acme/charts-repo.git"),
		mixedAppSetCatalog,
	)
	for _, ev := range evidence {
		if ev.SourceRepoID == "repo-app" {
			t.Fatalf("raw fallback not suppressed for pure-literal ApplicationSet: %+v", ev)
		}
	}
}

// TestUndecodableStructuredBucketDoesNotSuppressRawFallback proves malformed
// non-object slice rows or single-object buckets never mark a file covered and
// drop the sibling content fact's raw YAML evidence.
func TestUndecodableStructuredBucketDoesNotSuppressRawFallback(t *testing.T) {
	t.Parallel()

	rawContent := `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/gitops-config.git
        files:
          - path: apps/*/config.yaml
  template:
    spec:
      sources:
        - repoURL: https://github.com/acme/charts-repo.git
          chart: shared
`
	cases := []struct {
		name   string
		bucket any
	}{
		{name: "non-object slice row", bucket: []any{"not-a-map"}},
		{name: "single object map", bucket: map[string]any{"template_source_repos": "https://github.com/acme/charts-repo.git"}},
		{
			name: "object row failing typed decode",
			bucket: []any{
				map[string]any{
					"name":                   "mixed",
					"generator_source_repos": 7,
					"template_source_repos":  "https://github.com/acme/charts-repo.git",
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envelopes := []facts.Envelope{
				{
					ScopeID:  "repo-gitops",
					FactKind: "file",
					Payload: map[string]any{
						"artifact_type":    "argocd",
						"relative_path":    "appset.yaml",
						"parsed_file_data": map[string]any{"argocd_applicationsets": tc.bucket},
					},
				},
				{
					ScopeID:  "repo-gitops",
					FactKind: "content",
					Payload: map[string]any{
						"artifact_type": "argocd",
						"relative_path": "appset.yaml",
						"content":       rawContent,
					},
				},
			}
			evidence := DiscoverEvidence(envelopes, mixedAppSetCatalog)
			if !hasDeploySourceEdge(evidence, "repo-charts") {
				t.Fatalf("raw charts-repo edge suppressed by undecodable bucket (%s): %+v", tc.name, evidence)
			}
		})
	}
}

// TestGeneratorWithoutTemplateSourceAndNoBracesKeepsRawFallback pins the
// generator-with-empty-template_source_repos guard even when raw content has
// no Go template braces.
func TestGeneratorWithoutTemplateSourceAndNoBracesKeepsRawFallback(t *testing.T) {
	t.Parallel()

	contentNoBraces := `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/gitops-config.git
        files:
          - path: apps/*/config.yaml
  template:
    spec:
      sources:
        - repoURL: https://github.com/acme/charts-repo.git
          chart: shared
`
	evidence := DiscoverEvidence(
		mixedAppSetEnvelopes(contentNoBraces, ""),
		mixedAppSetCatalog,
	)
	if !hasDeploySourceEdge(evidence, "repo-charts") {
		t.Fatalf("charts-repo edge lost when template_source_repos is empty and content has no braces: %+v", evidence)
	}
}
