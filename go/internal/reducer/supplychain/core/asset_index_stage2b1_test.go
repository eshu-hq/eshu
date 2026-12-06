// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeCatalogAssetIndexPort struct {
	assetEvalReady    bool
	cutoverReady      bool
	syncCatalogCalls  int
	syncAssetCalls    int
	invalidateCalls   int
	loadManifestCalls int
	loadCatalogCalls  int
	manifestEnvelopes []facts.Envelope
	catalogEnvelopes  []facts.Envelope
	lastInvCVEs       []string
	lastInvPkgKeys    []VulnCatalogPackageKey
	lastInvCPEKeys    []VulnCatalogCPEKey
	invalidateErr     error
}

func (f *fakeCatalogAssetIndexPort) IsAssetOwnedEvalReady(context.Context) (bool, error) {
	return f.assetEvalReady, nil
}

func (f *fakeCatalogAssetIndexPort) IsCutoverReady(context.Context) (bool, error) {
	return f.cutoverReady, nil
}

func (f *fakeCatalogAssetIndexPort) SyncVulnCatalogIndex(_ context.Context, _, _ string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (int64, int64, error) {
	f.syncCatalogCalls++
	return int64(len(pkgKeys) + len(cpeKeys)), 0, nil
}

func (f *fakeCatalogAssetIndexPort) SyncAssetKeys(_ context.Context, _, _ string, depKeys []AssetDependencyKey, cpeKeys []AssetCPEKey) (int64, int64, error) {
	f.syncAssetCalls++
	return int64(len(depKeys) + len(cpeKeys)), 0, nil
}

func (f *fakeCatalogAssetIndexPort) LoadEffectiveAssetManifestEnvelopes(context.Context, string, string) ([]facts.Envelope, bool, error) {
	f.loadManifestCalls++
	return f.manifestEnvelopes, false, nil
}

func (f *fakeCatalogAssetIndexPort) LoadMatchingCatalogEnvelopes(context.Context, []AssetDependencyKey, []AssetCPEKey) ([]facts.Envelope, error) {
	f.loadCatalogCalls++
	return f.catalogEnvelopes, nil
}

func (f *fakeCatalogAssetIndexPort) InvalidateImpactedAssets(_ context.Context, _, _, _ string, cveIDs []string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (CatalogAssetInvalidationResult, error) {
	f.invalidateCalls++
	f.lastInvCVEs = append([]string(nil), cveIDs...)
	f.lastInvPkgKeys = append([]VulnCatalogPackageKey(nil), pkgKeys...)
	f.lastInvCPEKeys = append([]VulnCatalogCPEKey(nil), cpeKeys...)
	if f.invalidateErr != nil {
		return CatalogAssetInvalidationResult{}, f.invalidateErr
	}
	return CatalogAssetInvalidationResult{PackageTargets: 2, TotalTargets: 2, Inserted: 2}, nil
}

func TestExtractVulnCatalogKeysAndAssetKeysMatchAcrossEcosystems(t *testing.T) {
	t.Parallel()

	catalogEnvs := []facts.Envelope{
		{
			FactID:   "aff-npm-1",
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"cve_id":       "CVE-2026-0001",
				"advisory_id":  "GHSA-1111-2222-3333",
				"ecosystem":    "npm",
				"package_name": "lodash",
				"package_id":   "npm://registry.npmjs.org/lodash",
				"purl":         "pkg:npm/lodash",
			},
		},
		{
			FactID:   "aff-os-1",
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"cve_id":       "CVE-2026-0002",
				"advisory_id":  "ALPINE-CVE-2026-0002",
				"source":       "alpine",
				"ecosystem":    "os",
				"package_name": "openssl",
				"package_id":   "pkg:apk/alpine/openssl",
				"purl":         "pkg:apk/alpine/openssl?distro=alpine-3.19",
			},
		},
		{
			FactID:   "aff-cpe-1",
			FactKind: chain.VulnerabilityAffectedProductFactKind,
			Payload: map[string]any{
				"cve_id":                "CVE-2026-0003",
				"criteria":              "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*",
				"vulnerable":            true,
				"version_end_excluding": "2.0.0",
			},
		},
		{
			FactID:   "aff-cpe-unbounded",
			FactKind: chain.VulnerabilityAffectedProductFactKind,
			Payload: map[string]any{
				"cve_id":     "CVE-2026-0004",
				"criteria":   "cpe:2.3:a:acme:wildcard:*:*:*:*:*:*:*:*",
				"vulnerable": true,
			},
		},
	}

	pkgKeys, cpeKeys, cveIDs := ExtractVulnCatalogKeys(catalogEnvs)
	if len(cveIDs) != 4 {
		t.Fatalf("cveIDs = %v, want 4", cveIDs)
	}
	hasPkgKey := func(kind, eco, key string) bool {
		for _, k := range pkgKeys {
			if k.KeyKind == kind && k.Ecosystem == eco && k.LookupKey == key {
				return true
			}
		}
		return false
	}
	if !hasPkgKey(CatalogAssetKeyKindManifestName, "npm", "npm:lodash") {
		t.Errorf("missing npm manifest_name key in %+v", pkgKeys)
	}
	if !hasPkgKey(CatalogAssetKeyKindPackageID, "", "npm://registry.npmjs.org/lodash") {
		t.Errorf("missing npm package_id key in %+v", pkgKeys)
	}
	if !hasPkgKey(CatalogAssetKeyKindPURLKey, "", "pkg:npm/lodash") {
		t.Errorf("missing npm purl_key in %+v", pkgKeys)
	}
	if !hasPkgKey(CatalogAssetKeyKindOSLookup, "alpine", "pkg:apk/alpine/openssl") {
		t.Errorf("missing alpine os_lookup key in %+v", pkgKeys)
	}
	if len(cpeKeys) != 2 {
		t.Fatalf("cpeKeys = %+v, want 2", cpeKeys)
	}
	if cpeKeys[0].CPEProductKey != "a:acme:widget" || cpeKeys[0].UnboundedWildcard {
		t.Errorf("unexpected bounded CPE key: %+v", cpeKeys[0])
	}
	if cpeKeys[1].CPEProductKey != "a:acme:wildcard" || !cpeKeys[1].UnboundedWildcard {
		t.Errorf("unexpected unbounded CPE key: %+v", cpeKeys[1])
	}

	assetEnvs := []facts.Envelope{
		{
			FactID:    "dep-1",
			FactKind:  factload.FactKindContentEntity,
			SourceRef: facts.Ref{SourceSystem: "git"},
			Payload: map[string]any{
				"repo_id":     "repository:r1",
				"entity_type": "Variable",
				"entity_name": "lodash",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "npm",
					"version":         "4.17.20",
				},
			},
		},
		{
			FactID:   "os-1",
			FactKind: chain.VulnerabilityOSPackageFactKind,
			Payload: map[string]any{
				"purl":                   "pkg:apk/alpine/libssl3@3.1.4-r1",
				"source_package":         "openssl",
				"name":                   "libssl3",
				"package_manager":        "apk",
				"distro":                 "alpine",
				"distro_version":         "3.19",
				"arch":                   "x86_64",
				"installed_version_raw":  "3.1.4-r1",
				"vendor_advisory_source": "alpine",
				"repository_class":       "vendor",
			},
		},
		{
			FactID:   "sbom-1",
			FactKind: chain.SBOMComponentFactKind,
			Payload: map[string]any{
				"document_id": "doc-1",
				"purl":        "pkg:npm/lodash@4.17.20",
				"cpe":         "cpe:2.3:a:acme:widget:1.2.3:*:*:*:*:*:*:*",
				"version":     "1.2.3",
			},
		},
	}
	depKeys, assetCPEs := ExtractAssetKeys(assetEnvs)
	hasAssetDep := func(kind, eco, key string) bool {
		for _, k := range depKeys {
			if k.KeyKind == kind && k.Ecosystem == eco && k.LookupKey == key {
				return true
			}
		}
		return false
	}
	if !hasAssetDep(CatalogAssetKeyKindManifestName, "npm", "npm:lodash") {
		t.Errorf("asset missing npm manifest_name key: %+v", depKeys)
	}
	if !hasAssetDep(CatalogAssetKeyKindPURLKey, "", "pkg:npm/lodash") {
		t.Errorf("asset missing npm purl_key: %+v", depKeys)
	}
	if !hasAssetDep(CatalogAssetKeyKindOSLookup, "alpine", "pkg:apk/alpine/openssl") {
		t.Errorf("asset missing alpine source os_lookup key: %+v", depKeys)
	}
	if len(assetCPEs) != 1 || assetCPEs[0].CPEProductKey != "a:acme:widget" {
		t.Errorf("asset CPE keys = %+v, want a:acme:widget", assetCPEs)
	}
}

func TestAssetOwnedEvalDefersNonCountingWhenIndexNotReady(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: false}
	handler := fanOutHandler(&stubFanOut{}, &changeWriter{}, nil)
	handler.CatalogAssetIndex = port
	handler.AssetOwnedEvaluationEnabled = true

	intent := reducercontract.Intent{
		IntentID:     "i-1",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      "git-repository-scope:repository:r1",
		GenerationID: "gen-1",
		Payload:      map[string]any{PayloadKeyTrigger: TriggerManifestDependency},
	}
	_, err := handler.Handle(context.Background(), intent)
	var notReady *SupplyChainImpactCatalogAssetIndexNotReadyError
	if !errors.As(err, &notReady) {
		t.Fatalf("Handle() error = %v, want *SupplyChainImpactCatalogAssetIndexNotReadyError", err)
	}
	if !notReady.Retryable() || !notReady.ExpectedWait() || notReady.FailureClass() != SupplyChainImpactCatalogAssetIndexNotReadyFailureClass {
		t.Fatalf("unexpected deferral error metadata: retryable=%v expectedWait=%v class=%q",
			notReady.Retryable(), notReady.ExpectedWait(), notReady.FailureClass())
	}
}

func TestVulnIntelCutoverFailsClosedAndSkipsFindHolderScopesWhenReady(t *testing.T) {
	t.Parallel()

	collectModeCount := func(t *testing.T, reader *sdkmetric.ManualReader, wantMode string) int64 {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		var total int64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != "eshu_dp_supply_chain_impact_evaluation_mode_total" {
					continue
				}
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						if v, ok := dp.Attributes.Value("mode"); ok && v.AsString() == wantMode {
							total += dp.Value
						}
					}
				}
			}
		}
		return total
	}

	// Refusal cases: any unmet precondition must refuse cutover and stay on legacy.
	refusalCases := []struct {
		name     string
		backfill bool
		assetEv  bool
		ready    bool
	}{
		{"backfill disabled", false, true, true},
		{"asset eval disabled", true, false, true},
		{"index state not converged", true, true, false},
	}
	for _, tc := range refusalCases {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}
			fanOut := &stubFanOut{holders: []string{"git-repository-scope:repository:r1"}}
			writer := &changeWriter{result: SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-9001"}}}
			idxPort := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: tc.ready}
			h := fanOutHandler(fanOut, writer, nil)
			h.Instruments = inst
			h.CatalogAssetIndex = idxPort
			h.AssetIndexBackfillEnabled = tc.backfill
			h.AssetOwnedEvaluationEnabled = tc.assetEv
			h.VulnIntelCutoverEnabled = true

			if _, err := h.Handle(context.Background(), fanOutIntent(1, nil)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := collectModeCount(t, reader, telemetry.SupplyChainImpactEvalModeVulnIntelCutoverRefused); got != 1 {
				t.Fatalf("cutover_refused metric = %d, want 1", got)
			}
			if len(fanOut.findCalls) == 0 {
				t.Fatal("refused cutover did not fall back to legacy fan-out")
			}
		})
	}

	// Ready case: cutover succeeds, retracts vuln-intel findings, skips FindHolderScopes completely.
	t.Run("active", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		fanOut := &stubFanOut{holders: []string{"git-repository-scope:repository:r1"}}
		writer := &changeWriter{result: SupplyChainImpactWriteResult{FactsRetracted: 3}}
		idxPort := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
		h := fanOutHandler(fanOut, writer, nil)
		h.Instruments = inst
		h.CatalogAssetIndex = idxPort
		h.AssetIndexBackfillEnabled = true
		h.AssetOwnedEvaluationEnabled = true
		h.VulnIntelCutoverEnabled = true

		res, err := h.Handle(context.Background(), fanOutIntent(1, nil))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.SubSignals["eval_mode_vuln_intel_cutover"] != 1 {
			t.Fatalf("missing eval_mode_vuln_intel_cutover subsignal: %+v", res.SubSignals)
		}
		if got := collectModeCount(t, reader, telemetry.SupplyChainImpactEvalModeVulnIntelCutover); got != 1 {
			t.Fatalf("vuln_intel_cutover metric = %d, want 1", got)
		}
		if idxPort.syncCatalogCalls != 1 || idxPort.invalidateCalls != 1 {
			t.Fatalf("expected 1 sync and 1 invalidate call, got sync=%d inv=%d", idxPort.syncCatalogCalls, idxPort.invalidateCalls)
		}
		if len(fanOut.findCalls) != 0 {
			t.Fatalf("cutover called FindHolderScopes %d times, want 0", len(fanOut.findCalls))
		}
	})
}

func TestIsolateAssetOwnedEnvelopesDropsForeignConsumers(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactID: "own-dep", ScopeID: "git-repository-scope:repository:r1", FactKind: factload.FactKindContentEntity},
		{FactID: "foreign-dep", ScopeID: "git-repository-scope:repository:r2", FactKind: factload.FactKindContentEntity},
		{FactID: "foreign-sbom", ScopeID: "sbom://other/app", FactKind: chain.SBOMComponentFactKind},
		{FactID: "foreign-os", ScopeID: "image:other:1.0", FactKind: chain.VulnerabilityOSPackageFactKind},
		{FactID: "catalog-cve", ScopeID: "vuln-intel://nvd/cve", FactKind: chain.VulnerabilityCVEFactKind},
		{FactID: "catalog-epss", ScopeID: "vuln-intel://first/epss", FactKind: chain.VulnerabilityEPSSScoreFactKind},
	}
	got := isolateAssetOwnedEnvelopes("git-repository-scope:repository:r1", envelopes)
	if len(got) != 3 {
		t.Fatalf("isolated count = %d, want 3 (own-dep, catalog-cve, catalog-epss): %+v", len(got), got)
	}
	for _, env := range got {
		if env.FactID == "foreign-dep" || env.FactID == "foreign-sbom" || env.FactID == "foreign-os" {
			t.Errorf("foreign consumer fact %q leaked into asset-owned pass", env.FactID)
		}
	}
}

func TestAssetIndexAuthorizedStaticOnlySkipsRawCatalogAndOSInjection(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{
		assetEvalReady: true,
		catalogEnvelopes: []facts.Envelope{
			{FactID: "raw-cve", ScopeID: "vuln-intel://nvd/cve", FactKind: chain.VulnerabilityCVEFactKind},
		},
	}
	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			{
				FactID:   "os-1",
				ScopeID:  "image:alpine:3.19",
				FactKind: chain.VulnerabilityOSPackageFactKind,
				Payload:  map[string]any{"name": "openssl", "package_id": "pkg:apk/alpine/openssl"},
			},
		},
	}
	h := SupplyChainImpactHandler{
		FactLoader:                  loader,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		authorizedStaticOnly:        true,
	}

	// Non-derived image scope: must NOT inject raw osFacts or call LoadMatchingCatalogEnvelopes or SyncAssetKeys.
	imgIntent := reducercontract.Intent{ScopeID: "image:alpine:3.19", GenerationID: "gen-img-1", Domain: reducercontract.DomainSupplyChainImpact}
	envs, refused, err := h.loadAssetOwnedScopeSeeds(context.Background(), imgIntent, nil)
	if err != nil || refused {
		t.Fatalf("loadAssetOwnedScopeSeeds(image) = (%v, %v), want nil/false", err, refused)
	}
	if len(envs) != 0 {
		t.Fatalf("authorizedStaticOnly injected %d raw envelopes on image scope, want 0: %+v", len(envs), envs)
	}
	if port.loadCatalogCalls != 0 || port.syncAssetCalls != 0 {
		t.Fatalf("authorizedStaticOnly called catalog=%d syncAsset=%d, want 0/0", port.loadCatalogCalls, port.syncAssetCalls)
	}

	// OCI scope: syncOCIAttachedAssetKeysAndCatalog must return untouched envelopes without SyncAssetKeys or LoadMatchingCatalogEnvelopes.
	ociIntent := reducercontract.Intent{ScopeID: "oci_registry:ghcr.io/acme/web", GenerationID: "gen-oci-1", Domain: reducercontract.DomainSupplyChainImpact}
	ociSeeds := []facts.Envelope{{
		FactID:   "sbom-1",
		ScopeID:  "sbom://acme/web",
		FactKind: chain.SBOMComponentFactKind,
		Payload:  map[string]any{"document_id": "doc-1", "package_id": "npm://registry.npmjs.org/lodash"},
	}}
	budget := newSupplyChainImpactEvidenceBudget(100)
	var trunc supplyChainImpactTruncation
	gotOCI, err := h.syncOCIAttachedAssetKeysAndCatalog(context.Background(), ociIntent, ociSeeds, budget, &trunc)
	if err != nil || len(gotOCI) != len(ociSeeds) {
		t.Fatalf("syncOCIAttachedAssetKeysAndCatalog = (%d, %v), want (%d, nil)", len(gotOCI), err, len(ociSeeds))
	}
	if port.loadCatalogCalls != 0 || port.syncAssetCalls != 0 {
		t.Fatalf("OCI authorizedStaticOnly called catalog=%d syncAsset=%d, want 0/0", port.loadCatalogCalls, port.syncAssetCalls)
	}
}

func TestExtractAssetKeysSBTManifestMapsToMavenEcosystem(t *testing.T) {
	t.Parallel()

	depKeys, _ := ExtractAssetKeys([]facts.Envelope{
		{
			FactID:   "sbt-none",
			ScopeID:  "git-repository-scope:repository:scala-svc",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":       "repository:scala-svc",
				"relative_path": "build.sbt",
				"entity_type":   "Variable",
				"entity_name":   "org.slf4j:slf4j-api",
				"entity_metadata": map[string]any{
					"config_kind":       "dependency",
					"package_manager":   "sbt",
					"sbt_cross_version": "none",
				},
			},
		},
		{
			FactID:   "sbt-binary",
			ScopeID:  "git-repository-scope:repository:scala-svc",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":       "repository:scala-svc",
				"relative_path": "build.sbt",
				"entity_type":   "Variable",
				"entity_name":   "org.typelevel:cats-core",
				"entity_metadata": map[string]any{
					"config_kind":         "dependency",
					"package_manager":     "sbt",
					"sbt_cross_version":   "binary",
					"sbt_binary_artifact": "org.typelevel:cats-core_2.13",
				},
			},
		},
	})
	var foundNone, foundBinary bool
	for _, k := range depKeys {
		if k.KeyKind == CatalogAssetKeyKindManifestName && k.Ecosystem == "maven" && k.LookupKey == "maven:org.slf4j:slf4j-api" {
			foundNone = true
		}
		if k.KeyKind == CatalogAssetKeyKindManifestName && k.Ecosystem == "maven" && k.LookupKey == "maven:org.typelevel:cats-core_2.13" {
			foundBinary = true
		}
	}
	if !foundNone || !foundBinary {
		t.Fatalf("sbt manifest did not map both cross-version forms to ecosystem=maven: %+v", depKeys)
	}
}

func TestExtractVulnInvalidationCVEIDsHandlesEPSSKEVTombstones(t *testing.T) {
	t.Parallel()

	cves := ExtractVulnInvalidationCVEIDs([]facts.Envelope{
		{FactID: "epss-1", FactKind: chain.VulnerabilityEPSSScoreFactKind, IsTombstone: true, Payload: map[string]any{"cve": "CVE-2026-9001"}},
		{FactID: "kev-1", FactKind: chain.VulnerabilityKnownExploitedFactKind, Payload: map[string]any{"cve_id": "CVE-2026-9002"}},
	})
	if !slices.Contains(cves, "CVE-2026-9001") || !slices.Contains(cves, "CVE-2026-9002") {
		t.Fatalf("ExtractVulnInvalidationCVEIDs = %v, want CVE-2026-9001 and CVE-2026-9002", cves)
	}
}

func TestPostWriteFanOutUnderCutoverPreservesCleanupAndCrossAssetReopen(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{
		holders:     []string{"vuln-intel://nvd/cve", "oci_registry:ghcr.io/acme/web"},
		clearResult: true,
		payload: map[string]any{
			PayloadKeyFanOutOwed:   true,
			PayloadKeyFanOutOrigin: map[string]any{"scope_id": "vuln-intel://nvd/cve", "generation_id": "g0", "cves": []any{"CVE-2026-9999"}},
		},
	}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-sbom",
		ScopeID:      "sbom-attestation:doc-1",
		GenerationID: "gen-sbom-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Payload:      fanOut.payload,
	}
	loaded := supplyChainImpactLoadedEvidence{
		scopeFactKinds: []string{chain.SBOMComponentFactKind},
	}
	writeRes := SupplyChainImpactWriteResult{
		FactsRetracted:        1,
		ChangedCVEIDs:         []string{"CVE-2026-1001"},
		DerivedCVEIDs:         []string{"CVE-2026-1001"},
		IdentityChangedCVEIDs: []string{"CVE-2026-1001"},
		IdentityReported:      true,
		EvidenceComplete:      true,
	}
	res, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, loaded, nil, writeRes, 42, inFlightAtLoadEnd{})
	if err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if !res.replayCleared || len(fanOut.clearCalls) != 1 {
		t.Fatalf("replayCleared=%v clearCalls=%d, want ClearReplayFlagIfStampSeen to run and clear on cutover asset pass", res.replayCleared, len(fanOut.clearCalls))
	}
	if _, stillOwed := fanOut.payload[PayloadKeyFanOutOwed]; stillOwed {
		t.Fatal("PayloadKeyFanOutOwed was not cleared under cutover")
	}
	if _, stillStamped := fanOut.payload[PayloadKeyFanOutOrigin]; stillStamped {
		t.Fatal("PayloadKeyFanOutOrigin was not consumed under cutover")
	}
	if slices.Contains(fanOut.reopened, "vuln-intel://nvd/cve") {
		t.Fatalf("vuln-intel:// holder should be skipped under cutover: %v", fanOut.reopened)
	}
	if !slices.Contains(fanOut.reopened, "oci_registry:ghcr.io/acme/web") {
		t.Fatalf("attached oci_registry holder must still reopen on sbom-attestation retraction: %v", fanOut.reopened)
	}

	// Cutover active suppression invalidation error must propagate instead of swallowing.
	port.invalidateErr = errors.New("db unavailable")
	supIntent := reducercontract.Intent{ScopeID: "operator:vulnerability_suppressions", GenerationID: "gen-op-2"}
	if err := h.invalidateOperatorSuppressionAssets(context.Background(), supIntent, nil, SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-1001"}}, true); err == nil {
		t.Fatal("invalidateOperatorSuppressionAssets() under cutover swallowed error, want error")
	}
}

func TestIsolateAssetOwnedEnvelopesPreservesSecurityAlertByRepositoryName(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "alert-by-name",
			ScopeID:  "security-alert:acme/widget",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":          "github_dependabot",
				"provider_alert_id": "1",
				"repository_name":   "acme/widget",
				"package_id":        "npm://registry.npmjs.org/lodash",
			},
		},
		{
			FactID:   "matched-cons",
			ScopeID:  "git-repository-scope:repository:r-widget",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id":   "repository:r-widget",
				"repository_name": "acme/widget",
				"package_id":      "npm://registry.npmjs.org/lodash",
			},
		},
		{
			FactID:   "matched-manifest",
			ScopeID:  "git-repository-scope:repository:r-widget",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r-widget",
				"repository_name": "acme/widget",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "lodash",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm"},
			},
		},
		{
			FactID:   "unrelated-cons",
			ScopeID:  "git-repository-scope:repository:r-other",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id":   "repository:r-other",
				"repository_name": "acme/other",
				"package_id":      "npm://registry.npmjs.org/lodash",
			},
		},
	}
	got := isolateAssetOwnedEnvelopes("security-alert:acme/widget", envelopes)
	ids := make([]string, 0, len(got))
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	if !slices.Contains(ids, "matched-cons") || !slices.Contains(ids, "matched-manifest") {
		t.Fatalf("isolateAssetOwnedEnvelopes dropped RepositoryName correlations: %v", ids)
	}
	if slices.Contains(ids, "unrelated-cons") {
		t.Fatalf("isolateAssetOwnedEnvelopes leaked unrelated repo: %v", ids)
	}
}
