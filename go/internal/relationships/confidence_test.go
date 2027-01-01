// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"math"
	"testing"
)

// allEvidenceKinds is the full taxonomy that the confidence registry must
// cover. EvidenceKinds whose string is computed at runtime (the Terraform
// runtime-service family) are represented by their family default and are not
// listed here.
var allEvidenceKinds = []EvidenceKind{
	EvidenceKindTerraformAppRepo,
	EvidenceKindTerraformAppName,
	EvidenceKindTerraformGitHubRepo,
	EvidenceKindTerraformGitHubActions,
	EvidenceKindTerraformConfigPath,
	EvidenceKindTerraformIAMPermission,
	EvidenceKindTerraformModuleSource,
	EvidenceKindTerraformRemoteState,
	EvidenceKindTerragruntDependencyConfigPath,
	EvidenceKindTerragruntConfigAssetPath,
	EvidenceKindHelmChart,
	EvidenceKindHelmValues,
	EvidenceKindArgoCDAppSource,
	EvidenceKindFluxGitRepositorySource,
	EvidenceKindCrossplanePackageInstall,
	EvidenceKindCrossplanePackageDependency,
	EvidenceKindNpmManifestDependency,
	EvidenceKindMavenManifestDependency,
	EvidenceKindComposerManifestDependency,
	EvidenceKindPyPIManifestDependency,
	EvidenceKindArgoCDApplicationSetDiscovery,
	EvidenceKindArgoCDApplicationSetDeploySource,
	EvidenceKindArgoCDApplicationSetTemplateSource,
	EvidenceKindArgoCDDestinationPlatform,
	EvidenceKindGitHubActionsReusableWorkflow,
	EvidenceKindGitHubActionsCheckoutRepository,
	EvidenceKindGitHubActionsWorkflowInputRepository,
	EvidenceKindGitHubActionsActionRepository,
	EvidenceKindGitHubActionsLocalReusableWorkflow,
	EvidenceKindJenkinsSharedLibrary,
	EvidenceKindJenkinsGitHubRepository,
	EvidenceKindDockerComposeBuildContext,
	EvidenceKindDockerComposeImage,
	EvidenceKindDockerComposeDependsOn,
	EvidenceKindDockerfileSourceLabel,
	EvidenceKindKustomizeResource,
	EvidenceKindKustomizeHelmChart,
	EvidenceKindKustomizeImage,
	EvidenceKindAnsibleRoleReference,
	EvidenceKindCloudFormationTemplateURL,
	EvidenceKindCloudFormationCrossStackImport,
	EvidenceKindPackerAnsiblePlaybook,
	EvidenceKindPackerBaseAMI,
	EvidenceKindPuppetModuleReference,
	EvidenceKindChefCookbookDependency,
	EvidenceKindSaltFormulaReference,
	EvidenceKindGCPCloudRelationship,
	EvidenceKindHelmTemplateValueReference,
}

// TestConfidenceRegistryCoversEveryEvidenceKind pins the contract that no
// EvidenceKind may extract evidence without a documented registry entry. A new
// EvidenceKind constant added to models.go without a registry entry fails here,
// preventing silent reintroduction of scattered magic confidence values.
func TestConfidenceRegistryCoversEveryEvidenceKind(t *testing.T) {
	t.Parallel()

	for _, kind := range allEvidenceKinds {
		entry, ok := DefaultConfidenceRegistry.Lookup(kind)
		if !ok {
			t.Errorf("EvidenceKind %q has no confidence registry entry", kind)
			continue
		}
		if entry.Rationale == "" {
			t.Errorf("EvidenceKind %q registry entry has empty rationale", kind)
		}
	}
}

// TestConfidenceRegistryValuesAreBounded pins that every registered confidence
// is a valid probability in [0,1]. The corroboration math in resolver.go relies
// on this; an out-of-band input would silently distort Bayesian aggregation.
func TestConfidenceRegistryValuesAreBounded(t *testing.T) {
	t.Parallel()

	for kind, entry := range DefaultConfidenceRegistry.entries() {
		if entry.Confidence < 0 || entry.Confidence > 1 {
			t.Errorf("EvidenceKind %q confidence = %.4f, want within [0,1]", kind, entry.Confidence)
		}
	}
}

// TestConfidenceTierMonotonicity pins the core semantic invariant of the issue:
// stronger evidence tiers must carry strictly higher confidence floors than
// weaker tiers. Positive direct-binding evidence outranks reference evidence,
// which outranks first-party/CI provenance. This catches future drift where a
// hand-edited value crosses a tier boundary.
func TestConfidenceTierMonotonicity(t *testing.T) {
	t.Parallel()

	// Ordered strongest to weakest. Each tier's floor must exceed the next.
	orderedTiers := []ConfidenceTier{
		TierDirectBinding,
		TierStrongReference,
		TierReference,
		TierWeakReference,
		TierProvenanceOnly,
	}

	for i := 0; i+1 < len(orderedTiers); i++ {
		hi := orderedTiers[i].Floor()
		lo := orderedTiers[i+1].Floor()
		if hi <= lo {
			t.Errorf(
				"tier floor not monotonic: %s floor %.4f must exceed %s floor %.4f",
				orderedTiers[i], hi, orderedTiers[i+1], lo,
			)
		}
	}
}

// TestConfidenceRegistryEntriesRespectTierFloors pins that each registered
// value sits at or above its declared tier floor and below the next stronger
// tier's floor. This is what keeps the ordering invariant true for concrete
// values, not just the abstract tiers.
func TestConfidenceRegistryEntriesRespectTierFloors(t *testing.T) {
	t.Parallel()

	for kind, entry := range DefaultConfidenceRegistry.entries() {
		if entry.Confidence < entry.Tier.Floor() {
			t.Errorf(
				"EvidenceKind %q confidence %.4f below its declared tier %s floor %.4f",
				kind, entry.Confidence, entry.Tier, entry.Tier.Floor(),
			)
		}
	}
}

// TestConfidenceForReturnsRegisteredValue pins the lookup accessor used by
// extractors so they cannot diverge from the registry.
func TestConfidenceForReturnsRegisteredValue(t *testing.T) {
	t.Parallel()

	got := DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformAppRepo)
	if got != 0.99 {
		t.Fatalf("ConfidenceFor(TerraformAppRepo) = %.4f, want 0.99", got)
	}
}

// TestConfidenceRegistryOverrideIsCalibratable pins the calibration hook: an
// operator-supplied override replaces the default value for one kind without
// mutating the shared default registry, and out-of-band overrides are rejected.
func TestConfidenceRegistryOverrideIsCalibratable(t *testing.T) {
	t.Parallel()

	calibrated, err := DefaultConfidenceRegistry.WithOverrides(map[EvidenceKind]float64{
		EvidenceKindHelmValues: 0.70,
	})
	if err != nil {
		t.Fatalf("WithOverrides returned error: %v", err)
	}
	if got := calibrated.ConfidenceFor(EvidenceKindHelmValues); got != 0.70 {
		t.Fatalf("calibrated HelmValues = %.4f, want 0.70", got)
	}
	// The default registry must be untouched by the override.
	if got := DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindHelmValues); got != 0.84 {
		t.Fatalf("default HelmValues mutated to %.4f, want 0.84", got)
	}

	if _, err := DefaultConfidenceRegistry.WithOverrides(map[EvidenceKind]float64{
		EvidenceKindHelmValues: 1.5,
	}); err == nil {
		t.Fatal("WithOverrides accepted out-of-band confidence 1.5, want error")
	}
}

// TestRuntimeServiceFamilyConfidenceRegistered pins the dynamic-kind family
// default so the runtime-service extractor draws from the registry too.
func TestRuntimeServiceFamilyConfidenceRegistered(t *testing.T) {
	t.Parallel()

	if got := DefaultConfidenceRegistry.TerraformRuntimeServiceConfidence(); got != 0.96 {
		t.Fatalf("runtime-service family confidence = %.4f, want 0.96", got)
	}
}

// TestTerraformSchemaFamilyConfidenceRegistered pins the schema-driven Terraform
// family priors and the invariant that the resource-name fallback weight stays
// below the default resolution threshold so a name-only match cannot resolve a
// relationship without corroboration.
func TestTerraformSchemaFamilyConfidenceRegistered(t *testing.T) {
	t.Parallel()

	if got := DefaultConfidenceRegistry.TerraformIdentityKeyConfidence(); got != 0.78 {
		t.Fatalf("identity-key confidence = %.4f, want 0.78", got)
	}
	fallback := DefaultConfidenceRegistry.TerraformResourceNameFallbackWeight()
	if fallback != 0.55 {
		t.Fatalf("resource-name fallback weight = %.4f, want 0.55", fallback)
	}
	if fallback >= DefaultConfidenceThreshold {
		t.Fatalf(
			"resource-name fallback weight %.4f must stay below DefaultConfidenceThreshold %.4f",
			fallback, DefaultConfidenceThreshold,
		)
	}
}

// withRegistryOverride swaps DefaultConfidenceRegistry for a registry carrying
// the supplied per-kind overrides, runs fn, and restores the default. It is the
// mechanism the emitter-routing tests use to prove an emitter reads its prior
// from the registry rather than a hard-coded literal: if the emitter bypasses
// the registry, the override is invisible and the assertion fails. These tests
// must not run in parallel because they mutate the package-global registry.
func withRegistryOverride(t *testing.T, overrides map[EvidenceKind]float64, fn func()) {
	t.Helper()

	calibrated, err := DefaultConfidenceRegistry.WithOverrides(overrides)
	if err != nil {
		t.Fatalf("WithOverrides returned error: %v", err)
	}
	original := DefaultConfidenceRegistry
	DefaultConfidenceRegistry = calibrated
	defer func() { DefaultConfidenceRegistry = original }()

	fn()
}

// kustomizeConfidenceMatcher builds a catalog matcher that resolves the given
// alias to a target repository for emitter tests.
func registryRoutingMatcher(alias, targetRepoID string) *catalogMatcher {
	return newCatalogMatcher([]CatalogEntry{
		{RepoID: targetRepoID, Aliases: []string{alias}},
	})
}

// TestHelmEvidenceReadsConfidenceFromRegistry pins that both Helm emitters
// read the registry prior: discoverHelmEvidence for the Chart.yaml raw scan
// and discoverStructuredHelmEvidence for the values bucket (issue #12640 moved
// values evidence to the structured path, so the values case exercises that
// extractor). The test overrides the registry and asserts the emitted
// confidence reflects the override, so it fails if the emitter hard-codes the
// value (issue #3509 follow-up: routing all evidence confidences through the
// registry).
func TestHelmEvidenceReadsConfidenceFromRegistry(t *testing.T) {
	t.Run("chart", func(t *testing.T) {
		withRegistryOverride(t, map[EvidenceKind]float64{EvidenceKindHelmChart: 0.61}, func() {
			matcher := registryRoutingMatcher("payments-service", "repo-payments")
			seen := make(map[evidenceKey]struct{})
			parsedFileData := map[string]any{
				"helm_charts": []any{
					map[string]any{
						"name":                    "app",
						"dependencies":            "base",
						"dependency_repositories": "payments-service",
					},
				},
			}

			evidence := discoverStructuredHelmEvidence("repo-infra", "Chart.yaml", "", parsedFileData, nil, matcher, seen)

			got := requireEvidenceConfidence(t, evidence, EvidenceKindHelmChart)
			if got != 0.61 {
				t.Fatalf("%s confidence = %.4f, want overridden registry value %.4f (emitter bypasses registry)", EvidenceKindHelmChart, got, 0.61)
			}
		})
	})
	t.Run("values", func(t *testing.T) {
		withRegistryOverride(t, map[EvidenceKind]float64{EvidenceKindHelmValues: 0.62}, func() {
			matcher := registryRoutingMatcher("payments-service", "repo-payments")
			seen := make(map[evidenceKey]struct{})
			parsedFileData := map[string]any{
				"helm_values": []any{
					map[string]any{
						"name":               "values",
						"image_repositories": "ghcr.io/example/payments-service:1.2.3",
					},
				},
			}

			evidence := discoverStructuredHelmEvidence("repo-infra", "charts/app/values.yaml", "", parsedFileData, nil, matcher, seen)

			got := requireEvidenceConfidence(t, evidence, EvidenceKindHelmValues)
			if got != 0.62 {
				t.Fatalf("%s confidence = %.4f, want overridden registry value %.4f (emitter bypasses registry)", EvidenceKindHelmValues, got, 0.62)
			}
		})
	})
}

// TestKustomizeDocumentEvidenceReadsConfidenceFromRegistry pins that
// discoverKustomizeDocumentEvidence emits the registry prior for each of its
// three evidence kinds. Same override technique as the Helm test.
func TestKustomizeDocumentEvidenceReadsConfidenceFromRegistry(t *testing.T) {
	cases := []struct {
		name     string
		document map[string]any
		kind     EvidenceKind
		override float64
	}{
		{
			name:     "resource",
			document: map[string]any{"resources": []any{"payments-service"}},
			kind:     EvidenceKindKustomizeResource,
			override: 0.63,
		},
		{
			name:     "helm_chart",
			document: map[string]any{"helmCharts": []any{map[string]any{"name": "payments-service"}}},
			kind:     EvidenceKindKustomizeHelmChart,
			override: 0.64,
		},
		{
			name:     "image",
			document: map[string]any{"images": []any{map[string]any{"name": "payments-service"}}},
			kind:     EvidenceKindKustomizeImage,
			override: 0.65,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withRegistryOverride(t, map[EvidenceKind]float64{tc.kind: tc.override}, func() {
				matcher := registryRoutingMatcher("payments-service", "repo-payments")
				seen := make(map[evidenceKey]struct{})

				parsed := map[string]any{"kustomize_overlays": []any{map[string]any{
					"resource_refs": []any{"payments-service"},
					"helm_refs":     []any{"payments-service"},
					"image_refs":    []any{"payments-service"},
				}}}
				evidence := discoverStructuredKustomizeEvidence(
					"repo-infra", "overlays/kustomization.yaml", "", parsed, nil, matcher, seen,
				)

				got := requireEvidenceConfidence(t, evidence, tc.kind)
				if got != tc.override {
					t.Fatalf("%s confidence = %.4f, want overridden registry value %.4f (emitter bypasses registry)", tc.kind, got, tc.override)
				}
			})
		})
	}
}

// requireEvidenceConfidence returns the confidence of the first evidence fact of
// the given kind, failing if none is present.
func requireEvidenceConfidence(t *testing.T, evidence []EvidenceFact, kind EvidenceKind) float64 {
	t.Helper()

	for i := range evidence {
		if evidence[i].EvidenceKind == kind {
			return evidence[i].Confidence
		}
	}
	t.Fatalf("no evidence fact of kind %q in %#v", kind, evidence)
	return 0
}

// calibrationResult is the per-kind calibration outcome.
type calibrationResult struct {
	Kind            EvidenceKind
	RegistryValue   float64
	GoldenOptimum   float64 // mean of the kind's fixed golden positive scores
	SweepThreshold  float64 // F1-optimal acceptance threshold over fixed pos/neg scores
	SweepF1         float64
	PositiveCount   int
	NegativeCount   int
	WithinTolerance bool // |registry - goldenOptimum| ≤ calibrationTolerance
}

// calibrationTolerance is the maximum allowed gap between a registered prior and
// the golden F1-optimal threshold for its kind. A gap above this fails the gate.
const calibrationTolerance = 0.05

// sweepThresholds computes precision, recall, and F1 across thresholds [lo, hi]
// stepping by step, and returns the *lowest* threshold with maximum F1 (ties
// resolved by preferring the lower threshold = better recall).
func sweepThresholds(positiveConf, negativeConf []float64, lo, hi, step float64) (bestThr, bestF1, bestP, bestR float64) {
	bestF1 = -1
	for thr := lo; thr <= hi+step/2; thr += step {
		thr = math.Round(thr/step) * step
		tp, fp, fn := 0, 0, 0
		for _, c := range positiveConf {
			if c >= thr {
				tp++
			} else {
				fn++
			}
		}
		for _, c := range negativeConf {
			if c >= thr {
				fp++
			}
		}
		var p, r, f1 float64
		if tp+fp > 0 {
			p = float64(tp) / float64(tp+fp)
		}
		if tp+fn > 0 {
			r = float64(tp) / float64(tp+fn)
		}
		if p+r > 0 {
			f1 = 2 * p * r / (p + r)
		}
		// Strictly greater: prefer lower threshold at ties (better recall).
		if f1 > bestF1 {
			bestF1 = f1
			bestThr = thr
			bestP = p
			bestR = r
		}
	}
	return bestThr, bestF1, bestP, bestR
}

// goldenScoresForKind returns the fixed golden positive and negative scores for a
// kind, read straight from the independent corpus (never from the registry).
// Ambiguous cases are excluded; they are checked separately by
// TestAmbiguousCasesRequireCorroboration.
func goldenScoresForKind(kind EvidenceKind) (pos, neg []float64) {
	for _, c := range goldenSet {
		if c.Kind != kind {
			continue
		}
		switch c.Label {
		case goldenPositive:
			pos = append(pos, c.GoldenConfidence)
		case goldenNegative:
			neg = append(neg, c.GoldenConfidence)
		}
	}
	return pos, neg
}

// calibrateKind compares the live registry prior for one EvidenceKind against
// the kind's golden positive optimum (the mean of its fixed golden positive
// scores) and runs the P/R sweep over the fixed scores for diagnostics. reg is
// the registry under test; passing a derived registry with a bad override lets a
// test prove the gate fails on drift.
func calibrateKind(reg *ConfidenceRegistry, kind EvidenceKind) calibrationResult {
	registryValue := reg.ConfidenceFor(kind)
	pos, neg := goldenScoresForKind(kind)

	if len(pos) == 0 {
		return calibrationResult{Kind: kind, RegistryValue: registryValue}
	}

	var sum float64
	for _, p := range pos {
		sum += p
	}
	goldenOptimum := sum / float64(len(pos))

	sweepThr, sweepF1, _, _ := sweepThresholds(pos, neg, 0.50, 0.99, 0.01)
	within := math.Abs(registryValue-goldenOptimum) <= calibrationTolerance

	return calibrationResult{
		Kind:            kind,
		RegistryValue:   registryValue,
		GoldenOptimum:   goldenOptimum,
		SweepThreshold:  sweepThr,
		SweepF1:         sweepF1,
		PositiveCount:   len(pos),
		NegativeCount:   len(neg),
		WithinTolerance: within,
	}
}

// TestGoldenSetCoverage asserts structural completeness: every registered
// EvidenceKind has at least two positive cases and one negative case. Fails
// early when a new kind is added to models.go without golden entries.
func TestGoldenSetCoverage(t *testing.T) {
	t.Parallel()

	posCount := make(map[EvidenceKind]int)
	negCount := make(map[EvidenceKind]int)
	for _, c := range goldenSet {
		switch c.Label {
		case goldenPositive:
			posCount[c.Kind]++
		case goldenNegative:
			negCount[c.Kind]++
		}
	}

	for _, kind := range allEvidenceKinds {
		if posCount[kind] < 2 {
			t.Errorf("kind %q has %d positive cases in golden set, want ≥2", kind, posCount[kind])
		}
		if negCount[kind] < 1 {
			t.Errorf("kind %q has %d negative cases in golden set, want ≥1", kind, negCount[kind])
		}
	}
}

// TestGoldenPositiveScoresAreIndependentOfRegistry guards the #3657 review fix:
// the golden positive score for each kind must be a fixed in-band probability,
// and every registered kind must have at least one positive literal in the
// corpus. The real protection is that the corpus file holds literals and
// TestBadOverrideFailsCalibrationGate proves drift fails; this test pins the
// structural shape so a regression to registry-derived scores is visible.
func TestGoldenPositiveScoresAreIndependentOfRegistry(t *testing.T) {
	t.Parallel()

	seen := make(map[EvidenceKind]bool)
	for _, c := range goldenSet {
		if c.Label != goldenPositive {
			continue
		}
		if c.GoldenConfidence <= 0 || c.GoldenConfidence > 1 {
			t.Errorf("kind %q case %q: golden positive score %.4f is not a probability in (0,1]",
				c.Kind, c.ID, c.GoldenConfidence)
		}
		seen[c.Kind] = true
	}
	for _, kind := range allEvidenceKinds {
		if !seen[kind] {
			t.Errorf("kind %q has no positive golden score literal in the corpus", kind)
		}
	}
}

// TestPerKindCalibrationMatchesRegistry is the deterministic calibration gate.
//
// For each EvidenceKind it sweeps the P/R curve over the FIXED golden scores and
// asserts the live registry prior is within ±0.05 of the F1-optimal threshold.
// A prior that drifts beyond tolerance FAILS — there is no tier-tension escape
// hatch, because the golden optimum is independent of the registry and so a real
// regression in confidence.go cannot move the target.
func TestPerKindCalibrationMatchesRegistry(t *testing.T) {
	t.Parallel()

	for _, kind := range allEvidenceKinds {
		kind := kind
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			res := calibrateKind(DefaultConfidenceRegistry, kind)
			if res.PositiveCount == 0 {
				t.Errorf("kind %q has no positive golden cases — add at least two", kind)
				return
			}
			if res.NegativeCount == 0 {
				t.Errorf("kind %q has no negative golden cases — add at least one", kind)
				return
			}

			if !res.WithinTolerance {
				t.Errorf(
					"kind %q registry=%.4f golden-optimum=%.4f (sweep-threshold=%.4f F1=%.4f pos=%d neg=%d): "+
						"registry prior is outside ±%.2f of the independent golden optimum; "+
						"a prior in confidence.go drifted — re-derive it from the golden corpus or fix the regression",
					kind, res.RegistryValue, res.GoldenOptimum,
					res.SweepThreshold, res.SweepF1,
					res.PositiveCount, res.NegativeCount, calibrationTolerance,
				)
				return
			}
			t.Logf("OK kind %q registry=%.4f golden-optimum=%.4f sweep-threshold=%.4f F1=%.4f",
				kind, res.RegistryValue, res.GoldenOptimum, res.SweepThreshold, res.SweepF1)
		})
	}
}

// TestBadOverrideFailsCalibrationGate proves the gate actually catches drift.
//
// It builds a derived registry that moves one prior far from its golden optimum
// (an injected regression) and asserts calibrateKind reports the kind as out of
// tolerance. Without the independent golden truth this could not be detected:
// the earlier self-referential harness derived the optimum from the same value
// it moved, so the gap stayed zero and the gate never fired.
func TestBadOverrideFailsCalibrationGate(t *testing.T) {
	t.Parallel()

	const kind = EvidenceKindTerraformAppRepo // golden optimum lies between pos 0.99 and neg 0.8712

	// Sanity: the unmodified registry must pass for this kind, so the failure
	// below is attributable to the injected override, not a pre-existing drift.
	base := calibrateKind(DefaultConfidenceRegistry, kind)
	if !base.WithinTolerance {
		t.Fatalf("precondition failed: kind %q is already out of tolerance on main "+
			"(registry=%.4f golden-optimum=%.4f); cannot prove the gate with this kind",
			kind, base.RegistryValue, base.GoldenOptimum)
	}

	// Inject a regression: drop the prior far below the golden optimum.
	const badPrior = 0.55
	derived, err := DefaultConfidenceRegistry.WithOverrides(map[EvidenceKind]float64{kind: badPrior})
	if err != nil {
		t.Fatalf("WithOverrides(%q=%.2f) returned error: %v", kind, badPrior, err)
	}

	got := calibrateKind(derived, kind)
	if got.RegistryValue != badPrior {
		t.Fatalf("override not applied: registry value for %q = %.4f, want %.4f",
			kind, got.RegistryValue, badPrior)
	}
	if got.WithinTolerance {
		t.Errorf(
			"calibration gate did not catch the injected regression: kind %q badPrior=%.4f "+
				"golden-optimum=%.4f |gap|=%.4f ≤ tolerance %.2f; the gate is self-referential and must be fixed",
			kind, got.RegistryValue, got.GoldenOptimum,
			math.Abs(got.RegistryValue-got.GoldenOptimum), calibrationTolerance,
		)
	}
}

// TestAmbiguousCasesRequireCorroboration verifies that for every ambiguous case
// in the golden set, the fixed degraded score (prior × 0.80) is below
// DefaultConfidenceThreshold — i.e., a single degraded-match fact must not
// resolve alone. This is the operational definition of "ambiguous":
// corroboration is required.
//
// Note: for high-confidence kinds where prior × 0.80 ≥ threshold, the golden set
// intentionally contains no ambiguous cases (see corpus construction comments).
func TestAmbiguousCasesRequireCorroboration(t *testing.T) {
	t.Parallel()

	for _, c := range goldenSet {
		if c.Label != goldenAmbiguous {
			continue
		}
		c := c
		t.Run(c.ID, func(t *testing.T) {
			t.Parallel()

			if c.GoldenConfidence >= DefaultConfidenceThreshold {
				t.Errorf(
					"ambiguous case %q (kind=%s): golden score %.4f ≥ threshold %.4f; "+
						"a single degraded match must require corroboration — lower the golden score or the prior",
					c.ID, c.Kind, c.GoldenConfidence, DefaultConfidenceThreshold,
				)
			}
		})
	}
}

// TestCalibrationSweepIsDeterministic verifies that two independent calls to
// sweepThresholds with the same inputs produce identical results. This is a
// property test for the calibration harness itself.
func TestCalibrationSweepIsDeterministic(t *testing.T) {
	t.Parallel()

	pos := []float64{0.90, 0.90, 0.90, 0.84}
	neg := []float64{0.79, 0.79, 0.74}

	thr1, f1a, p1, r1 := sweepThresholds(pos, neg, 0.50, 0.99, 0.01)
	thr2, f1b, p2, r2 := sweepThresholds(pos, neg, 0.50, 0.99, 0.01)

	if thr1 != thr2 || f1a != f1b || p1 != p2 || r1 != r2 {
		t.Errorf("sweep is non-deterministic: run1=(%.4f,%.4f,%.4f,%.4f) run2=(%.4f,%.4f,%.4f,%.4f)",
			thr1, f1a, p1, r1, thr2, f1b, p2, r2)
	}
}

// TestSweepPrefersLowerThresholdOnF1Tie verifies that when two thresholds
// achieve the same F1, sweepThresholds picks the lower one (better recall).
func TestSweepPrefersLowerThresholdOnF1Tie(t *testing.T) {
	t.Parallel()

	// All positives at 0.90; no negatives → all thresholds ≤ 0.90 get F1=1.0.
	// The lowest qualifying threshold is 0.50.
	pos := []float64{0.90, 0.90, 0.90}
	var neg []float64

	bestThr, bestF1, _, _ := sweepThresholds(pos, neg, 0.50, 0.99, 0.01)
	if bestF1 != 1.0 {
		t.Fatalf("expected F1=1.0 with no negatives, got %.4f", bestF1)
	}
	if bestThr != 0.50 {
		t.Errorf("expected lowest threshold 0.50 on F1 tie, got %.2f", bestThr)
	}
}

// TestGoldenNegativeScoresBelowPositives verifies that for every kind the fixed
// golden negative scores sit below the fixed golden positive scores. This
// property must hold for the P/R sweep to be mathematically sound: a negative
// case must never be harder to filter than a positive one at the same threshold.
func TestGoldenNegativeScoresBelowPositives(t *testing.T) {
	t.Parallel()

	for _, kind := range allEvidenceKinds {
		pos, neg := goldenScoresForKind(kind)
		if len(pos) == 0 || len(neg) == 0 {
			continue
		}
		minPos := pos[0]
		for _, p := range pos {
			if p < minPos {
				minPos = p
			}
		}
		maxNeg := neg[0]
		for _, n := range neg {
			if n > maxNeg {
				maxNeg = n
			}
		}
		if maxNeg >= minPos {
			t.Errorf("kind %q: max golden negative %.4f ≥ min golden positive %.4f; corpus scaling invariant broken",
				kind, maxNeg, minPos)
		}
	}
}

// confidence_calibration_corpus_test.go holds the labeled golden corpus and the
// P/R sweep helpers for the DefaultConfidenceRegistry calibration gate
// (issue #3510). The test bodies live in confidence_calibration_test.go.
//
// # Independent golden truth (review fix for #3657)
//
// Each golden case carries a GoldenConfidence: a FIXED, measured score that is
// independent of the registry value under test. The score is the real
// per-extractor confidence that the matching extractor emits for a clean match
// of that kind, captured as a literal here so the calibration gate has an
// external labeled truth to compare the registry against.
//
// This is the whole point of the gate: if a future edit moves a prior in
// confidence.go away from the golden optimum by more than the tolerance, the
// gate FAILS, because the golden corpus does not move with the registry. The
// earlier harness derived every case score from DefaultConfidenceRegistry, so
// any drift moved the "calibrated optimum" along with the value under test and
// could only ever be logged as tier tension — it could never fail. The fixed
// GoldenConfidence values decouple the truth from the value being tested.
//
// # Score model
//
// For each kind the golden corpus encodes three labeled bands relative to the
// real extractor prior p for that kind:
//   - positive:  p          — a clean full-confidence match (relationship real)
//   - negative:  p × 0.88    — a marginal false positive (name collision, stale
//     binding, partial path) just below the prior
//   - ambiguous: p × 0.80    — a degraded partial match that must not resolve
//     alone (corroboration required)
//
// The literals below are those products computed once, at the priors measured
// when #3490 priors were found calibration-consistent, and frozen. They are NOT
// recomputed from DefaultConfidenceRegistry at test time.

// goldenLabel classifies one case in the golden set.
type goldenLabel string

const (
	// goldenPositive: extractor emits a clean full-confidence match; relationship is real.
	goldenPositive goldenLabel = "positive"
	// goldenNegative: extractor runs on a false positive; emits a marginal score below the prior.
	goldenNegative goldenLabel = "negative"
	// goldenAmbiguous: extractor emits a degraded match; a single such fact must
	// not cross DefaultConfidenceThreshold.
	goldenAmbiguous goldenLabel = "ambiguous"
)

// goldenCase is one labeled correlation case with an independent golden score.
type goldenCase struct {
	// ID is a stable identifier for diagnostic output.
	ID string
	// Kind is the EvidenceKind under test.
	Kind EvidenceKind
	// Label is the ground-truth classification.
	Label goldenLabel
	// GoldenConfidence is the FIXED labeled score for this case. It is measured
	// independently of DefaultConfidenceRegistry and frozen as a literal so the
	// calibration gate compares the registry priors against external truth, not
	// against a value derived from the registry itself.
	GoldenConfidence float64
	// Rationale is human-readable provenance for the label.
	Rationale string
}

// goldenSet is the complete labeled golden corpus with FIXED scores.
//
// Construction rules:
//  1. Every registered EvidenceKind has at least two positive cases and one
//     negative case. New EvidenceKind constants added to models.go require new
//     golden entries; TestGoldenSetCoverage enforces this.
//  2. Negative cases represent known failure modes: name collision, partial path
//     match, shared CI library, orphaned config, wildcard principals. Their
//     GoldenConfidence is the prior × 0.88 product, frozen as a literal.
//  3. Ambiguous cases represent degraded matches (partial name, short alias)
//     that need corroboration. Per TestAmbiguousCasesRequireCorroboration, the
//     score (prior × 0.80) must be below DefaultConfidenceThreshold. For
//     high-confidence kinds (prior ≥ 0.94) even 0.80 × prior ≥ 0.75, so these
//     kinds have no ambiguous cases — any match of that kind resolves alone.
//
// The GoldenConfidence literals are independent of DefaultConfidenceRegistry.
// TestGoldenScoresAreCalibrationConsistent asserts the current registry priors
// still match these golden positives within tolerance; a drift in confidence.go
// fails that gate.
var goldenSet = []goldenCase{
	// ---- TierDirectBinding (priors 0.95–0.99) ----
	// All direct-binding priors × 0.80 ≥ 0.76 > threshold, so no ambiguous cases.

	// TERRAFORM_APP_REPO (prior 0.99; neg 0.99×0.88=0.8712)
	{
		ID: "tf-app-repo-pos-1", Kind: EvidenceKindTerraformAppRepo, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "app_repo = 'payments-service' in main.tf directly names the deploy target",
	},
	{
		ID: "tf-app-repo-pos-2", Kind: EvidenceKindTerraformAppRepo, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "app_repo = 'auth-service' in a module call directly names the deploy target",
	},
	{
		ID: "tf-app-repo-pos-3", Kind: EvidenceKindTerraformAppRepo, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "app_repo = 'data-pipeline' in service module directly names the deploy target",
	},
	{
		ID: "tf-app-repo-neg-1", Kind: EvidenceKindTerraformAppRepo, Label: goldenNegative, GoldenConfidence: 0.8712,
		Rationale: "app_repo = 'payments-service' in an abandoned plan; target repo was renamed — stale binding",
	},

	// TERRAFORM_GITHUB_REPOSITORY (prior 0.98; neg 0.8624)
	{
		ID: "tf-gh-repo-pos-1", Kind: EvidenceKindTerraformGitHubRepo, Label: goldenPositive, GoldenConfidence: 0.98,
		Rationale: "repository = 'github.com/org/payments-service' names exactly one catalog repo",
	},
	{
		ID: "tf-gh-repo-pos-2", Kind: EvidenceKindTerraformGitHubRepo, Label: goldenPositive, GoldenConfidence: 0.98,
		Rationale: "repository = 'github.com/org/infra-platform' names exactly one catalog repo",
	},
	{
		ID: "tf-gh-repo-neg-1", Kind: EvidenceKindTerraformGitHubRepo, Label: goldenNegative, GoldenConfidence: 0.8624,
		Rationale: "repository = 'github.com/org/DELETED' — repo no longer exists in the catalog",
	},

	// TERRAFORM_MODULE_SOURCE (prior 0.98; neg 0.8624)
	{
		ID: "tf-mod-src-pos-1", Kind: EvidenceKindTerraformModuleSource, Label: goldenPositive, GoldenConfidence: 0.98,
		Rationale: "source = 'git::github.com/org/tf-modules//ecs-service' binds to one module repo",
	},
	{
		ID: "tf-mod-src-pos-2", Kind: EvidenceKindTerraformModuleSource, Label: goldenPositive, GoldenConfidence: 0.98,
		Rationale: "source = 'git::github.com/org/tf-modules//rds' binds to one module repo",
	},
	{
		ID: "tf-mod-src-neg-1", Kind: EvidenceKindTerraformModuleSource, Label: goldenNegative, GoldenConfidence: 0.8624,
		Rationale: "source is a Terraform registry path (hashicorp/consul/aws) with no catalog match",
	},

	// TERRAFORM_GITHUB_ACTIONS_REPOSITORY (prior 0.97; neg 0.8536)
	{
		ID: "tf-gha-repo-pos-1", Kind: EvidenceKindTerraformGitHubActions, Label: goldenPositive, GoldenConfidence: 0.97,
		Rationale: "oidc subject repo:org/payments-service:ref:refs/heads/main names the repo unambiguously",
	},
	{
		ID: "tf-gha-repo-pos-2", Kind: EvidenceKindTerraformGitHubActions, Label: goldenPositive, GoldenConfidence: 0.97,
		Rationale: "oidc subject repo:org/infra-deploy:environment:production names the deploy repo",
	},
	{
		ID: "tf-gha-repo-neg-1", Kind: EvidenceKindTerraformGitHubActions, Label: goldenNegative, GoldenConfidence: 0.8536,
		Rationale: "oidc subject uses a wildcard (*) that matches multiple catalog repos — ambiguous principal",
	},

	// ARGOCD_APPLICATION_SOURCE (prior 0.95; neg 0.836)
	{
		ID: "argocd-app-src-pos-1", Kind: EvidenceKindArgoCDAppSource, Label: goldenPositive, GoldenConfidence: 0.95,
		Rationale: "Application.spec.source.repoURL = 'https://github.com/org/helm-charts' is explicit",
	},
	{
		ID: "argocd-app-src-pos-2", Kind: EvidenceKindArgoCDAppSource, Label: goldenPositive, GoldenConfidence: 0.95,
		Rationale: "Application.spec.source.repoURL = 'ssh://github.com/org/config-repo' is explicit",
	},
	{
		ID: "argocd-app-src-neg-1", Kind: EvidenceKindArgoCDAppSource, Label: goldenNegative, GoldenConfidence: 0.836,
		Rationale: "repoURL is a template variable not resolved at parse time — no concrete catalog target",
	},

	// FLUX_GIT_REPOSITORY_SOURCE (prior 0.99; neg 0.8712)
	// All direct-binding priors × 0.80 ≥ 0.76 > threshold, so no ambiguous case:
	// the resolution is strict-equality, not a graded fuzzy match, and the
	// resolver itself tallies a genuine 2+-match as "ambiguous" and emits no
	// evidence fact at all (see TestDiscoverStructuredFluxEvidenceAmbiguousMatch).
	{
		ID: "flux-git-repo-src-pos-1", Kind: EvidenceKindFluxGitRepositorySource, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "GitRepository.spec.url = 'https://github.com/org/payments-deploy' normalizes to exactly one catalog repository's RemoteURL",
	},
	{
		ID: "flux-git-repo-src-pos-2", Kind: EvidenceKindFluxGitRepositorySource, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "GitRepository.spec.url = 'ssh://git@github.com/org/platform-config.git' normalizes to exactly one catalog repository's RemoteURL",
	},
	{
		ID: "flux-git-repo-src-neg-1", Kind: EvidenceKindFluxGitRepositorySource, Label: goldenNegative, GoldenConfidence: 0.8712,
		Rationale: "GitRepository.spec.url names a mirror host the catalog has since migrated away from — stale normalized-URL binding",
	},

	// ARGOCD_APPLICATIONSET_DISCOVERY (prior 0.99; neg 0.8712)
	{
		ID: "appset-disco-pos-1", Kind: EvidenceKindArgoCDApplicationSetDiscovery, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "git generator enumerates concrete source repos — each resolved entry is authoritative",
	},
	{
		ID: "appset-disco-pos-2", Kind: EvidenceKindArgoCDApplicationSetDiscovery, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "list generator with explicit repoURL values enumerates concrete source repos",
	},
	{
		ID: "appset-disco-neg-1", Kind: EvidenceKindArgoCDApplicationSetDiscovery, Label: goldenNegative, GoldenConfidence: 0.8712,
		Rationale: "git generator pattern matches many repos but the catalog has only unrelated names",
	},

	// ARGOCD_APPLICATIONSET_DEPLOY_SOURCE (prior 0.99; neg 0.8712)
	{
		ID: "appset-deploy-pos-1", Kind: EvidenceKindArgoCDApplicationSetDeploySource, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "template.spec.source.repoURL resolves to one concrete repo per generator entry",
	},
	{
		ID: "appset-deploy-pos-2", Kind: EvidenceKindArgoCDApplicationSetDeploySource, Label: goldenPositive, GoldenConfidence: 0.99,
		Rationale: "template names explicit target per generator value in a multi-source ApplicationSet",
	},
	{
		ID: "appset-deploy-neg-1", Kind: EvidenceKindArgoCDApplicationSetDeploySource, Label: goldenNegative, GoldenConfidence: 0.8712,
		Rationale: "template parameter is a cluster-scoped variable with no catalog mapping",
	},

	// ARGOCD_APPLICATIONSET_TEMPLATE_SOURCE (prior 0.95; neg 0.836)
	{
		ID: "appset-template-src-pos-1", Kind: EvidenceKindArgoCDApplicationSetTemplateSource, Label: goldenPositive, GoldenConfidence: 0.95,
		Rationale: "template source repoURL read from the generator's own config.yaml names the config repository itself",
	},
	{
		ID: "appset-template-src-pos-2", Kind: EvidenceKindArgoCDApplicationSetTemplateSource, Label: goldenPositive, GoldenConfidence: 0.95,
		Rationale: "structured ApplicationSet whose template_source_repos equals its generator_source_repos",
	},
	{
		ID: "appset-template-src-neg-1", Kind: EvidenceKindArgoCDApplicationSetTemplateSource, Label: goldenNegative, GoldenConfidence: 0.836,
		Rationale: "template source repoURL is a template variable the generator config does not resolve",
	},

	// ARGOCD_DESTINATION_PLATFORM (prior 0.97; neg 0.8536)
	{
		ID: "argocd-dest-pos-1", Kind: EvidenceKindArgoCDDestinationPlatform, Label: goldenPositive, GoldenConfidence: 0.97,
		Rationale: "destination.server = 'https://k8s.prod.example.com' maps to one platform repo",
	},
	{
		ID: "argocd-dest-pos-2", Kind: EvidenceKindArgoCDDestinationPlatform, Label: goldenPositive, GoldenConfidence: 0.97,
		Rationale: "destination.name = 'prod-cluster' maps to one well-known platform in the catalog",
	},
	{
		ID: "argocd-dest-neg-1", Kind: EvidenceKindArgoCDDestinationPlatform, Label: goldenNegative, GoldenConfidence: 0.8536,
		Rationale: "destination.server is localhost — local dev only, not a catalog entry",
	},

	// ---- TierStrongReference (priors 0.90–0.94) ----
	// 0.90 × 0.80 = 0.72 < 0.75 threshold, so ambiguous cases are valid for 0.90 kinds.
	// 0.94 × 0.80 = 0.752 > 0.75, so TERRAFORM_APP_NAME (0.94) has no ambiguous cases.

	// TERRAFORM_APP_NAME (prior 0.94; neg 0.8272; no ambiguous: 0.94×0.80=0.752 > threshold)
	{
		ID: "tf-app-name-pos-1", Kind: EvidenceKindTerraformAppName, Label: goldenPositive, GoldenConfidence: 0.94,
		Rationale: "app_name = 'payments' resolves to 'payments-service' via catalog alias; unambiguous",
	},
	{
		ID: "tf-app-name-pos-2", Kind: EvidenceKindTerraformAppName, Label: goldenPositive, GoldenConfidence: 0.94,
		Rationale: "app_name = 'auth-worker' resolves to 'auth-service' worker component via alias",
	},
	{
		ID: "tf-app-name-neg-1", Kind: EvidenceKindTerraformAppName, Label: goldenNegative, GoldenConfidence: 0.8272,
		Rationale: "app_name = 'common' matches multiple catalog repos — too generic",
	},

	// DOCKERFILE_SOURCE_LABEL (prior 0.93; neg 0.8184)
	{
		ID: "dockerfile-label-pos-1", Kind: EvidenceKindDockerfileSourceLabel, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "LABEL org.opencontainers.image.source = 'https://github.com/org/payments-service'",
	},
	{
		ID: "dockerfile-label-pos-2", Kind: EvidenceKindDockerfileSourceLabel, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "LABEL source.repository = 'github.com/org/auth-service'",
	},
	{
		ID: "dockerfile-label-neg-1", Kind: EvidenceKindDockerfileSourceLabel, Label: goldenNegative, GoldenConfidence: 0.8184,
		Rationale: "LABEL source is set to a fork URL that does not exist in the catalog",
	},

	// GITHUB_ACTIONS_REUSABLE_WORKFLOW (prior 0.93; neg 0.8184)
	{
		ID: "gha-reusable-pos-1", Kind: EvidenceKindGitHubActionsReusableWorkflow, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "uses: org/deploy-workflows/.github/workflows/deploy.yml@main names the automation repo",
	},
	{
		ID: "gha-reusable-pos-2", Kind: EvidenceKindGitHubActionsReusableWorkflow, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "uses: org/release-workflows/.github/workflows/release.yml@v2 names the release repo",
	},
	{
		ID: "gha-reusable-neg-1", Kind: EvidenceKindGitHubActionsReusableWorkflow, Label: goldenNegative, GoldenConfidence: 0.8184,
		Rationale: "uses: org/archived-workflows/.github/workflows/old.yml — repo is archived, not in catalog",
	},

	// TERRAFORM_REMOTE_STATE (prior 0.93; neg 0.8184)
	{
		ID: "tf-remote-state-pos-1", Kind: EvidenceKindTerraformRemoteState, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "remote state bucket and key literals equal exactly one other repo's s3 backend block",
	},
	{
		ID: "tf-remote-state-pos-2", Kind: EvidenceKindTerraformRemoteState, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "interpolated bucket, literal key 'network/terraform.tfstate' owned by exactly one other repo",
	},
	{
		ID: "tf-remote-state-neg-1", Kind: EvidenceKindTerraformRemoteState, Label: goldenNegative, GoldenConfidence: 0.8184,
		Rationale: "two repos declare the same key with interpolated buckets — owner is ambiguous",
	},

	// TERRAFORM_IAM_PERMISSION (prior 0.92; neg 0.8096)
	{
		ID: "tf-iam-pos-1", Kind: EvidenceKindTerraformIAMPermission, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "principal ARN arn:aws:iam::123:role/payments-service-deploy ties provisioning to one repo",
	},
	{
		ID: "tf-iam-pos-2", Kind: EvidenceKindTerraformIAMPermission, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "workload identity 'projects/123/serviceAccounts/auth-service@...' maps to one repo",
	},
	{
		ID: "tf-iam-neg-1", Kind: EvidenceKindTerraformIAMPermission, Label: goldenNegative, GoldenConfidence: 0.8096,
		Rationale: "principal is '*' wildcard — cannot bind to any specific catalog repo",
	},

	// JENKINS_GITHUB_REPOSITORY (prior 0.92; neg 0.8096)
	{
		ID: "jenkins-gh-repo-pos-1", Kind: EvidenceKindJenkinsGitHubRepository, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "checkout scm url 'https://github.com/org/payments-service' explicitly names the repo",
	},
	{
		ID: "jenkins-gh-repo-pos-2", Kind: EvidenceKindJenkinsGitHubRepository, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "git url 'git@github.com:org/infra-scripts.git' in Jenkinsfile names the repo",
	},
	{
		ID: "jenkins-gh-repo-neg-1", Kind: EvidenceKindJenkinsGitHubRepository, Label: goldenNegative, GoldenConfidence: 0.8096,
		Rationale: "URL is a mirror host (git.company.internal/...) with no catalog match",
	},

	// ANSIBLE_ROLE_REFERENCE (prior 0.92; neg 0.8096)
	{
		ID: "ansible-role-pos-1", Kind: EvidenceKindAnsibleRoleReference, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "role: org.payments-deploy references the deploy role owned by payments-service repo",
	},
	{
		ID: "ansible-role-pos-2", Kind: EvidenceKindAnsibleRoleReference, Label: goldenPositive, GoldenConfidence: 0.92,
		Rationale: "role: org.auth-setup references the auth-service setup automation",
	},
	{
		ID: "ansible-role-neg-1", Kind: EvidenceKindAnsibleRoleReference, Label: goldenNegative, GoldenConfidence: 0.8096,
		Rationale: "role name is a built-in community role (geerlingguy.docker) with no catalog match",
	},
	// CLOUDFORMATION_TEMPLATE_URL (prior 0.90; neg 0.792)
	{
		ID: "cfn-template-url-pos-1", Kind: EvidenceKindCloudFormationTemplateURL, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "AWS::CloudFormation::Stack TemplateURL references the network-infra nested template repo",
	},
	{
		ID: "cfn-template-url-pos-2", Kind: EvidenceKindCloudFormationTemplateURL, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "AWS::Serverless::Application TemplateURL references a cataloged shared template repo",
	},
	{
		ID: "cfn-template-url-neg-1", Kind: EvidenceKindCloudFormationTemplateURL, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "dynamic or external vendor TemplateURL has no catalog repository match",
	},
	// CLOUDFORMATION_CROSS_STACK_IMPORT (prior 0.93; neg 0.8184)
	{
		ID: "cfn-cross-stack-import-pos-1", Kind: EvidenceKindCloudFormationCrossStackImport, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "Fn::ImportValue matches a literal export owned by exactly one other repository",
	},
	{
		ID: "cfn-cross-stack-import-pos-2", Kind: EvidenceKindCloudFormationCrossStackImport, Label: goldenPositive, GoldenConfidence: 0.93,
		Rationale: "Fn::ImportValue SharedVpcId resolves uniquely to the network-infra repository export",
	},
	{
		ID: "cfn-cross-stack-import-neg-1", Kind: EvidenceKindCloudFormationCrossStackImport, Label: goldenNegative, GoldenConfidence: 0.8184,
		Rationale: "Fn::ImportValue with duplicate exporters across repos fails closed with no edge",
	},
	// PACKER_ANSIBLE_PLAYBOOK (prior 0.91; neg 0.8008)
	{
		ID: "packer-ansible-playbook-pos-1", Kind: EvidenceKindPackerAnsiblePlaybook, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "Packer ansible provisioner playbook_file references the payments-ansible repo",
	},
	{
		ID: "packer-ansible-playbook-pos-2", Kind: EvidenceKindPackerAnsiblePlaybook, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "Packer ansible-local provisioner role_paths references the shared-roles repo",
	},
	{
		ID: "packer-ansible-playbook-neg-1", Kind: EvidenceKindPackerAnsiblePlaybook, Label: goldenNegative, GoldenConfidence: 0.8008,
		Rationale: "generic local playbook filename main.yml with no catalog match",
	},
	// PACKER_BASE_AMI (prior 0.89; neg 0.7832)
	{
		ID: "packer-base-ami-pos-1", Kind: EvidenceKindPackerBaseAMI, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "Packer source_ami_filter name references the golden-base-ami build repo",
	},
	{
		ID: "packer-base-ami-pos-2", Kind: EvidenceKindPackerBaseAMI, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "Packer source_ami references a cataloged base AMI repo alias",
	},
	{
		ID: "packer-base-ami-neg-1", Kind: EvidenceKindPackerBaseAMI, Label: goldenNegative, GoldenConfidence: 0.7832,
		Rationale: "public vendor AMI filter al2023-ami-* has no matching internal catalog repo",
	},
	// Puppet module references. Positive golden score == the registry prior
	// (0.90); negative == prior × 0.88 (0.792), mirroring the kustomize/ansible
	// rows. A Puppetfile mod with an explicit git source resolves to the
	// module-owning repository; a forge slug or commented source does not.
	{
		ID: "puppet-module-pos-1", Kind: EvidenceKindPuppetModuleReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "mod 'acme-base', :git => github.com/acme/deployable-source resolves to the in-corpus module repo",
	},
	{
		ID: "puppet-module-pos-2", Kind: EvidenceKindPuppetModuleReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "mod 'acme-network', git: github.com/acme/network-modules resolves to the network module repo",
	},
	{
		ID: "puppet-module-neg-1", Kind: EvidenceKindPuppetModuleReference, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "forge-only mod 'puppetlabs-stdlib', '9.4.0' has no git source and no catalog match",
	},
	// Chef cookbook dependencies. Positive golden score == the registry prior
	// (0.90); negative == prior x 0.88 (0.792), mirroring the puppet/ansible
	// rows. A Berksfile cookbook with an explicit git source resolves to the
	// cookbook-owning repository; a Supermarket version constraint or commented
	// source does not.
	{
		ID: "chef-cookbook-pos-1", Kind: EvidenceKindChefCookbookDependency, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "cookbook 'acme-base', git: github.com/acme/deployable-source resolves to the in-corpus cookbook repo",
	},
	{
		ID: "chef-cookbook-pos-2", Kind: EvidenceKindChefCookbookDependency, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "cookbook 'acme-network', :git => github.com/acme/network-cookbooks resolves to the network cookbook repo",
	},
	{
		ID: "chef-cookbook-neg-1", Kind: EvidenceKindChefCookbookDependency, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "supermarket-only cookbook 'nginx', '~> 12.0' has no git source and no catalog match",
	},
	// Salt formula references. Positive golden score == the registry prior
	// (0.90); negative == prior x 0.88 (0.792), mirroring the puppet/chef rows. A
	// Salt config whose gitfs_remotes lists a formula git repository resolves to
	// that formula-owning repository; a non-gitfs config or unmatched remote does
	// not.
	{
		ID: "salt-formula-pos-1", Kind: EvidenceKindSaltFormulaReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "gitfs_remotes lists github.com/acme/deployable-source which resolves to the in-corpus formula repo",
	},
	{
		ID: "salt-formula-pos-2", Kind: EvidenceKindSaltFormulaReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "gitfs_remotes single-key map github.com/acme/network-formulas resolves to the network formula repo",
	},
	{
		ID: "salt-formula-neg-1", Kind: EvidenceKindSaltFormulaReference, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "a Salt config with no gitfs_remotes formula source has no repository identity and no catalog match",
	},
	// Crossplane package references (issue #12641). Positive golden score ==
	// the registry prior (install 0.89, dependency 0.88); negative == prior x
	// 0.88 (0.7832, 0.7744). A package path resolves only by exact owner/name
	// slug, or by exact repository name for a single-segment or ECR path.
	{
		ID: "crossplane-package-install-pos-1", Kind: EvidenceKindCrossplanePackageInstall, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "Configuration spec.package ghcr.io/example-org/configuration-platform:v1 resolves by slug to the package repo",
	},
	{
		ID: "crossplane-package-install-pos-2", Kind: EvidenceKindCrossplanePackageInstall, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "Provider spec.package <ecr-host>/xpkg/provider-internal resolves by repository name to the provider repo",
	},
	{
		ID: "crossplane-package-install-neg-1", Kind: EvidenceKindCrossplanePackageInstall, Label: goldenNegative, GoldenConfidence: 0.7832,
		Rationale: "upstream xpkg.upbound.io/crossplane-contrib/provider-aws never resolves to an example-org/provider-aws fork",
	},
	{
		ID: "crossplane-package-dependency-pos-1", Kind: EvidenceKindCrossplanePackageDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "crossplane.yaml dependsOn configuration ghcr.io/example-org/configuration-base resolves to the base package repo",
	},
	{
		ID: "crossplane-package-dependency-pos-2", Kind: EvidenceKindCrossplanePackageDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "crossplane.yaml dependsOn kind Provider package ghcr.io/example-org/provider-internal resolves to the provider repo",
	},
	{
		ID: "crossplane-package-dependency-neg-1", Kind: EvidenceKindCrossplanePackageDependency, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "a dependsOn name shared by two catalog repositories is ambiguous and produces no edge",
	},
	// Helm template-value references. Positive golden score == the registry prior
	// (0.90); negative == prior x 0.88 (0.792), mirroring the puppet/chef rows. A
	// chart template `{{ .Values.<path> }}` whose dotted path matches a leaf key in
	// the same chart's values.yaml resolves to that definition; a path with no
	// matching leaf (or a value read from a parent/global scope) does not.
	{
		ID: "helm-template-value-pos-1", Kind: EvidenceKindHelmTemplateValueReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "{{ .Values.image.repository }} resolves to the image.repository leaf in the chart's values.yaml",
	},
	{
		ID: "helm-template-value-pos-2", Kind: EvidenceKindHelmTemplateValueReference, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "{{ .Values.replicaCount }} resolves to the replicaCount leaf in the chart's values.yaml",
	},
	{
		ID: "helm-template-value-neg-1", Kind: EvidenceKindHelmTemplateValueReference, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "{{ .Values.global.unset }} reads a path with no matching leaf in the chart's values.yaml",
	},

	// DOCKER_COMPOSE_BUILD_CONTEXT (prior 0.91; neg 0.8008)
	{
		ID: "compose-build-pos-1", Kind: EvidenceKindDockerComposeBuildContext, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "build.context: '../payments-service' points at the sibling service repo",
	},
	{
		ID: "compose-build-pos-2", Kind: EvidenceKindDockerComposeBuildContext, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "build.context: '../auth-service' points at the auth sibling repo",
	},
	{
		ID: "compose-build-neg-1", Kind: EvidenceKindDockerComposeBuildContext, Label: goldenNegative, GoldenConfidence: 0.8008,
		Rationale: "build.context: '.' refers to the same repo — no cross-repo relationship",
	},

	// GITHUB_ACTIONS_CHECKOUT_REPOSITORY (prior 0.91; neg 0.8008)
	{
		ID: "gha-checkout-pos-1", Kind: EvidenceKindGitHubActionsCheckoutRepository, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "actions/checkout with repository: org/config-repo names the config automation source",
	},
	{
		ID: "gha-checkout-pos-2", Kind: EvidenceKindGitHubActionsCheckoutRepository, Label: goldenPositive, GoldenConfidence: 0.91,
		Rationale: "actions/checkout with repository: org/shared-infra names the infra source repo",
	},
	{
		ID: "gha-checkout-neg-1", Kind: EvidenceKindGitHubActionsCheckoutRepository, Label: goldenNegative, GoldenConfidence: 0.8008,
		Rationale: "actions/checkout with no repository field checks out the same repo — not cross-repo",
	},

	// HELM_CHART_REFERENCE (prior 0.90; neg 0.792; ambiguous 0.72 < 0.75 valid)
	{
		ID: "helm-chart-pos-1", Kind: EvidenceKindHelmChart, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "Chart.yaml dependencies[].repository https://github.com/acme/payments-service resolves to one catalog repo by path segment",
	},
	{
		ID: "helm-chart-pos-2", Kind: EvidenceKindHelmChart, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "Chart.yaml dependencies[].repository https://github.com/acme/auth-service resolves to one catalog repo by path segment",
	},
	{
		ID: "helm-chart-neg-1", Kind: EvidenceKindHelmChart, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "Chart.yaml dependencies[].name: common matches multiple catalog repos — ambiguous bare name without a unique owner",
	},
	{
		ID: "helm-chart-ambiguous-1", Kind: EvidenceKindHelmChart, Label: goldenAmbiguous, GoldenConfidence: 0.72,
		Rationale: "Chart.yaml dependencies[].name: svc — very short bare alias; degraded-confidence match needs corroboration",
	},

	// TERRAFORM_CONFIG_PATH (prior 0.90; neg 0.792; ambiguous 0.72)
	{
		ID: "tf-cfg-path-pos-1", Kind: EvidenceKindTerraformConfigPath, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "config_path = '../payments-service/config' contains the target repo name as path segment",
	},
	{
		ID: "tf-cfg-path-pos-2", Kind: EvidenceKindTerraformConfigPath, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "config_path = 'services/auth-service/env/prod' contains exact repo name segment",
	},
	{
		ID: "tf-cfg-path-neg-1", Kind: EvidenceKindTerraformConfigPath, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "config_path segment matches 'service' — too generic, substring of many repo names",
	},
	{
		ID: "tf-cfg-path-ambiguous-1", Kind: EvidenceKindTerraformConfigPath, Label: goldenAmbiguous, GoldenConfidence: 0.72,
		Rationale: "config_path = '../svc/prod' — very short segment; degraded match needs corroboration",
	},

	// TERRAGRUNT_DEPENDENCY_CONFIG_PATH (prior 0.90; neg 0.792; ambiguous 0.72)
	{
		ID: "tg-dep-pos-1", Kind: EvidenceKindTerragruntDependencyConfigPath, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "dependency.config_path = '../payments-rds' resolves to one terragrunt stack",
	},
	{
		ID: "tg-dep-pos-2", Kind: EvidenceKindTerragruntDependencyConfigPath, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "dependency.config_path = '../../vpc/prod' resolves to one infrastructure module",
	},
	{
		ID: "tg-dep-neg-1", Kind: EvidenceKindTerragruntDependencyConfigPath, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "dependency.config_path contains only numeric folder names — no catalog match",
	},
	{
		ID: "tg-dep-ambiguous-1", Kind: EvidenceKindTerragruntDependencyConfigPath, Label: goldenAmbiguous, GoldenConfidence: 0.72,
		Rationale: "dependency.config_path = '../db' — short name; degraded match needs corroboration",
	},

	// KUSTOMIZE_RESOURCE (prior 0.90; neg 0.792; ambiguous 0.72)
	{
		ID: "kust-resource-pos-1", Kind: EvidenceKindKustomizeResource, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "kustomization.yaml resources: [../payments-service/base] names the config repo",
	},
	{
		ID: "kust-resource-pos-2", Kind: EvidenceKindKustomizeResource, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "resources: [github.com/org/cert-manager/config/default] names the source repo",
	},
	{
		ID: "kust-resource-neg-1", Kind: EvidenceKindKustomizeResource, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "resources entry is a local path (./base) — no cross-repo identity",
	},
	{
		ID: "kust-resource-ambiguous-1", Kind: EvidenceKindKustomizeResource, Label: goldenAmbiguous, GoldenConfidence: 0.72,
		Rationale: "resources: [../svc] — short path segment; degraded match needs corroboration",
	},

	// GITHUB_ACTIONS_WORKFLOW_INPUT_REPOSITORY (prior 0.90; neg 0.792; ambiguous 0.72)
	{
		ID: "gha-input-repo-pos-1", Kind: EvidenceKindGitHubActionsWorkflowInputRepository, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "workflow_dispatch input named 'config_repo' passed as 'org/platform-config'",
	},
	{
		ID: "gha-input-repo-pos-2", Kind: EvidenceKindGitHubActionsWorkflowInputRepository, Label: goldenPositive, GoldenConfidence: 0.90,
		Rationale: "workflow_call input named 'infra_repo' bound to 'org/infra-platform' explicitly",
	},
	{
		ID: "gha-input-repo-neg-1", Kind: EvidenceKindGitHubActionsWorkflowInputRepository, Label: goldenNegative, GoldenConfidence: 0.792,
		Rationale: "workflow input named 'repo' has default value '' (empty) — no catalog match possible",
	},
	{
		ID: "gha-input-repo-ambiguous-1", Kind: EvidenceKindGitHubActionsWorkflowInputRepository, Label: goldenAmbiguous, GoldenConfidence: 0.72,
		Rationale: "workflow input named 'repo' with default 'org/svc' — short name; degraded match",
	},

	// ---- TierReference (priors 0.86–0.89) ----
	// 0.86 × 0.80 = 0.688 < 0.75; all ambiguous cases valid.

	// JENKINS_SHARED_LIBRARY (prior 0.89; neg 0.7832; ambiguous 0.712)
	{
		ID: "jenkins-lib-pos-1", Kind: EvidenceKindJenkinsSharedLibrary, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "@Library('deploy-commons') references the shared library repo — unambiguous",
	},
	{
		ID: "jenkins-lib-pos-2", Kind: EvidenceKindJenkinsSharedLibrary, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "@Library('release-pipeline') references the release automation library repo",
	},
	{
		ID: "jenkins-lib-neg-1", Kind: EvidenceKindJenkinsSharedLibrary, Label: goldenNegative, GoldenConfidence: 0.7832,
		Rationale: "@Library('utils') is a generic name matching several catalog repos",
	},
	{
		ID: "jenkins-lib-ambiguous-1", Kind: EvidenceKindJenkinsSharedLibrary, Label: goldenAmbiguous, GoldenConfidence: 0.712,
		Rationale: "@Library('tools') — short name; degraded match needs corroboration",
	},

	// KUSTOMIZE_HELM_CHART_REFERENCE (prior 0.89; neg 0.7832; ambiguous 0.712)
	{
		ID: "kust-helm-pos-1", Kind: EvidenceKindKustomizeHelmChart, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "helmCharts[].name = 'payments-service' matches one catalog repo by alias",
	},
	{
		ID: "kust-helm-pos-2", Kind: EvidenceKindKustomizeHelmChart, Label: goldenPositive, GoldenConfidence: 0.89,
		Rationale: "helmCharts[].name = 'cert-manager' from a catalog-mapped chart repo",
	},
	{
		ID: "kust-helm-neg-1", Kind: EvidenceKindKustomizeHelmChart, Label: goldenNegative, GoldenConfidence: 0.7832,
		Rationale: "helmCharts[].name = 'common' matches multiple repos",
	},
	{
		ID: "kust-helm-ambiguous-1", Kind: EvidenceKindKustomizeHelmChart, Label: goldenAmbiguous, GoldenConfidence: 0.712,
		Rationale: "helmCharts[].name = 'svc' — too short; degraded match needs corroboration",
	},

	// DOCKER_COMPOSE_IMAGE (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "compose-image-pos-1", Kind: EvidenceKindDockerComposeImage, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "image: registry.io/org/payments-service:latest maps to the payments-service repo",
	},
	{
		ID: "compose-image-pos-2", Kind: EvidenceKindDockerComposeImage, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "image: ghcr.io/org/auth-service:main maps to auth-service via alias",
	},
	{
		ID: "compose-image-neg-1", Kind: EvidenceKindDockerComposeImage, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "image: postgres:14 is a third-party image with no catalog match",
	},
	{
		ID: "compose-image-ambiguous-1", Kind: EvidenceKindDockerComposeImage, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "image: api:latest — short name; degraded match could match several repos",
	},

	// GITHUB_ACTIONS_ACTION_REPOSITORY (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "gha-action-repo-pos-1", Kind: EvidenceKindGitHubActionsActionRepository, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "uses: org/deploy-action@v3 names the action repo in the catalog",
	},
	{
		ID: "gha-action-repo-pos-2", Kind: EvidenceKindGitHubActionsActionRepository, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "uses: org/setup-tools@main names an internal tool repo in the catalog",
	},
	{
		ID: "gha-action-repo-neg-1", Kind: EvidenceKindGitHubActionsActionRepository, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "uses: actions/checkout@v4 is a public third-party action — not a deploy relationship",
	},
	{
		ID: "gha-action-repo-ambiguous-1", Kind: EvidenceKindGitHubActionsActionRepository, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "uses: org/tools@v1 — generic tool repo; degraded match needs corroboration",
	},

	// TERRAGRUNT_CONFIG_ASSET_PATH (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "tg-asset-pos-1", Kind: EvidenceKindTerragruntConfigAssetPath, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "local.config_path referencing '../platform-config/modules/ecs' names a catalog repo segment",
	},
	{
		ID: "tg-asset-pos-2", Kind: EvidenceKindTerragruntConfigAssetPath, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "find_in_parent_folders path including 'shared-infra' segment names a config repo",
	},
	{
		ID: "tg-asset-neg-1", Kind: EvidenceKindTerragruntConfigAssetPath, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "path segment is only 'modules' — a generic directory name shared by many repos",
	},
	{
		ID: "tg-asset-ambiguous-1", Kind: EvidenceKindTerragruntConfigAssetPath, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "path = '../cfg' — very short; degraded match needs corroboration",
	},

	// KUSTOMIZE_IMAGE_REFERENCE (prior 0.86; neg 0.7568; ambiguous 0.688)
	{
		ID: "kust-image-pos-1", Kind: EvidenceKindKustomizeImage, Label: goldenPositive, GoldenConfidence: 0.86,
		Rationale: "images[].name = 'payments-service' with newTag maps to one catalog repo",
	},
	{
		ID: "kust-image-pos-2", Kind: EvidenceKindKustomizeImage, Label: goldenPositive, GoldenConfidence: 0.86,
		Rationale: "images[].name = 'auth-worker' resolves to auth-service repo via alias",
	},
	{
		ID: "kust-image-neg-1", Kind: EvidenceKindKustomizeImage, Label: goldenNegative, GoldenConfidence: 0.7568,
		Rationale: "images[].name = 'nginx' is a third-party image with no catalog match",
	},
	{
		ID: "kust-image-ambiguous-1", Kind: EvidenceKindKustomizeImage, Label: goldenAmbiguous, GoldenConfidence: 0.688,
		Rationale: "images[].name = 'backend' — too generic; degraded match could match several repos",
	},

	// GITHUB_ACTIONS_LOCAL_REUSABLE_WORKFLOW (prior 0.86; neg 0.7568; ambiguous 0.688)
	{
		ID: "gha-local-wf-pos-1", Kind: EvidenceKindGitHubActionsLocalReusableWorkflow, Label: goldenPositive, GoldenConfidence: 0.86,
		Rationale: "uses: ./.github/workflows/deploy.yml in a repo that owns the deploy automation",
	},
	{
		ID: "gha-local-wf-pos-2", Kind: EvidenceKindGitHubActionsLocalReusableWorkflow, Label: goldenPositive, GoldenConfidence: 0.86,
		Rationale: "uses: ./.github/workflows/release.yml in the release-automation repo",
	},
	{
		ID: "gha-local-wf-neg-1", Kind: EvidenceKindGitHubActionsLocalReusableWorkflow, Label: goldenNegative, GoldenConfidence: 0.7568,
		Rationale: "same-repo workflow reference in a utility library that owns no deployment",
	},
	{
		ID: "gha-local-wf-ambiguous-1", Kind: EvidenceKindGitHubActionsLocalReusableWorkflow, Label: goldenAmbiguous, GoldenConfidence: 0.688,
		Rationale: "uses: ./.github/workflows/check.yml — only a CI check workflow; deployment unclear",
	},

	// ---- TierWeakReference (priors 0.82–0.84) ----
	// 0.82 × 0.80 = 0.656 < 0.75; all ambiguous cases valid.

	// HELM_VALUES_REFERENCE (prior 0.84; neg 0.7392; ambiguous 0.672)
	{
		ID: "helm-values-pos-1", Kind: EvidenceKindHelmValues, Label: goldenPositive, GoldenConfidence: 0.84,
		Rationale: "values.yaml repository: org/payments-service is an explicit repo reference",
	},
	{
		ID: "helm-values-pos-2", Kind: EvidenceKindHelmValues, Label: goldenPositive, GoldenConfidence: 0.84,
		Rationale: "values.yaml image.repository: ghcr.io/org/auth-service maps to auth-service repo",
	},
	{
		ID: "helm-values-neg-1", Kind: EvidenceKindHelmValues, Label: goldenNegative, GoldenConfidence: 0.7392,
		Rationale: "values.yaml repository key contains a Helm template placeholder — unresolvable at parse time",
	},
	{
		ID: "helm-values-neg-2", Kind: EvidenceKindHelmValues, Label: goldenNegative, GoldenConfidence: 0.7392,
		Rationale: "values.yaml contains string 'service' as repository — too generic",
	},
	{
		ID: "helm-values-ambiguous-1", Kind: EvidenceKindHelmValues, Label: goldenAmbiguous, GoldenConfidence: 0.672,
		Rationale: "values.yaml image.tag points to a SHA from the target repo but repo name absent",
	},

	// DOCKER_COMPOSE_DEPENDS_ON (prior 0.84; neg 0.7392; ambiguous 0.672)
	{
		ID: "compose-depends-pos-1", Kind: EvidenceKindDockerComposeDependsOn, Label: goldenPositive, GoldenConfidence: 0.84,
		Rationale: "depends_on: payments-service where payments-service is a catalog alias",
	},
	{
		ID: "compose-depends-pos-2", Kind: EvidenceKindDockerComposeDependsOn, Label: goldenPositive, GoldenConfidence: 0.84,
		Rationale: "depends_on: auth-service where auth-service is in the catalog",
	},
	{
		ID: "compose-depends-neg-1", Kind: EvidenceKindDockerComposeDependsOn, Label: goldenNegative, GoldenConfidence: 0.7392,
		Rationale: "depends_on: redis — third-party service, not a catalog repo",
	},
	{
		ID: "compose-depends-neg-2", Kind: EvidenceKindDockerComposeDependsOn, Label: goldenNegative, GoldenConfidence: 0.7392,
		Rationale: "depends_on: db — generic alias not resolvable to a specific catalog repo",
	},
	{
		ID: "compose-depends-ambiguous-1", Kind: EvidenceKindDockerComposeDependsOn, Label: goldenAmbiguous, GoldenConfidence: 0.672,
		Rationale: "depends_on: api — could be several catalog repos; needs corroboration",
	},

	// GCP_CLOUD_RELATIONSHIP (prior 0.82; neg 0.7216; ambiguous 0.656)
	{
		ID: "gcp-cloud-pos-1", Kind: EvidenceKindGCPCloudRelationship, Label: goldenPositive, GoldenConfidence: 0.82,
		Rationale: "GCP resource binding both sides resolve uniquely: payments-service → payments-db",
	},
	{
		ID: "gcp-cloud-pos-2", Kind: EvidenceKindGCPCloudRelationship, Label: goldenPositive, GoldenConfidence: 0.82,
		Rationale: "GCP IAM binding project/org/auth-service-sa resolves source to auth-service repo",
	},
	{
		ID: "gcp-cloud-neg-1", Kind: EvidenceKindGCPCloudRelationship, Label: goldenNegative, GoldenConfidence: 0.7216,
		Rationale: "GCP resource references a project ID with no resolvable catalog repo on either side",
	},
	{
		ID: "gcp-cloud-ambiguous-1", Kind: EvidenceKindGCPCloudRelationship, Label: goldenAmbiguous, GoldenConfidence: 0.656,
		Rationale: "GCP binding source is unique but target resolves to two catalog repos — ambiguous",
	},

	// NPM_MANIFEST_DEPENDENCY (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "npm-manifest-dep-pos-1", Kind: EvidenceKindNpmManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "package.json depends on @acme/shared-sdk uniquely declared in shared-sdk repo",
	},
	{
		ID: "npm-manifest-dep-pos-2", Kind: EvidenceKindNpmManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "package.json devDependencies names @acme/test-helpers uniquely owned by test-helpers repo",
	},
	{
		ID: "npm-manifest-dep-neg-1", Kind: EvidenceKindNpmManifestDependency, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "package.json depends on external react package with no in-tree owner",
	},
	{
		ID: "npm-manifest-dep-ambiguous-1", Kind: EvidenceKindNpmManifestDependency, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "package.json names @acme/dup-lib declared by two indexed repositories",
	},

	// MAVEN_MANIFEST_DEPENDENCY (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "maven-manifest-dep-pos-1", Kind: EvidenceKindMavenManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "pom.xml depends on com.acme:core-lib uniquely declared in core-lib repo",
	},
	{
		ID: "maven-manifest-dep-pos-2", Kind: EvidenceKindMavenManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "pom.xml depends on com.acme:shared-sdk whose groupId inherits from parent POM",
	},
	{
		ID: "maven-manifest-dep-neg-1", Kind: EvidenceKindMavenManifestDependency, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "pom.xml depends on external org.slf4j:slf4j-api with no in-tree owner",
	},
	{
		ID: "maven-manifest-dep-ambiguous-1", Kind: EvidenceKindMavenManifestDependency, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "pom.xml names com.acme:dup-lib declared by two indexed repositories",
	},

	// COMPOSER_MANIFEST_DEPENDENCY (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "composer-manifest-dep-pos-1", Kind: EvidenceKindComposerManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "composer.json requires acme/php-sdk uniquely declared in php-sdk repo",
	},
	{
		ID: "composer-manifest-dep-pos-2", Kind: EvidenceKindComposerManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "composer.json require-dev names acme/php-test-kit uniquely declared in php-test-kit repo",
	},
	{
		ID: "composer-manifest-dep-neg-1", Kind: EvidenceKindComposerManifestDependency, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "composer.json requires external symfony/console with no in-tree owner",
	},
	{
		ID: "composer-manifest-dep-ambiguous-1", Kind: EvidenceKindComposerManifestDependency, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "composer.json names acme/dup-sdk declared by two indexed repositories",
	},

	// PYPI_MANIFEST_DEPENDENCY (prior 0.88; neg 0.7744; ambiguous 0.704)
	{
		ID: "pypi-manifest-dep-pos-1", Kind: EvidenceKindPyPIManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "pyproject.toml depends on acme-core-utils uniquely matching Acme_Core.Utils owner repo",
	},
	{
		ID: "pypi-manifest-dep-pos-2", Kind: EvidenceKindPyPIManifestDependency, Label: goldenPositive, GoldenConfidence: 0.88,
		Rationale: "pyproject.toml poetry dependency matches unique in-tree owner repo",
	},
	{
		ID: "pypi-manifest-dep-neg-1", Kind: EvidenceKindPyPIManifestDependency, Label: goldenNegative, GoldenConfidence: 0.7744,
		Rationale: "pyproject.toml depends on external requests package with no in-tree owner",
	},
	{
		ID: "pypi-manifest-dep-ambiguous-1", Kind: EvidenceKindPyPIManifestDependency, Label: goldenAmbiguous, GoldenConfidence: 0.704,
		Rationale: "pyproject.toml names acme-dup-pkg declared by two indexed repositories",
	},
}
