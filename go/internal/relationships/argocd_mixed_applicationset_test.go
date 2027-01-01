// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"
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
							"template_sources":       mixedAppSetTemplateSources(content, templateSourceRepos),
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
				"parsed_file_data": map[string]any{
					"config_params": map[string]any{"git.repoURL": "https://github.com/acme/app-repo.git"},
				},
			},
		},
	}
}

func mixedAppSetTemplateSources(content, templateSourceRepos string) []any {
	var sources []any
	if templateSourceRepos != "" {
		sources = append(sources, map[string]any{"repo_url": templateSourceRepos})
	} else if strings.Contains(content, "https://github.com/acme/charts-repo.git") {
		sources = append(sources, map[string]any{"repo_url": "https://github.com/acme/charts-repo.git"})
	}
	if strings.Contains(content, "{{") {
		sources = append(sources, map[string]any{"repo_url": "{{ .git.repoURL }}"})
	}
	return sources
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

	evidence := discoverEvidence(t,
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
	evidence := discoverEvidence(t,
		mixedAppSetEnvelopes(content, "https://github.com/acme/charts-repo.git"),
		mixedAppSetCatalog,
	)
	for _, ev := range evidence {
		if ev.SourceRepoID == "repo-app" {
			t.Fatalf("raw fallback not suppressed for pure-literal ApplicationSet: %+v", ev)
		}
	}
}

// TestUndecodableStructuredBucketEmitsNoEvidence proves malformed
// ApplicationSet buckets fail closed: core no longer reparses sibling raw YAML.
func TestUndecodableStructuredBucketEmitsNoEvidence(t *testing.T) {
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
			if hasDeploySourceEdge(evidence, "repo-charts") {
				t.Fatalf("undecodable bucket (%s) emitted charts-repo evidence: %+v", tc.name, evidence)
			}
		})
	}
}

// TestGeneratorWithoutTemplateSourceAndNoBracesReadsStructuredTemplateSources
// pins that a literal ApplicationSet still emits the charts-repo edge from
// parsed_file_data.template_sources when template_source_repos is empty.
func TestGeneratorWithoutTemplateSourceAndNoBracesReadsStructuredTemplateSources(t *testing.T) {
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
	evidence := discoverEvidence(t,
		mixedAppSetEnvelopes(contentNoBraces, ""),
		mixedAppSetCatalog,
	)
	if !hasDeploySourceEdge(evidence, "repo-charts") {
		t.Fatalf("charts-repo edge lost when template_source_repos is empty: %+v", evidence)
	}
}
