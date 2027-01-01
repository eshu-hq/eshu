// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

// TestHelmUmbrellaChartB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/helm-umbrella-chart against drift. It reads the
// committed Chart.yaml, runs the same discovery+resolution the pipeline runs,
// and asserts the Helm subchart dependency repository resolves to the in-corpus
// deployable-source repository as a DEPLOYS_FROM edge carrying
// HELM_CHART_REFERENCE evidence. The golden-corpus gate's rc-34 asserts the same
// edge on the real graph backend, filtered by that evidence kind; this test is
// the fast, Docker-free proof that the fixture content produces the edge the
// gate requires.
func TestHelmUmbrellaChartB7FixtureResolves(t *testing.T) {
	t.Parallel()

	chartPath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"helm-umbrella-chart", "Chart.yaml")
	content, err := os.ReadFile(chartPath)
	if err != nil {
		t.Fatalf("read B-7 helm fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "helm-umbrella-chart",
			Payload: map[string]any{
				"relative_path": "Chart.yaml",
				"content":       string(content),
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var helmEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindHelmChart &&
			evidence[i].TargetRepoID == "deployable-source" {
			helmEvidence = &evidence[i]
			break
		}
	}
	if helmEvidence == nil {
		t.Fatalf("fixture produced no HELM_CHART_REFERENCE evidence resolving to deployable-source; got %+v", evidence)
	}
	if helmEvidence.RelationshipType != RelDeploysFrom {
		t.Fatalf("evidence relationship = %q, want %q", helmEvidence.RelationshipType, RelDeploysFrom)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDeploysFrom &&
			r.SourceRepoID == "helm-umbrella-chart" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DEPLOYS_FROM helm-umbrella-chart -> deployable-source; resolved=%+v", resolved)
	}
}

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

// TestKustomizeDeployableOverlayB7FixtureResolves guards the B-7 corpus fixture
// tests/fixtures/ecosystems/kustomize-deployable-overlay against drift. It reads
// the committed kustomization.yaml, runs the same discovery+resolution the
// pipeline runs, and asserts the Kustomize remote-base reference resolves to the
// in-corpus deployable-source repository as a DEPLOYS_FROM edge carrying
// KUSTOMIZE_RESOURCE_REFERENCE evidence. The golden-corpus gate's rc-29 asserts
// the same edge on the real graph backend, filtered by that evidence kind; this
// test is the fast, Docker-free proof that the fixture content actually produces
// the edge the gate requires.
func TestKustomizeDeployableOverlayB7FixtureResolves(t *testing.T) {
	t.Parallel()

	fixturePath := filepath.Join("..", "..", "..", "tests", "fixtures", "ecosystems",
		"kustomize-deployable-overlay", "kustomization.yaml")
	content, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read B-7 kustomize fixture: %v", err)
	}

	envelopes := []facts.Envelope{
		{
			ScopeID: "kustomize-deployable-overlay",
			Payload: map[string]any{
				"relative_path": "kustomization.yaml",
				"content":       string(content),
			},
		},
	}
	// The in-corpus target. The gate synthesises the deployable-source remote as
	// github.com/acme/deployable-source, so its catalog alias is the slug.
	catalog := []CatalogEntry{
		{RepoID: "deployable-source", Aliases: []string{"deployable-source"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var kustomizeEvidence *EvidenceFact
	for i := range evidence {
		if evidence[i].EvidenceKind == EvidenceKindKustomizeResource &&
			evidence[i].TargetRepoID == "deployable-source" {
			kustomizeEvidence = &evidence[i]
			break
		}
	}
	if kustomizeEvidence == nil {
		t.Fatalf("fixture produced no KUSTOMIZE_RESOURCE_REFERENCE evidence resolving to deployable-source; got %+v", evidence)
	}
	if kustomizeEvidence.RelationshipType != RelDeploysFrom {
		t.Fatalf("evidence relationship = %q, want %q", kustomizeEvidence.RelationshipType, RelDeploysFrom)
	}

	_, resolved := Resolve(evidence, nil, 0)
	found := false
	for _, r := range resolved {
		if r.RelationshipType == RelDeploysFrom &&
			r.SourceRepoID == "kustomize-deployable-overlay" &&
			r.TargetRepoID == "deployable-source" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve a DEPLOYS_FROM kustomize-deployable-overlay -> deployable-source; resolved=%+v", resolved)
	}
}

// One kustomization carrying every entry shape that behaves differently:
// an unambiguous same-repo path, a relative sibling (the calibration corpus's
// 0.90 positive), a scheme-less remote, a file reference, a versioned local
// directory, a component, and both keys of the legacy/modern base split.
const equivalenceKustomization = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ./base
  - ../payments-service/base
  - github.com/acme/deployable-source//k8s?ref=v1.4.0
  - deployment.yaml
  - v1.2/base
components:
  - ../components/logging
bases:
  - github.com/acme/platform-base//k8s?ref=v2.0.0
  - ../common
helmCharts:
  - name: redis
    repo: https://charts.example.com
    releaseName: cache
images:
  - name: payments-service
    newName: registry.example.com/payments
`

// Reading the parser's bucket instead of re-parsing the file must not silently
// change which strings reach the catalog matcher. This is the "config-vs-raw
// discrepancy" #5609 asks to resolve, asserted rather than argued.
//
// The bar is containment, and equality is NOT available — which is worth
// stating plainly, because an earlier version of this test asserted equality
// and got it by comparing against the wrong function.
//
// The production content-fact path is discoverKustomizeEvidence. It used to add
// a catch-all regex over the whole file that offered every `key: value` scalar
// to the catalog matcher; issue #12696 removed it because inline patches and
// annotations produced bogus edges. The raw path now draws from the same fields
// the structured path reads, but the two parsers are independent, so the bar
// stays containment: everything the structured read produces, the raw read also
// produces. That keeps the file fact from contributing evidence the content
// fact would not — the two facts' evidence unions into one graph.
func TestStructuredKustomizeCoversEveryRawValue(t *testing.T) {
	t.Parallel()

	payload := recorded.LoadFile(
		t,
		filepath.Join("testdata", "recorded", "structured_kustomize_equivalence.fixture.json"),
		[]byte(equivalenceKustomization),
	).Payload

	// The catalog has to know the repositories every entry names, including the
	// ones under the legacy `bases:` key. A value that matches nothing produces
	// no evidence on either path, so it would satisfy the equality check below
	// without either path ever having looked at it.
	matcherFor := func() (*catalogMatcher, map[evidenceKey]struct{}) {
		return newCatalogMatcher([]CatalogEntry{
			{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
			{RepoID: "repo-platform", Aliases: []string{"platform-base"}},
			{RepoID: "repo-common", Aliases: []string{"common"}},
		}), make(map[evidenceKey]struct{})
	}

	structuredMatcher, structuredSeen := matcherFor()
	structured := discoverStructuredKustomizeEvidence(
		"repo-infra", "overlays/kustomization.yaml", "sha-1",
		payload, nil, structuredMatcher, structuredSeen,
	)

	rawMatcher, rawSeen := matcherFor()
	// The production function, not the per-document helper inside it.
	raw := discoverKustomizeEvidence(
		"repo-infra", "overlays/kustomization.yaml", equivalenceKustomization, "sha-1",
		rawMatcher, rawSeen,
	)

	structuredKeys := evidenceTargetKinds(structured)
	rawKeys := evidenceTargetKinds(raw)

	// Two empty sets are equal, so a fixture that stopped matching the catalog
	// would turn this into a test that proves nothing while staying green.
	if len(rawKeys) == 0 {
		t.Fatal("the raw path produced no evidence; the fixture no longer matches the " +
			"catalog and the comparisons below would pass vacuously")
	}

	// Only structured-subset-of-raw is asserted. The two parsers are
	// independent, so equality is a stronger claim than this test owes.
	var extra []string
	for key := range structuredKeys {
		if _, ok := rawKeys[key]; !ok {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)

	if len(extra) != 0 {
		t.Errorf("the structured path produced %#v and the raw path did not; the file "+
			"fact must not contribute evidence the content fact would not, since the "+
			"two union into one graph", extra)
	}

	// The fixture has to exercise the legacy bases: key, or equality holds for
	// the uninteresting reason that neither path ever sees one.
	if _, ok := rawKeys["KUSTOMIZE_RESOURCE_REFERENCE|github.com/acme/platform-base//k8s?ref=v2.0.0"]; !ok {
		t.Error("neither path produced evidence for the target under the legacy bases: key; " +
			"the equality above then proves nothing about that key")
	}
}

// evidenceTargetKinds keys evidence by kind and matched value, which is what
// identifies a finding for this comparison — confidence and rationale are
// carried by the shared registry and are equal on both paths by construction.
func evidenceTargetKinds(facts []EvidenceFact) map[string]struct{} {
	keys := make(map[string]struct{}, len(facts))
	for _, fact := range facts {
		value, _ := fact.Details["matched_value"].(string)
		if value == "" {
			value = fact.TargetRepoID
		}
		keys[string(fact.EvidenceKind)+"|"+value] = struct{}{}
	}
	return keys
}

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
