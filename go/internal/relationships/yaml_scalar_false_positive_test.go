// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These tests are the issue #12696 regression suite. Issue #12640 removed the
// raw `key: value` scalar scan for Helm values files; two more raw scans
// remained in evidence.go and produced the same bogus DEPLOYS_FROM edges to
// short-named repositories (`s3`, `install`, `report`, `provisioning`):
//
//   - discoverKustomizeEvidence ran the scalar scan over the WHOLE
//     kustomization.yaml after already walking the parsed document, so inline
//     IAM policy patches (`Action: s3:GetObject`) and annotation scalars
//     (`job: install`) became KUSTOMIZE_RESOURCE_REFERENCE evidence.
//   - discoverHelmEvidence ran it over the whole Chart.yaml, so free-text
//     fields (description, keywords, maintainers, appVersion) became
//     HELM_CHART_REFERENCE evidence.
//
// Evidence must come only from the fields that name a deployment source.

// shortNamedCatalog is a catalog whose first four repositories are literally
// named after words that appear as generic scalars in real manifests, plus the
// real deployment targets the positive assertions expect.
func shortNamedCatalog() []CatalogEntry {
	return []CatalogEntry{
		{RepoID: "repo-s3", Aliases: []string{"s3"}},
		{RepoID: "repo-install", Aliases: []string{"install"}},
		{RepoID: "repo-report", Aliases: []string{"report"}},
		{RepoID: "repo-provisioning", Aliases: []string{"provisioning"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-billing", Aliases: []string{"billing-service"}},
		{RepoID: "repo-orders", Aliases: []string{"orders-service"}},
		{RepoID: "repo-checkout", Aliases: []string{"checkout-service"}},
		{RepoID: "repo-inventory", Aliases: []string{"inventory-service"}},
		{RepoID: "repo-shipping", Aliases: []string{"shipping-service"}},
	}
}

var bogusShortRepos = map[string]bool{
	"repo-s3": true, "repo-install": true, "repo-report": true, "repo-provisioning": true,
}

// evidencePairs renders evidence as sorted "KIND->target" strings so a test
// can assert the exact emitted set.
func evidencePairs(evidence []EvidenceFact) []string {
	seen := map[string]struct{}{}
	for _, item := range evidence {
		seen[string(item.EvidenceKind)+"->"+item.TargetRepoID] = struct{}{}
	}
	pairs := make([]string, 0, len(seen))
	for pair := range seen {
		pairs = append(pairs, pair)
	}
	sort.Strings(pairs)
	return pairs
}

func requireNoBogusShortRepoEvidence(t *testing.T, evidence []EvidenceFact) {
	t.Helper()
	for _, item := range evidence {
		if bogusShortRepos[item.TargetRepoID] {
			t.Errorf("generic scalar produced bogus %s evidence to %s (matched %v): %+v",
				item.EvidenceKind, item.TargetRepoID, item.Details["matched_value"], item)
		}
	}
}

func requirePairs(t *testing.T, evidence []EvidenceFact, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := evidencePairs(evidence)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("evidence pairs = %v, want %v", got, want)
	}
}

const kustomizeInlinePolicyFixture = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../payments-service/base
helmCharts:
  - name: billing-chart
    repo: https://charts.example.test/billing-service
images:
  - name: web-frontend
    newName: registry.example.test/orders-service
commonAnnotations:
  job: install
  stage: report
  mode: provisioning
patches:
  - target:
      kind: ServiceAccount
    patch: |-
      Effect: Allow
      Action: s3:GetObject
      Resource: "arn:aws:s3:::my-bucket"
`

var kustomizeInlinePolicyWant = []string{
	"KUSTOMIZE_HELM_CHART_REFERENCE->repo-billing",
	"KUSTOMIZE_IMAGE_REFERENCE->repo-orders",
	"KUSTOMIZE_RESOURCE_REFERENCE->repo-payments",
}

// TestKustomizeInlinePolicyScalarsEmitNoEvidence proves inline patch and
// annotation scalars in a kustomization.yaml no longer reach the catalog,
// while resources, helmCharts, and images still do. The raw leg is the
// content fact; the structured leg is content plus the real parser's
// parsed_file_data, which is what the ingestion pipeline emits.
func TestKustomizeInlinePolicyScalarsEmitNoEvidence(t *testing.T) {
	t.Parallel()

	t.Run("raw content only", func(t *testing.T) {
		t.Parallel()
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{
				"relative_path": "overlays/prod/kustomization.yaml",
				"content":       kustomizeInlinePolicyFixture,
			},
		}}, shortNamedCatalog())
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, kustomizeInlinePolicyWant...)
	})

	t.Run("content plus real parsed_file_data", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", kustomizeInlinePolicyFixture)
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{
				"relative_path":    "overlays/prod/kustomization.yaml",
				"content":          kustomizeInlinePolicyFixture,
				"parsed_file_data": parsed,
			},
		}}, shortNamedCatalog())
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, kustomizeInlinePolicyWant...)
	})
}

// TestKustomizeLocalManifestFilenamesDoNotMatchCatalog proves a same-repo
// manifest filename in resources (`s3.yaml`, `./install.yaml`,
// `overlays/report.yaml`, `s3/provisioning.yaml`, and internal `..` folds such
// as `overlays/../s3.yaml`) cannot name another
// repository. The catalog matcher strips a trailing `.yaml`, so before the
// guard `s3.yaml` tokenized to the repo alias `s3`.
//
// The guard must not over-reach: a `..` path that escapes the repo (leading or
// mid-path, after cleaning) and a remote ref whose first segment is a host
// still reach the matcher. A local DIRECTORY base (`./base`, no manifest
// suffix) no longer does: issue #12708 drops explicit `./` and `/` same-repo
// refs before scoped matching, so repo-base is absent below.
func TestKustomizeLocalManifestFilenamesDoNotMatchCatalog(t *testing.T) {
	t.Parallel()

	const source = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - s3.yaml
  - ./install.yaml
  - overlays/report.yaml
  - s3/provisioning.yaml
  - overlays/../s3.yaml
  - ./overlays/../install.yaml
  - ../payments-service/deployment.yaml
  - overlays/../../orders-service/deployment.yaml
  - github.com/acme/billing-service/deploy.yaml
  - ./base
`
	catalog := append(shortNamedCatalog(), CatalogEntry{RepoID: "repo-base", Aliases: []string{"base"}})
	want := []string{
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-billing",
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-orders",
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-payments",
	}

	t.Run("raw content only", func(t *testing.T) {
		t.Parallel()
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": source},
		}}, catalog)
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, want...)
	})

	t.Run("structured parsed_file_data only", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", source)
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "parsed_file_data": parsed},
		}}, catalog)
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, want...)
	})
}

// TestKustomizeThirdPartyImagePathsDoNotMatchShortNames pins that third-party
// registry paths (`bitnami/kubectl`, `kyverno/policy-reporter`) stay whole
// tokens. `policy-reporter` is one hyphenated token, so it cannot match a
// repository named `report`; only an exact `policy-reporter` repo would.
func TestKustomizeThirdPartyImagePathsDoNotMatchShortNames(t *testing.T) {
	t.Parallel()

	const source = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
images:
  - name: bitnami/kubectl
    newName: registry.example.test/bitnami/kubectl
  - name: ghcr.io/kyverno/policy-reporter
    newName: registry.example.test/kyverno/policy-reporter
`
	evidence := DiscoverEvidence([]facts.Envelope{{
		ScopeID: "repo-overlay",
		Payload: map[string]any{"relative_path": "kustomization.yaml", "content": source},
	}}, shortNamedCatalog())
	if len(evidence) != 0 {
		t.Fatalf("third-party image paths produced evidence: %v", evidencePairs(evidence))
	}
}

const chartFreeTextFixture = `apiVersion: v2
name: checkout-service
description: "Install s3 report provisioning chart"
type: application
version: 1.0.0
appVersion: "install"
keywords:
  - s3
  - install
  - report
maintainers:
  - name: provisioning
    email: team@example.test
annotations:
  category: report
home: https://github.com/acme/billing-service
sources:
  - https://github.com/acme/orders-service
dependencies:
  - name: inventory-service
    version: 1.0.0
    repository: file://../inventory-service
  - name: base
    version: 1.0.0
    repository: "https://github.com/acme/shipping-service"
`

// TestChartYAMLFreeTextEmitsNoEvidence proves Chart.yaml free-text fields no
// longer reach the catalog, while URL-shaped home and sources plus
// dependency names and repositories still emit HELM_CHART_REFERENCE evidence.
// The chart's own name (issue #12708) emits nothing: the fixture chart is
// named checkout-service, so repo-checkout is deliberately absent below.
func TestChartYAMLFreeTextEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	evidence := DiscoverEvidence([]facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type": "helm",
			"relative_path": "charts/app/Chart.yaml",
			"content":       chartFreeTextFixture,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
	requirePairs(t, evidence,
		"HELM_CHART_REFERENCE->repo-billing",
		"HELM_CHART_REFERENCE->repo-orders",
		"HELM_CHART_REFERENCE->repo-inventory",
		"HELM_CHART_REFERENCE->repo-shipping",
	)
	for _, item := range evidence {
		if item.RelationshipType != RelDeploysFrom {
			t.Errorf("RelationshipType = %q, want %q", item.RelationshipType, RelDeploysFrom)
		}
	}
}

// TestChartYAMLFreeTextWithRealParsedDataEmitsNoEvidence is the structured
// leg: content plus the real parser's helm_charts bucket must not add a bogus
// target either.
func TestChartYAMLFreeTextWithRealParsedDataEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	parsed := parseFixtureForTest(t, "Chart.yaml", chartFreeTextFixture)
	evidence := DiscoverEvidence([]facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type":    "helm",
			"relative_path":    "charts/app/Chart.yaml",
			"content":          chartFreeTextFixture,
			"parsed_file_data": parsed,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
}

// TestChartYAMLStructuredLegOnlyPreservesTruePositives isolates the
// parsed_file_data-only structured leg (no raw content fallback) so a recall
// regression in discoverStructuredHelmEvidence cannot be masked by the raw
// leg, while still proving free-text fields emit zero bogus short-repo edges.
func TestChartYAMLStructuredLegOnlyPreservesTruePositives(t *testing.T) {
	t.Parallel()

	parsed := parseFixtureForTest(t, "Chart.yaml", chartFreeTextFixture)
	evidence := DiscoverEvidence([]facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type":    "helm",
			"relative_path":    "charts/app/Chart.yaml",
			"parsed_file_data": parsed,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
	requirePairs(t, evidence,
		"HELM_CHART_REFERENCE->repo-inventory",
		"HELM_CHART_REFERENCE->repo-shipping",
	)
}
