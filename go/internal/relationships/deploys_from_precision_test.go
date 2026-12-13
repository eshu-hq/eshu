// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These tests are the issue #12708 regression suite. They pin the Helm and
// Kustomize DEPLOYS_FROM precision rules on top of #12700: banned directory
// segments, no Chart.yaml self-name edge, URL-shaped home/sources, and scoped
// segment or unique bare-name matching. Generic fixture names are deliberate.

// precisionCatalog returns generic short names plus the real targets.
// repo-abc is the non-denylisted 3-char alias pinning the length >= 4 floor.
func precisionCatalog() []CatalogEntry {
	return []CatalogEntry{
		{RepoID: "repo-s3", Aliases: []string{"s3"}},
		{RepoID: "repo-install", Aliases: []string{"install"}},
		{RepoID: "repo-report", Aliases: []string{"report"}},
		{RepoID: "repo-api", Aliases: []string{"api"}},
		{RepoID: "repo-base", Aliases: []string{"base"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-marketing", Aliases: []string{"marketing-campaigns"}},
		{RepoID: "repo-deployable", Aliases: []string{"deployable-source"}},
		{RepoID: "repo-pipeline", Aliases: []string{"data-pipeline"}},
		{RepoID: "repo-abc", Aliases: []string{"abc"}},
	}
}

const precisionKustomizationPos = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../payments-service/base
`

const precisionKustomizationPipeline = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../data-pipeline/base
`

const precisionChartPos = `apiVersion: v2
name: app-template
version: 1.0.0
dependencies:
  - name: base
    version: 1.0.0
    repository: "https://github.com/acme/deployable-source"
`

// precisionValuesParsed builds a structured helm_values bucket.
func precisionValuesParsed(imageRepos string) map[string]any {
	return map[string]any{
		"helm_values": []any{
			map[string]any{"name": "values", "image_repositories": imageRepos},
		},
	}
}

// precisionChartParsed builds a structured helm_charts bucket whose chart
// self-name must never become a candidate by itself.
func precisionChartParsed(deps, repos string) map[string]any {
	return map[string]any{
		"helm_charts": []any{
			map[string]any{
				"name":                    "payments-service",
				"dependencies":            deps,
				"dependency_repositories": repos,
			},
		},
	}
}

// TestDeploysFromBannedPathSegmentsSkipped proves the envelope gate blocks
// both the raw and structured Helm and Kustomize legs under test, fixture,
// example, and template directories, while charts/ and overlays/ still work.
func TestDeploysFromBannedPathSegmentsSkipped(t *testing.T) {
	t.Parallel()

	banned := []string{"tests", "test", "testdata", "fixtures", "__fixtures__", "examples", "example", "templates"}
	for _, segment := range banned {
		t.Run("raw kustomize "+segment, func(t *testing.T) {
			t.Parallel()
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{
					"relative_path": segment + "/kustomization.yaml",
					"content":       precisionKustomizationPos,
				},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("banned segment %q produced evidence: %v", segment, evidencePairs(evidence))
			}
		})
		t.Run("raw chart "+segment, func(t *testing.T) {
			t.Parallel()
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": segment + "/app/Chart.yaml",
					"content":       precisionChartPos,
				},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("banned segment %q produced evidence: %v", segment, evidencePairs(evidence))
			}
		})
		t.Run("structured values "+segment, func(t *testing.T) {
			t.Parallel()
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{
					"artifact_type":    "helm",
					"relative_path":    segment + "/values.yaml",
					"parsed_file_data": precisionValuesParsed("ghcr.io/acme/payments-service:1.0"),
				},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("banned segment %q produced evidence: %v", segment, evidencePairs(evidence))
			}
		})
		t.Run("structured chart "+segment, func(t *testing.T) {
			t.Parallel()
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{
					"artifact_type":    "helm",
					"relative_path":    segment + "/Chart.yaml",
					"parsed_file_data": precisionChartParsed("", "https://github.com/acme/deployable-source"),
				},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("banned segment %q produced evidence: %v", segment, evidencePairs(evidence))
			}
		})
	}

	t.Run("structured kustomize tests", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", precisionKustomizationPipeline)
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"relative_path":    "tests/kustomization.yaml",
				"parsed_file_data": parsed,
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("tests/ structured produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("preserved charts and overlays", func(t *testing.T) {
		t.Parallel()
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type": "helm", "relative_path": "charts/app/Chart.yaml", "content": precisionChartPos,
			},
		}}, precisionCatalog()), "HELM_CHART_REFERENCE->repo-deployable")
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"relative_path": "overlays/prod/kustomization.yaml", "content": precisionKustomizationPos,
			},
		}}, precisionCatalog()), "KUSTOMIZE_RESOURCE_REFERENCE->repo-payments")
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("ghcr.io/acme/payments-service:1.0"),
			},
		}}, precisionCatalog()), "HELM_VALUES_REFERENCE->repo-payments")
	})

	t.Run("cross-repo parent outside banned dirs", func(t *testing.T) {
		t.Parallel()
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"relative_path": "kustomization.yaml", "content": precisionKustomizationPipeline,
			},
		}}, precisionCatalog()), "KUSTOMIZE_RESOURCE_REFERENCE->repo-pipeline")
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"relative_path": "tests/kustomization.yaml", "content": precisionKustomizationPipeline,
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("tests/ parent ref produced evidence: %v", evidencePairs(evidence))
		}
	})
}

// TestChartLibrarySelfNameEmitsNoInvertedEdge proves a shared chart library
// that defines a chart named after a downstream service does not deploys-from
// that service. Only the dependency repository URL emits an edge.
func TestChartLibrarySelfNameEmitsNoInvertedEdge(t *testing.T) {
	t.Parallel()

	const chartLib = `apiVersion: v2
name: payments-service
version: 1.0.0
type: library
home: report
sources:
  - install
  - https://github.com/acme/deployable-source
dependencies:
  - name: s3
    version: 1.0.0
    repository: "https://github.com/acme/deployable-source"
`
	evidence := DiscoverEvidence([]facts.Envelope{{
		ScopeID: "chart-library",
		Payload: map[string]any{
			"artifact_type": "helm",
			"relative_path": "charts/payments-service/Chart.yaml",
			"content":       chartLib,
		},
	}}, precisionCatalog())
	requireNoBogusShortRepoEvidence(t, evidence)
	for _, item := range evidence {
		if item.TargetRepoID == "repo-payments" {
			t.Fatalf("chart self-name emitted inverted edge: %+v", item)
		}
	}
	requirePairs(t, evidence, "HELM_CHART_REFERENCE->repo-deployable")
}

// TestHelmKustomizeGenericTokensEmitNoEdges covers short and generic tokens
// on bare-name fields, bare image repositories, and same-repo Kustomize refs.
func TestHelmKustomizeGenericTokensEmitNoEdges(t *testing.T) {
	t.Parallel()

	t.Run("kustomize raw", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ./install
  - ./s3
  - /overlays/report
  - ./base
helmCharts:
  - name: s3
  - name: install
  - name: report
  - name: api
images:
  - name: s3
  - name: install
  - name: report
    newName: s3
`
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("generic kustomize tokens produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("kustomize structured generic", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ./install
helmCharts:
  - name: install
images:
  - name: report
`)
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "parsed_file_data": parsed},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("generic structured tokens produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("helm values bare generic", func(t *testing.T) {
		t.Parallel()
		for _, repos := range []string{"s3", "install", "report", "s3,install,report"} {
			evidence := DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-source",
				Payload: map[string]any{
					"artifact_type":    "helm",
					"relative_path":    "charts/app/values.yaml",
					"parsed_file_data": precisionValuesParsed(repos),
				},
			}}, precisionCatalog())
			if len(evidence) != 0 {
				t.Fatalf("image repositories %q produced evidence: %v", repos, evidencePairs(evidence))
			}
		}
	})

	t.Run("chart home and sources bare generic", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: v2
name: app-template
version: 1.0.0
home: install
sources:
  - report
  - s3
`
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type": "helm", "relative_path": "Chart.yaml", "content": src,
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("bare home/sources produced evidence: %v", evidencePairs(evidence))
		}
	})
}

// TestHelmKustomizeScopedPathAndBareMatching pins the positive side: full
// path segments match, near-miss segments do not, unique bare names match,
// and ambiguous bare names do not.
func TestHelmKustomizeScopedPathAndBareMatching(t *testing.T) {
	t.Parallel()

	t.Run("image repository full segment", func(t *testing.T) {
		t.Parallel()
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("ghcr.io/org/marketing-campaigns:1.0"),
			},
		}}, precisionCatalog()), "HELM_VALUES_REFERENCE->repo-marketing")
	})

	t.Run("image repository near-miss segment", func(t *testing.T) {
		t.Parallel()
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{
				"artifact_type":    "helm",
				"relative_path":    "charts/app/values.yaml",
				"parsed_file_data": precisionValuesParsed("ghcr.io/org/marketing-campaigns-extra:1.0"),
			},
		}}, precisionCatalog())
		if len(evidence) != 0 {
			t.Fatalf("near-miss segment produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("unique bare name matches", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
helmCharts:
  - name: payments-service
images:
  - name: marketing-campaigns
`
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog()),
			"KUSTOMIZE_HELM_CHART_REFERENCE->repo-payments",
			"KUSTOMIZE_IMAGE_REFERENCE->repo-marketing",
		)
	})

	t.Run("ambiguous bare alias skipped", func(t *testing.T) {
		t.Parallel()
		catalog := []CatalogEntry{
			{RepoID: "repo-shared-a", Aliases: []string{"shared-service"}},
			{RepoID: "repo-shared-b", Aliases: []string{"shared-service"}},
		}
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
helmCharts:
  - name: shared-service
images:
  - name: shared-service
`
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, catalog)
		if len(evidence) != 0 {
			t.Fatalf("ambiguous bare alias produced evidence: %v", evidencePairs(evidence))
		}
	})

	t.Run("bare tagged image name matches", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
images:
  - name: placeholder
    newName: payments-service:v2
`
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog()), "KUSTOMIZE_IMAGE_REFERENCE->repo-payments")
	})

	t.Run("remote kustomize URL with query", func(t *testing.T) {
		t.Parallel()
		const src = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - github.com/acme/deployable-source//k8s?ref=v1.4.0
`
		requirePairs(t, DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-source",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": src},
		}}, precisionCatalog()), "KUSTOMIZE_RESOURCE_REFERENCE->repo-deployable")
	})
}
