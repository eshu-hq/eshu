// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestFacadeForwardersAndProofQueriesContract(t *testing.T) {
	t.Parallel()

	if ProofStoredFindingsQuery() != writer.ListStoredSupplyChainImpactFindingsQuery {
		t.Fatalf("ProofStoredFindingsQuery mismatch")
	}
	if ProofRecoveryCVEIDsQuery() != writer.ListSupplyChainImpactCVEIDsQuery {
		t.Fatalf("ProofRecoveryCVEIDsQuery mismatch")
	}
	if ProofRecoveryGroupIDsQuery() != writer.ListSupplyChainImpactGroupIDsQuery {
		t.Fatalf("ProofRecoveryGroupIDsQuery mismatch")
	}
	if ProofRecoveryCVEIDsFactsLegQuery() != writer.ListSupplyChainImpactCVEIDsFactsLegQuery {
		t.Fatalf("ProofRecoveryCVEIDsFactsLegQuery mismatch")
	}
	if ProofRecoveryGroupIDsFactsLegQuery() != writer.ListSupplyChainImpactGroupIDsFactsLegQuery {
		t.Fatalf("ProofRecoveryGroupIDsFactsLegQuery mismatch")
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if !ValidDetectionProfile(string(DetectionProfilePrecise)) || ValidDetectionProfile("bogus_profile") {
		t.Fatalf("ValidDetectionProfile unexpected result")
	}
	if got := InstalledOSPackageSourceKey("pkg:deb/debian/libssl3@3.0.11", "openssl"); got != "pkg:deb/debian/openssl" {
		t.Fatalf("InstalledOSPackageSourceKey = %q, want pkg:deb/debian/openssl", got)
	}
	waitErr := sbomAttachmentInFlightError{scopeID: "scope-a", generationID: "gen-a"}
	if !strings.Contains(waitErr.Error(), "scope-a") || !waitErr.Retryable() || !waitErr.ExpectedWait() || waitErr.FailureClass() != SBOMAttachmentNotReadyFailureClass {
		t.Fatalf("sbomAttachmentInFlightError contract mismatch: %q", waitErr.Error())
	}
	if _, ok := ParsePublishInstant("2026-06-01T12:00:00Z"); !ok {
		t.Fatalf("ParsePublishInstant rejected valid RFC3339 timestamp")
	}
	if _, ok := ParsePublishInstant("not-a-timestamp"); ok {
		t.Fatalf("ParsePublishInstant accepted malformed timestamp")
	}

	carry := ClassifyEnrichmentCarrySample("epss", "CVE-2026-0001", now.Add(-time.Minute), now, now)
	if carry == (EnrichmentCarryVerdict{}) {
		t.Fatalf("ClassifyEnrichmentCarrySample returned zero verdict")
	}
	enrichmentBudget := EnrichmentLatencyBudgetForSource("epss")
	_ = EvaluateEnrichmentLatencyBucket(enrichmentBudget, EnrichmentLatencyBucketStats{Samples: 1})

	pubBudget := PublishLatencyBudgetForSource("nvd")
	if pubBudget.Source == "" {
		t.Fatalf("PublishLatencyBudgetForSource(nvd) returned empty source")
	}
	_ = ClassifyPublishCohortSample("nvd", now.Add(-time.Hour), now)
	_ = ClassifyPublishCohortSampleWithModified("nvd", "2026-06-01T11:30:00Z", now.Add(-time.Hour), now)
	_ = ClassifyPublishCohortSampleWithImpactStatus("nvd", "2026-06-01T11:30:00Z", string(SupplyChainImpactAffectedExact), now.Add(-time.Hour), now)
	_ = EvaluatePublishLatencyCohort("nvd", 10, 10, 0, time.Minute, 2*time.Minute)

	if len(DigestExcludedPayloadKeys()) == 0 {
		t.Fatalf("DigestExcludedPayloadKeys returned empty list")
	}
	if len(HolderKeyRanges()) == 0 {
		t.Fatalf("HolderKeyRanges returned empty list")
	}
	hidden := SupplyChainSuppressionHiddenStates()
	if len(SupplyChainSuppressionStates()) == 0 || len(hidden) == 0 {
		t.Fatalf("SupplyChainSuppressionStates returned empty list")
	}
	if !SupplyChainSuppressionStateIsHidden(hidden[0]) || SupplyChainSuppressionStateIsHidden(SupplyChainSuppressionState("active")) {
		t.Fatalf("SupplyChainSuppressionStateIsHidden contract mismatch")
	}

	env, err := DecodeTypedFileEnvelope([]byte(`{"repo_id":"repo-1","relative_path":"a.py"}`), "f-1", "scope-1", false)
	if err != nil || env.FactID != "f-1" {
		t.Fatalf("DecodeTypedFileEnvelope = (%+v, %v)", env, err)
	}
	ids := AppendEvidenceFactIDs(nil, env)
	if !slices.Equal(ids, []string{"f-1"}) {
		t.Fatalf("AppendEvidenceFactIDs = %v, want [f-1]", ids)
	}
	fold := NewFileReachabilityFold([]facts.Envelope{env})
	if fold == nil {
		t.Fatalf("NewFileReachabilityFold returned nil")
	}

	if IntentCarriesFanOutDebt(reducercontract.Intent{}) {
		t.Fatalf("empty intent should not carry fan-out debt")
	}
	if len(ScopedPassCVEIDs(reducercontract.Intent{})) != 0 {
		t.Fatalf("empty intent should have no scoped pass CVEs")
	}
	if !slices.Equal(CapFanOutStampCVEIDs([]string{"CVE-2026-1"}), []string{"CVE-2026-1"}) {
		t.Fatalf("CapFanOutStampCVEIDs mismatch")
	}
	if raw, err := FanOutStampJSON(FanOutOrigin{SourceScopeID: "s1"}); err != nil || len(raw) == 0 {
		t.Fatalf("FanOutStampJSON = (%s, %v)", raw, err)
	}
	retryErr := RetryableFanOutError(errors.New("boom"))
	if retryErr == nil {
		t.Fatalf("RetryableFanOutError returned nil")
	}

	if IsAssetDirtyTriggerScope("git://repo") == IsAssetDirtyTriggerScope("") {
		_ = ResolveAssetOwnerScopeID("git://repo", "repo-1")
	}
	if IsNonDerivedScannerWorkerScope("image://derived/sha256:abc") {
		t.Fatalf("derived image scope must not classify as non-derived scanner worker")
	}
	_ = IsSuppressionInvalidationScope("policy://global")
	_, _ = ExtractAssetKeys([]facts.Envelope{env})
	_, _, _ = ExtractVulnCatalogKeys(nil)
	_ = ExtractVulnInvalidationCVEIDs(nil)

	if raw, err := MarshalImpactPublicationSetDocument(ProtectedScanImpactPublicationSet{}); err != nil || len(raw) == 0 {
		t.Fatalf("MarshalImpactPublicationSetDocument = (%s, %v)", raw, err)
	}
	if claims := FirstSeenClaimsForRows([]factwrite.VersionedRow{}, nil); len(claims) != 0 {
		t.Fatalf("FirstSeenClaimsForRows empty expected 0 claims")
	}
	if got := ResolveFirstSeenOffer(now, now.Add(time.Minute)); !got.Equal(now) {
		t.Fatalf("ResolveFirstSeenOffer = %v, want %v", got, now)
	}
	if err := StampPrebuiltFindingPayloads(nil, nil); err != nil {
		t.Fatalf("StampPrebuiltFindingPayloads nil = %v", err)
	}
	if SupplyChainImpactConflictDomainKey("scope-1", "gen-1") == "" || contractsupply.SupplyChainImpactGoEvidenceLockKey("scope-1") == "" {
		t.Fatalf("lock/domain key helpers returned empty key")
	}
	_ = SupplyChainImpactGoEvidenceEpilogueViolation(nil, "SELECT 1")
	_ = SupplyChainImpactPreLockStatementViolation("SELECT 1")

	if out, err := BuildAuthorizedScanImpactFindings(nil, nil); err != nil || len(out) != 0 {
		t.Fatalf("BuildAuthorizedScanImpactFindings(nil, nil) = (%v, %v)", out, err)
	}
	_ = BuildSupplyChainImpactFindings(nil)
	_ = BuildSupplyChainImpactRemediation(SupplyChainImpactFinding{CVEID: "CVE-2026-1"})
	_, _, _ = BuildVulnerabilitySuppressions(nil)
	_ = EvaluateSupplyChainSuppression(SupplyChainImpactFinding{CVEID: "CVE-2026-1"}, nil, now)
	_ = ClassifyGoVulnerabilityReachability(nil)
	_, _ = supplyChainConsumptionFromEnvelope(facts.Envelope{
		FactID:   "c-1",
		FactKind: correlation.PackageConsumptionFactKind,
		Payload:  map[string]any{"repository_id": "repo-1", "package_id": "npm:react", "ecosystem": "npm"},
	})
}

func TestScopedEnvelopeInclusionAndAuthorizedSeedMatching(t *testing.T) {
	t.Parallel()

	scope := &evidence.ScopedSupplyChainImpactScope{
		Packages: map[string]struct{}{"npm:lodash": {}},
		Purls:    map[string]struct{}{"pkg:npm/lodash@4.17.20": {}},
	}
	stampSet := map[string]struct{}{"CVE-2026-9001": {}, "GO-2026-0001": {}}

	cases := []struct {
		name string
		env  facts.Envelope
		want bool
	}{
		{
			name: "go_call_reachability_in_stamp",
			env:  facts.Envelope{FactKind: chain.VulnerabilityGoCallReachabilityFactKind, Payload: map[string]any{"osv_id": "GO-2026-0001"}},
			want: true,
		},
		{
			name: "go_call_reachability_outside_stamp",
			env:  facts.Envelope{FactKind: chain.VulnerabilityGoCallReachabilityFactKind, Payload: map[string]any{"osv_id": "GO-2026-9999"}},
			want: false,
		},
		{
			name: "security_alert_matching_stamp_cve",
			env:  facts.Envelope{FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"cve_id": "CVE-2026-9001", "package_id": "npm:other"}},
			want: true,
		},
		{
			name: "security_alert_matching_seeded_package",
			env:  facts.Envelope{FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"cve_id": "CVE-2026-0000", "package_id": "npm:lodash"}},
			want: true,
		},
		{
			name: "security_alert_unmatched",
			env:  facts.Envelope{FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"cve_id": "CVE-2026-0000", "package_id": "npm:unseeded"}},
			want: false,
		},
		{
			name: "epss_matching_stamp",
			env:  facts.Envelope{FactKind: chain.VulnerabilityEPSSScoreFactKind, Payload: map[string]any{"cve_id": "CVE-2026-9001"}},
			want: true,
		},
		{
			name: "suppression_matching_stamp_cve",
			env:  facts.Envelope{FactKind: chain.VulnerabilitySuppressionFactKind, Payload: map[string]any{"scope": map[string]any{"cve_id": "CVE-2026-9001"}}},
			want: true,
		},
		{
			name: "suppression_matching_seeded_purl",
			env:  facts.Envelope{FactKind: chain.VulnerabilitySuppressionFactKind, Payload: map[string]any{"scope": map[string]any{"purl": "pkg:npm/lodash@4.17.20"}}},
			want: true,
		},
		{
			name: "suppression_unmatched_purl",
			env:  facts.Envelope{FactKind: chain.VulnerabilitySuppressionFactKind, Payload: map[string]any{"scope": map[string]any{"purl": "pkg:npm/other@1.0.0"}}},
			want: false,
		},
		{
			name: "content_entity_always_kept",
			env:  facts.Envelope{FactKind: factload.FactKindContentEntity, Payload: map[string]any{"entity_type": "package_manifest_dependency"}},
			want: true,
		},
		{
			name: "sbom_component_matching_purl",
			env:  facts.Envelope{FactKind: chain.SBOMComponentFactKind, Payload: map[string]any{"purl": "pkg:npm/lodash@4.17.20"}},
			want: true,
		},
		{
			name: "sbom_component_unmatched",
			env:  facts.Envelope{FactKind: chain.SBOMComponentFactKind, Payload: map[string]any{"purl": "pkg:npm/react@18.0.0", "package_id": "npm:react"}},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := scopedEnvelopeIncluded(tc.env, scope, stampSet); got != tc.want {
			t.Errorf("%s: scopedEnvelopeIncluded = %v, want %v", tc.name, got, tc.want)
		}
	}

	if got := unionComparable([]string{"a", "b"}, []string{"b", "c"}); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("unionComparable = %v, want [a b c]", got)
	}
	if got := unionComparable([]string(nil), []string{"x"}); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("unionComparable left empty = %v, want [x]", got)
	}
	if got := unionComparable([]string{"x"}, nil); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("unionComparable right empty = %v, want [x]", got)
	}

	seeds := []facts.Envelope{
		testutil.VulnerabilityAffectedPackageFact("seed-lodash", "CVE-2026-1000", "pkg:npm/lodash@4.17.21", "npm", "lodash", "<4.17.21", "4.17.21"),
		{
			FactID:   "seed-consumption",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id": "repo-1",
				"package_id":    "pkg:npm/express@4.19.0",
				"purl":          "pkg:npm/express@4.18.2",
				"ecosystem":     "npm",
			},
		},
	}
	advisories := []facts.Envelope{
		testutil.VulnerabilityAffectedPackageFact("adv-match-pkg", "CVE-2026-1111", "pkg:npm/lodash@4.17.21", "npm", "lodash", "<4.17.21", "4.17.21"),
		testutil.VulnerabilityAffectedPackageFact("adv-match-express", "CVE-2026-1112", "pkg:npm/express@4.19.0", "npm", "express", "<4.19.0", "4.19.0"),
		testutil.VulnerabilityAffectedPackageFact("adv-unmatched", "CVE-2026-3333", "pkg:pypi/requests@2.31.0", "pypi", "requests", "<2.31.0", "2.31.0"),
	}
	matched := filterMatchingAuthorizedStaticAdvisories(seeds, advisories)
	if len(matched) != 2 {
		t.Fatalf("filterMatchingAuthorizedStaticAdvisories len = %d, want 2", len(matched))
	}

	covErr := authorizedImpactCoverageIncompleteError{reason: "partial_snapshot"}
	if !strings.Contains(covErr.Error(), "partial_snapshot") || !covErr.Retryable() || covErr.FailureClass() != authorizedImpactCoverageIncompleteFailureClass {
		t.Fatalf("authorizedImpactCoverageIncompleteError contract mismatch: %q", covErr.Error())
	}
	if got := boundedAuthorizedImpactCoverageReason("source_unavailable"); got != "source_unavailable" {
		t.Fatalf("boundedAuthorizedImpactCoverageReason(source_unavailable) = %q", got)
	}
	if got := boundedAuthorizedImpactCoverageReason("arbitrary_host_string"); got != "unclassified" {
		t.Fatalf("boundedAuthorizedImpactCoverageReason(arbitrary) = %q, want unclassified", got)
	}

	ociScope := "oci_registry:registry.example.com/app"
	ociEnvs := []facts.Envelope{
		{FactID: "img-1", ScopeID: ociScope, FactKind: "oci_registry.image_manifest", Payload: map[string]any{"digest": "sha256:aaa"}},
		{FactID: "att-1", ScopeID: "sbom://1", FactKind: reducercontract.SBOMAttestationAttachmentFactKind, Payload: map[string]any{"subject_digest": "sha256:aaa", "document_id": "doc-own"}},
		{FactID: "comp-own", ScopeID: "sbom://1", FactKind: chain.SBOMComponentFactKind, Payload: map[string]any{"document_id": "doc-own", "package_id": "npm:lodash"}},
		{FactID: "comp-foreign", ScopeID: "sbom://2", FactKind: chain.SBOMComponentFactKind, Payload: map[string]any{"document_id": "doc-other", "package_id": "npm:react"}},
	}
	isolated := isolateAssetOwnedEnvelopes(ociScope, ociEnvs)
	if len(isolated) != 3 {
		t.Fatalf("isolateAssetOwnedEnvelopes OCI len = %d, want 3", len(isolated))
	}
	if got := isolateAssetOwnedEnvelopes("non-asset-scope", ociEnvs); len(got) != len(ociEnvs) {
		t.Fatalf("isolateAssetOwnedEnvelopes non-asset len = %d, want %d", len(got), len(ociEnvs))
	}

	gitScope := "git-repository-scope:repo-1"
	gitEnvs := []facts.Envelope{
		{FactID: "repo-own", ScopeID: gitScope, FactKind: "repository", Payload: map[string]any{"repo_id": "repo-1"}},
		{FactID: "cons-own", ScopeID: "pkg-corr", FactKind: correlation.PackageConsumptionFactKind, Payload: map[string]any{"repository_id": "repo-1", "package_id": "npm:lodash"}},
		{FactID: "cons-foreign", ScopeID: "pkg-corr", FactKind: correlation.PackageConsumptionFactKind, Payload: map[string]any{"repository_id": "repo-2", "package_id": "npm:react"}},
		{FactID: "os-foreign", ScopeID: "scanner:1", FactKind: chain.VulnerabilityOSPackageFactKind, Payload: map[string]any{"name": "curl"}},
		{FactID: "alert-own", ScopeID: "alert:1", FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"repository_id": "repo-1"}},
		{FactID: "alert-foreign", ScopeID: "alert:2", FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"repository_id": "repo-2"}},
	}
	if got := isolateAssetOwnedEnvelopes(gitScope, gitEnvs); len(got) != 2 {
		t.Fatalf("isolateAssetOwnedEnvelopes git len = %d, want 2", len(got))
	}

	alertScope := "security_alert:github/acme/repo-1"
	alertEnvs := []facts.Envelope{
		{FactID: "own-alert", ScopeID: alertScope, FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"repository_id": "repo-1", "repository_name": "acme/repo-1"}},
		{FactID: "own-manifest", ScopeID: "git:1", FactKind: factload.FactKindContentEntity, Payload: map[string]any{"repository_id": "repo-1"}},
		{FactID: "own-cons", ScopeID: "pkg:1", FactKind: correlation.PackageConsumptionFactKind, Payload: map[string]any{"repository_id": "repo-1"}},
		{FactID: "foreign-cons", ScopeID: "pkg:2", FactKind: correlation.PackageConsumptionFactKind, Payload: map[string]any{"repository_id": "repo-2"}},
	}
	if got := isolateAssetOwnedEnvelopes(alertScope, alertEnvs); len(got) != 3 {
		t.Fatalf("isolateAssetOwnedEnvelopes alert len = %d, want 3", len(got))
	}

	if c, ok := markerCount(int64(4)); !ok || c != 4 {
		t.Fatalf("markerCount(int64(4)) = (%d, %v), want (4, true)", c, ok)
	}
	if _, ok := markerCount(int64(-1)); ok {
		t.Fatalf("markerCount(int64(-1)) unexpectedly succeeded")
	}
	if _, ok := markerCount(float64(1.5)); ok {
		t.Fatalf("markerCount(1.5) unexpectedly succeeded")
	}
	if _, ok := markerCount("bad"); ok {
		t.Fatalf("markerCount(string) unexpectedly succeeded")
	}

	seedIdx := authorizedStaticSeedIndex{
		manifestExact: map[authorizedEcoLookup]struct{}{{"npm", "express"}: {}},
		manifestNoEco: map[string]struct{}{"raw-pkg": {}},
		pkgIDs:        map[string]struct{}{"npm:lodash": {}},
		purlKeys:      map[string]struct{}{"pkg:npm/lodash": {}},
		osLookups:     map[authorizedEcoLookup]struct{}{{"debian", "pkg:deb/debian/curl"}: {}},
		cpeProducts:   map[string]struct{}{"a:apache:log4j": {}},
		matchedIDs:    map[string]struct{}{},
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{}, []evidence.VulnCatalogPackageKey{{KeyKind: evaluate.CatalogAssetKeyKindManifestName, LookupKey: "express"}}, nil) {
		t.Fatalf("expected blank-ecosystem manifest key to match manifestExact")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{}, []evidence.VulnCatalogPackageKey{{KeyKind: evaluate.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "raw-pkg"}}, nil) {
		t.Fatalf("expected manifestNoEco fallback match")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{}, []evidence.VulnCatalogPackageKey{{KeyKind: evaluate.CatalogAssetKeyKindPURLKey, LookupKey: "pkg:npm/lodash"}}, nil) {
		t.Fatalf("expected PURL key match")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{}, []evidence.VulnCatalogPackageKey{{KeyKind: evidence.CatalogAssetKeyKindOSLookup, Ecosystem: "debian", LookupKey: "pkg:deb/debian/curl"}}, nil) {
		t.Fatalf("expected OS lookup match")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{}, nil, []evidence.VulnCatalogCPEKey{{CPEProductKey: "a:apache:log4j"}}) {
		t.Fatalf("expected CPE product key match")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{PURLs: []string{"pkg:npm/lodash@4.17.21"}}, nil, nil) {
		t.Fatalf("expected filter PURL match")
	}
	if !seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{ProductCriteria: []string{"cpe:2.3:a:apache:log4j:2.14.1:*:*:*:*:*:*:*"}}, nil, nil) {
		t.Fatalf("expected filter ProductCriteria match")
	}
	if seedIdx.matchesEnvelope(evidence.SupplyChainImpactFactFilter{PackageIDs: []string{"pypi:other"}}, nil, nil) {
		t.Fatalf("unexpected filter match for foreign package")
	}

	if err := (SupplyChainImpactHandler{}).checkSupplyChainImpactIntent(reducercontract.Intent{Domain: "other"}); err == nil {
		t.Fatalf("expected error for wrong domain")
	}
	if err := (SupplyChainImpactHandler{}).checkSupplyChainImpactIntent(reducercontract.Intent{Domain: reducercontract.DomainSupplyChainImpact}); err == nil {
		t.Fatalf("expected error for missing loader")
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	h := SupplyChainImpactHandler{
		Instruments: inst,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ctx := context.Background()
	h.countSuppressionDiff(ctx, "", "", 1)
	h.emitSuppressionDiff(ctx, reducercontract.Intent{ScopeID: "s1", GenerationID: "g1"}, writer.SuppressionDiffReport{
		Action:          writer.SuppressionDiffRun,
		Baseline:        "gen-0",
		WalkTruncated:   1,
		NoIdentityScope: 1,
		Duration:        10 * time.Millisecond,
	})
	h.countSuppressionDiffFailClosed(ctx, writer.SupplyChainImpactWrite{}, errors.New("other"))
	h.countSuppressionDiffFailClosed(ctx, writer.SupplyChainImpactWrite{}, reducercontract.GenerationNotYetActiveError{ScopeID: "s1", GenerationID: "g1"})
	h.countSuppressionDiffFailClosed(ctx, writer.SupplyChainImpactWrite{
		ScopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
	}, reducercontract.GenerationNotYetActiveError{ScopeID: "s1", GenerationID: "g1"})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	foundDiff := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if strings.Contains(m.Name, "suppression_diff_total") {
				foundDiff = true
			}
		}
	}
	if !foundDiff {
		t.Fatalf("expected suppression_diff_total metric to be recorded")
	}
}
