// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type fakeCatalogAssetIndexPort struct {
	assetEvalReady    bool
	cutoverReady      bool
	cutoverReadyCalls int
	syncCatalogCalls  int
	syncAssetCalls    int
	invalidateCalls   int
	loadManifestCalls int
	loadCatalogCalls  int
	snapshotCalls     int
	manifestEnvelopes []facts.Envelope
	catalogEnvelopes  []facts.Envelope
	priorPkgKeys      []VulnCatalogPackageKey
	priorCPEKeys      []VulnCatalogCPEKey
	priorCVEs         []string
	callOrder         []string
	lastInvCVEs       []string
	lastInvPkgKeys    []VulnCatalogPackageKey
	lastInvCPEKeys    []VulnCatalogCPEKey
	invalidateErr     error
}

func (f *fakeCatalogAssetIndexPort) IsAssetOwnedEvalReady(context.Context) (bool, error) {
	return f.assetEvalReady, nil
}

func (f *fakeCatalogAssetIndexPort) IsCutoverReady(context.Context) (bool, error) {
	f.cutoverReadyCalls++
	return f.cutoverReady, nil
}

func (f *fakeCatalogAssetIndexPort) SnapshotPriorCatalogKeys(context.Context, string, string) ([]VulnCatalogPackageKey, []VulnCatalogCPEKey, []string, error) {
	f.snapshotCalls++
	f.callOrder = append(f.callOrder, "snapshot_prior")
	return append([]VulnCatalogPackageKey(nil), f.priorPkgKeys...),
		append([]VulnCatalogCPEKey(nil), f.priorCPEKeys...),
		append([]string(nil), f.priorCVEs...),
		nil
}

func (f *fakeCatalogAssetIndexPort) SyncVulnCatalogIndex(_ context.Context, _, _ string, pkgKeys []VulnCatalogPackageKey, cpeKeys []VulnCatalogCPEKey) (int64, int64, error) {
	f.syncCatalogCalls++
	f.callOrder = append(f.callOrder, "sync_catalog")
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
	f.callOrder = append(f.callOrder, "invalidate")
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
		idxPort := &fakeCatalogAssetIndexPort{
			assetEvalReady: true,
			cutoverReady:   true,
			priorCVEs:      []string{"CVE-2026-PRIOR-RETRACTED"},
		}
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
		if idxPort.syncCatalogCalls != 1 || idxPort.invalidateCalls != 1 || idxPort.snapshotCalls != 1 {
			t.Fatalf("expected 1 snapshot, 1 sync, 1 invalidate call, got snap=%d sync=%d inv=%d",
				idxPort.snapshotCalls, idxPort.syncCatalogCalls, idxPort.invalidateCalls)
		}
		wantOrder := []string{"snapshot_prior", "sync_catalog", "invalidate"}
		if !slices.Equal(idxPort.callOrder, wantOrder) {
			t.Fatalf("cutover order = %v, want %v (SyncVulnCatalogIndex must commit BEFORE InvalidateImpactedAssets)", idxPort.callOrder, wantOrder)
		}
		if !slices.Contains(idxPort.lastInvCVEs, "CVE-2026-PRIOR-RETRACTED") {
			t.Fatalf("lastInvCVEs = %v, want prior CVE preserved across SyncVulnCatalogIndex", idxPort.lastInvCVEs)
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

	// Non-derived image scope under authorizedStaticOnly still surfaces raw OS
	// facts so the outer AuthorizedEvidenceLoader fails closed (policy_unavailable)
	// without calling SyncAssetKeys (no index wipe) or LoadMatchingCatalogEnvelopes.
	imgIntent := reducercontract.Intent{ScopeID: "image:alpine:3.19", GenerationID: "gen-img-1", Domain: reducercontract.DomainSupplyChainImpact}
	envs, refused, err := h.loadAssetOwnedScopeSeeds(context.Background(), imgIntent, nil)
	if err != nil || refused {
		t.Fatalf("loadAssetOwnedScopeSeeds(image) = (%v, %v), want nil/false", err, refused)
	}
	if len(envs) != 1 || envs[0].FactKind != chain.VulnerabilityOSPackageFactKind {
		t.Fatalf("authorizedStaticOnly on non-derived image must surface raw osFacts for receipt validation, got %+v", envs)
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
	budget := evidence.NewSupplyChainImpactEvidenceBudget(100)
	var trunc evidence.SupplyChainImpactTruncation
	gotOCI, err := h.syncOCIAttachedAssetKeysAndCatalog(context.Background(), ociIntent, ociSeeds, budget, &trunc, nil)
	if err != nil || len(gotOCI) != len(ociSeeds) {
		t.Fatalf("syncOCIAttachedAssetKeysAndCatalog = (%d, %v), want (%d, nil)", len(gotOCI), err, len(ociSeeds))
	}
	if port.loadCatalogCalls != 0 || port.syncAssetCalls != 0 {
		t.Fatalf("OCI authorizedStaticOnly called catalog=%d syncAsset=%d, want 0/0", port.loadCatalogCalls, port.syncAssetCalls)
	}
}

func TestSyncOCIAttachedAssetKeysAndCatalogFollowsMultiHopAliasesAndChargesBudget(t *testing.T) {
	t.Parallel()

	catalogAdv := facts.Envelope{
		FactID:   "cat-ghsa-1",
		ScopeID:  "vuln-intel://github/advisories",
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"advisory_id":  "GHSA-hop-1",
			"ecosystem":    "npm",
			"package_name": "lodash",
			"package_id":   "npm://registry.npmjs.org/lodash",
		},
	}
	hop1AliasCVE := facts.Envelope{
		FactID:   "cve-ghsa-1",
		ScopeID:  "vuln-intel://github/advisories",
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload: map[string]any{
			"cve_id":  "GHSA-hop-1",
			"aliases": []any{"CVE-2026-2222"},
		},
	}
	hop2EPSS := facts.Envelope{
		FactID:   "epss-2222",
		ScopeID:  "vuln-intel://first/epss",
		FactKind: chain.VulnerabilityEPSSScoreFactKind,
		Payload:  map[string]any{"cve_id": "CVE-2026-2222", "epss": 0.91},
	}
	hop2KEV := facts.Envelope{
		FactID:   "kev-2222",
		ScopeID:  "vuln-intel://cisa/kev",
		FactKind: chain.VulnerabilityKnownExploitedFactKind,
		Payload:  map[string]any{"cve_id": "CVE-2026-2222"},
	}
	hop2Sup := facts.Envelope{
		FactID:   "sup-2222",
		ScopeID:  "operator:vulnerability_suppressions",
		FactKind: chain.VulnerabilitySuppressionFactKind,
		Payload: map[string]any{
			"scope": map[string]any{"cve_id": "CVE-2026-2222"},
		},
	}
	loader := &stubSupplyChainImpactFactLoader{
		activeForFilter: func(f SupplyChainImpactFactFilter) []facts.Envelope {
			var out []facts.Envelope
			if slices.Contains(f.AdvisoryIDs, "GHSA-hop-1") || slices.Contains(f.CVEIDs, "GHSA-hop-1") {
				out = append(out, hop1AliasCVE)
			}
			if slices.Contains(f.CVEIDs, "CVE-2026-2222") || slices.Contains(f.AliasIDs, "CVE-2026-2222") {
				out = append(out, hop2EPSS, hop2KEV, hop2Sup)
			}
			return out
		},
	}
	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, catalogEnvelopes: []facts.Envelope{catalogAdv}}
	h := SupplyChainImpactHandler{
		FactLoader:                  loader,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
	}
	ociIntent := reducercontract.Intent{ScopeID: "oci_registry:ghcr.io/acme/web", GenerationID: "gen-oci-1", Domain: reducercontract.DomainSupplyChainImpact}
	seeds := []facts.Envelope{{
		FactID:   "sbom-1",
		ScopeID:  "oci_registry:ghcr.io/acme/web",
		FactKind: chain.SBOMComponentFactKind,
		Payload:  map[string]any{"document_id": "doc-1", "package_id": "npm://registry.npmjs.org/lodash"},
	}}
	budget := evidence.NewSupplyChainImpactEvidenceBudget(20)
	var trunc evidence.SupplyChainImpactTruncation
	got, err := h.syncOCIAttachedAssetKeysAndCatalog(context.Background(), ociIntent, seeds, budget, &trunc, nil)
	if err != nil {
		t.Fatalf("syncOCIAttachedAssetKeysAndCatalog() error = %v", err)
	}
	for _, wantID := range []string{"cat-ghsa-1", "cve-ghsa-1", "epss-2222", "kev-2222", "sup-2222"} {
		if !slices.ContainsFunc(got, func(e facts.Envelope) bool { return e.FactID == wantID }) {
			t.Fatalf("missing multi-hop envelope %q in %+v", wantID, got)
		}
	}
	if budget.Used < 4 {
		t.Fatalf("budget.used = %d, want >= 4 charged across multi-hop follow-ups", budget.Used)
	}
	if trunc.Budget || trunc.Rounds {
		t.Fatalf("unexpected truncation under sufficient budget: %+v", trunc)
	}

	// Tight budget must stop and report truncation.budget = true.
	tightBudget := evidence.NewSupplyChainImpactEvidenceBudget(1)
	var tightTrunc evidence.SupplyChainImpactTruncation
	if _, err := h.syncOCIAttachedAssetKeysAndCatalog(context.Background(), ociIntent, seeds, tightBudget, &tightTrunc, nil); err != nil {
		t.Fatalf("tight budget syncOCIAttachedAssetKeysAndCatalog() error = %v", err)
	}
	if !tightTrunc.Budget {
		t.Fatalf("tight budget did not mark truncation.budget = true: %+v", tightTrunc)
	}
}

func TestFanOutClearsStaleVulnIntelEntriesFromRemainingOnCutover(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{
		clearResult: true,
		payload: map[string]any{
			PayloadKeyFanOutRemaining: []any{"vuln-intel://nvd/cve", "vuln-intel://osv/npm"},
			PayloadKeyFanOutOrigin:    map[string]any{"scope_id": "vuln-intel://nvd/cve", "generation_id": "g0", "cves": []any{"CVE-2026-9999"}},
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
		IntentID:     "i-sbom-clear",
		ScopeID:      "sbom-attestation:doc-1",
		GenerationID: "gen-sbom-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Payload:      fanOut.payload,
	}
	res, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.SBOMComponentFactKind},
	}, nil, SupplyChainImpactWriteResult{
		FactsRetracted:   1,
		EvidenceComplete: true,
	}, 42, fanout.InFlightAtLoadEnd{})
	if err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if !res.ReplayCleared || len(fanOut.clearCalls) != 1 {
		t.Fatalf("replayCleared=%v clearCalls=%d, want ClearReplayFlagIfStampSeen once", res.ReplayCleared, len(fanOut.clearCalls))
	}
	if len(fanOut.stateCalls) != 1 {
		t.Fatalf("stateCalls = %d, want 1 UpdateFanOutState call", len(fanOut.stateCalls))
	}
	if !fanOut.stateCalls[0].ReplaceRemaining || len(fanOut.stateCalls[0].Remaining) != 0 {
		t.Fatalf("UpdateFanOutState = %+v, want ReplaceRemaining=true and Remaining=empty", fanOut.stateCalls[0])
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

func TestExtractAssetKeysSSMApplicationAndMavenCPEs(t *testing.T) {
	t.Parallel()

	depKeys, cpeKeys := ExtractAssetKeys([]facts.Envelope{
		{
			FactID:   "ssm-app-1",
			ScopeID:  "aws-ssm://111111111111/us-east-1",
			FactKind: cloud.SSMHostApplicationFactKind,
			Payload: map[string]any{
				"partition":      "aws",
				"account_id":     "111111111111",
				"region":         "us-east-1",
				"instance_id":    "i-ssm-1",
				"resource_type":  "AWS::EC2::Instance",
				"source_type":    "AWS:Application",
				"schema_version": "1.0",
				"capture_time":   "2026-04-01T11:45:00Z",
				"name":           "apache-tomcat",
				"version":        "9.0.31",
			},
		},
		{
			FactID:   "mvn-shindig-1",
			ScopeID:  "git-repository-scope:repository:java-svc",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":       "repository:java-svc",
				"relative_path": "pom.xml",
				"entity_type":   "Variable",
				"entity_name":   "org.apache.shindig:shindig-server",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "maven",
					"value":           "2.5.2",
				},
			},
		},
		{
			FactID:   "mvn-struts-unver",
			ScopeID:  "git-repository-scope:repository:java-svc",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":       "repository:java-svc",
				"relative_path": "pom.xml",
				"entity_type":   "Variable",
				"entity_name":   "org.apache.struts:struts2-core",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "maven",
				},
			},
		},
	})

	hasDep := func(kind, eco, lookup string) bool {
		return slices.ContainsFunc(depKeys, func(k AssetDependencyKey) bool {
			return k.KeyKind == kind && k.Ecosystem == eco && k.LookupKey == lookup
		})
	}
	if !hasDep(CatalogAssetKeyKindManifestName, "maven", "maven:org.apache.shindig:shindig-server") {
		t.Fatalf("missing maven manifest dependency key: %+v", depKeys)
	}

	wantCPEs := []AssetCPEKey{
		{CPEProductKey: "a:apache:shindig", CPE: "cpe:2.3:a:apache:shindig:2.5.2:*:*:*:*:*:*:*", Version: "2.5.2"},
		{CPEProductKey: "a:apache:struts", CPE: "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*", Version: ""},
		{CPEProductKey: "a:apache:tomcat", CPE: "cpe:2.3:a:apache:tomcat:9.0.31:*:*:*:*:*:*:*", Version: "9.0.31"},
	}
	for _, want := range wantCPEs {
		if !slices.Contains(cpeKeys, want) {
			t.Fatalf("ExtractAssetKeys missing AssetCPEKey %+v, got: %+v", want, cpeKeys)
		}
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

func TestPostWriteFanOutUnderCutoverKeepsSBOMHolderFanOut(t *testing.T) {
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
	loaded := evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.SBOMComponentFactKind},
	}
	writeRes := SupplyChainImpactWriteResult{
		FactsRetracted:        1,
		ChangedCVEIDs:         []string{"CVE-2026-1001"},
		DerivedCVEIDs:         []string{"CVE-2026-1001"},
		IdentityChangedCVEIDs: []string{"CVE-2026-1001"},
		IdentityReported:      true,
		EvidenceComplete:      true,
	}
	res, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, loaded, nil, writeRes, 42, fanout.InFlightAtLoadEnd{})
	if err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	// Stage 2B-3 SBOM arm: an sbom-attestation scope retracting components
	// must still reopen its attached oci_registry holder under cutover (the
	// attachment Ack only wakes deferred passes of the same scope, never an
	// already-succeeded OCI scope). Legacy vuln-intel:// holders stay
	// skipped: they converge through retraction, not reopen.
	if len(fanOut.findCalls) == 0 {
		t.Fatal("FindHolderScopes was not called for an sbom-attestation pass under cutover, want legacy SBOM holder fan-out")
	}
	if !slices.Equal(fanOut.reopened, []string{"oci_registry:ghcr.io/acme/web"}) {
		t.Fatalf("reopened holders = %v, want the attached oci_registry holder (vuln-intel holder skipped)", fanOut.reopened)
	}
	if !res.ReplayCleared || len(fanOut.clearCalls) != 1 {
		t.Fatalf("replayCleared=%v clearCalls=%d, want ClearReplayFlagIfStampSeen to run and clear on cutover SBOM pass", res.ReplayCleared, len(fanOut.clearCalls))
	}
	if _, stillOwed := fanOut.payload[PayloadKeyFanOutOwed]; stillOwed {
		t.Fatal("PayloadKeyFanOutOwed was not cleared under cutover")
	}
	if _, stillStamped := fanOut.payload[PayloadKeyFanOutOrigin]; stillStamped {
		t.Fatal("PayloadKeyFanOutOrigin was not consumed under cutover")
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

type fakeStage2B1EngagedLoader struct {
	factLoader       factload.FactLoader
	publicAdvisories []facts.Envelope
	targets          []AuthorizedScanImpactEvidence
	publications     []ScanImpactPublicationWitness
}

func (f fakeStage2B1EngagedLoader) ListAuthorizedSupplyChainImpactEvidence(
	ctx context.Context,
	_ reducercontract.Intent,
	staticExpansion AuthorizedStaticSupplyChainImpactExpansion,
) (AuthorizedSupplyChainImpactLoad, error) {
	pub := f.publicAdvisories
	if pub == nil {
		pub = []facts.Envelope{}
	}
	staticLoad, err := staticExpansion(ctx, f.factLoader, pub)
	if err != nil {
		return AuthorizedSupplyChainImpactLoad{}, err
	}
	return AuthorizedSupplyChainImpactLoad{
		ProtectionEngaged:    true,
		StaticEnvelopes:      staticLoad.Envelopes,
		SuppressionEnvelopes: staticLoad.SuppressionEnvelopes,
		Targets:              f.targets,
		ScanPublications:     f.publications,
		Complete:             true,
	}, nil
}

func TestFilterMatchingAuthorizedStaticAdvisoriesPreventsBudgetExhaustionAndDerivedLeak(t *testing.T) {
	t.Parallel()

	advisories := []facts.Envelope{
		{
			FactID:   "adv-match-pkg",
			ScopeID:  "vuln-intel://osv/npm",
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"advisory_id":       "ADV-LODASH-1",
				"cve_id":            "CVE-2026-LODASH",
				"ecosystem":         "npm",
				"package_name":      "lodash",
				"package_id":        "npm://registry.npmjs.org/lodash",
				"version_range_end": "4.17.21",
			},
		},
		{
			FactID:   "adv-match-cve",
			ScopeID:  "vuln-intel://osv/npm",
			FactKind: chain.VulnerabilityCVEFactKind,
			Payload:  map[string]any{"advisory_id": "ADV-LODASH-1", "cve_id": "CVE-2026-LODASH", "severity": "high", "cvss_score": 8.0},
		},
	}
	for i := range 15 {
		cve := fmt.Sprintf("CVE-2026-UNREL-%02d", i)
		advID := fmt.Sprintf("ADV-UNREL-%02d", i)
		advisories = append(advisories,
			facts.Envelope{
				FactID:   fmt.Sprintf("adv-unrel-pkg-%02d", i),
				ScopeID:  "vuln-intel://osv/npm",
				FactKind: chain.VulnerabilityAffectedPackageFactKind,
				Payload: map[string]any{
					"advisory_id":  advID,
					"cve_id":       cve,
					"ecosystem":    "npm",
					"package_name": fmt.Sprintf("unrelated-%02d", i),
					"package_id":   fmt.Sprintf("npm://registry.npmjs.org/unrelated-%02d", i),
				},
			},
			facts.Envelope{
				FactID:   fmt.Sprintf("adv-unrel-cve-%02d", i),
				ScopeID:  "vuln-intel://osv/npm",
				FactKind: chain.VulnerabilityCVEFactKind,
				Payload:  map[string]any{"advisory_id": advID, "cve_id": cve, "severity": "medium", "cvss_score": 5.0},
			},
		)
	}
	var seenCVEFilters [][]string
	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			{
				FactID:   "git-cons-lodash",
				ScopeID:  "git-repository-scope:repository:r-lodash",
				FactKind: correlation.PackageConsumptionFactKind,
				Payload: map[string]any{
					"repository_id": "repository:r-lodash",
					"package_id":    "npm://registry.npmjs.org/lodash",
					"version":       "4.17.20",
				},
			},
		},
		activeForFilter: func(f SupplyChainImpactFactFilter) []facts.Envelope {
			seenCVEFilters = append(seenCVEFilters, append([]string(nil), f.CVEIDs...))
			return nil
		},
	}
	derivedID := "image://derived/1111111111111111111111111111111111111111111111111111111111111111"
	scan := testutil.DerivedPartitionScan("scan-leak", derivedID, "gen-scan-1", "sha256:aaaa", "1.0")
	engaged := fakeStage2B1EngagedLoader{
		factLoader:       loader,
		publicAdvisories: advisories,
		targets: []AuthorizedScanImpactEvidence{{
			ScanTargetID:     derivedID,
			ScanGenerationID: "gen-scan-1",
			OSPackages:       []facts.Envelope{scan[0]},
			Analyses:         []facts.Envelope{scan[1]},
			Advisories:       []facts.Envelope{testutil.DerivedPartitionAdvisory("pub", "vuln-intel://nvd", "2.0")[0]},
			AuthorityDependencies: []AdvisoryAuthorityDependency{{
				Kind: "public_registration", ID: "reg-1", RevisionID: "1", AuthorityEpoch: 1,
				AdvisoryScopeEpoch: 1, AdvisoryScopeID: "vuln-intel://nvd", AdvisoryGenerationID: "g1",
				ConfigFingerprint: "cfg", ProviderID: "osv", TrustedSourceClass: "osv", ContentProfile: "supply_chain_impact_v1",
			}},
			Complete: true,
		}},
		publications: []ScanImpactPublicationWitness{{
			ScanTargetID: derivedID, ScanGenerationID: "gen-scan-1", BindingID: "b1", WorkItemID: "w1",
			AnalysisVersion: "v1", Complete: true,
		}},
	}
	port := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	writer := &recordingSupplyChainImpactWriter{}
	h := SupplyChainImpactHandler{
		FactLoader:                      loader,
		Writer:                          writer,
		FencingTokenIssuer:              newTestImpactFencingTokenIssuer(),
		AuthorizedEvidenceLoader:        engaged,
		RequireAuthorizedEvidenceLoader: true,
		CatalogAssetIndex:               port,
		AssetIndexBackfillEnabled:       true,
		AssetOwnedEvaluationEnabled:     true,
		EvidenceBudget:                  8,
	}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-git-engaged",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      "git-repository-scope:repository:r-lodash",
		GenerationID: "gen-git-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	for _, cves := range seenCVEFilters {
		for _, cve := range cves {
			if cve != "CVE-2026-LODASH" {
				t.Fatalf("unrelated CVE %q leaked into active evidence filter: %v", cve, cves)
			}
		}
	}
	if res.SubSignals["evidence_truncated_budget"] != 0 || writer.write.PartialEvidence {
		t.Fatalf("budget unexpectedly exhausted: subsignals=%+v partial=%v", res.SubSignals, writer.write.PartialEvidence)
	}
	if len(writer.write.ScanPublications) != 0 {
		t.Fatalf("derived ScanPublications leaked into git-repository-scope pass: %+v", writer.write.ScanPublications)
	}
	if len(writer.write.Findings) != 1 || writer.write.Findings[0].CVEID != "CVE-2026-LODASH" {
		t.Fatalf("Findings = %+v, want 1 static finding for CVE-2026-LODASH", writer.write.Findings)
	}
	for _, f := range writer.write.Findings {
		if f.ScanTargetID != "" {
			t.Fatalf("derived finding %+v leaked into git-repository-scope pass", f)
		}
	}
}

func TestEngagedAuthorizedNonDerivedImageWithRawOSFactsFailsClosedWithoutWipingKeys(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{{
			FactID:   "os-unreceipted-1",
			ScopeID:  "image:alpine:3.19",
			FactKind: chain.VulnerabilityOSPackageFactKind,
			Payload:  map[string]any{"package_id": "pkg:apk/alpine/openssl", "name": "openssl"},
		}},
	}
	engaged := fakeStage2B1EngagedLoader{factLoader: loader}
	h := SupplyChainImpactHandler{
		FactLoader:                      loader,
		Writer:                          &recordingSupplyChainImpactWriter{},
		FencingTokenIssuer:              newTestImpactFencingTokenIssuer(),
		AuthorizedEvidenceLoader:        engaged,
		RequireAuthorizedEvidenceLoader: true,
		CatalogAssetIndex:               port,
		AssetIndexBackfillEnabled:       true,
		AssetOwnedEvaluationEnabled:     true,
	}
	_, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-img-unreceipted",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      "image:alpine:3.19",
		GenerationID: "gen-img-1",
	})
	var covErr authorizedImpactCoverageIncompleteError
	if !errors.As(err, &covErr) || covErr.reason != "policy_unavailable" {
		t.Fatalf("Handle(image:alpine:3.19) error = %v, want authorizedImpactCoverageIncompleteError(policy_unavailable)", err)
	}
	if port.syncAssetCalls != 0 {
		t.Fatalf("SyncAssetKeys called %d times on failing unreceipted image scope, want 0 (must not wipe)", port.syncAssetCalls)
	}
}

func TestPostWriteFanOutDoesNotQueryCutoverReadyWhenDisabled(t *testing.T) {
	t.Parallel()

	newHandler := func(cutover, assetOwned, backfill bool) (*SupplyChainImpactHandler, *fakeCatalogAssetIndexPort) {
		port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
		h := &SupplyChainImpactHandler{
			FanOut:                      &stubFanOut{},
			CatalogAssetIndex:           port,
			VulnIntelCutoverEnabled:     cutover,
			AssetOwnedEvaluationEnabled: assetOwned,
			AssetIndexBackfillEnabled:   backfill,
		}
		return h, port
	}

	writeRes := SupplyChainImpactWriteResult{FactsRetracted: 1, ChangedCVEIDs: []string{"CVE-2026-1001"}, IdentityReported: true, EvidenceComplete: true}
	assetIntent := reducercontract.Intent{IntentID: "i-asset", ScopeID: "sbom-attestation:doc-1", GenerationID: "g1", Domain: reducercontract.DomainSupplyChainImpact}

	for _, tc := range []struct {
		name       string
		cutover    bool
		assetOwned bool
		backfill   bool
		intent     reducercontract.Intent
		wantCalls  int
	}{
		{name: "cutover_disabled", cutover: false, assetOwned: true, backfill: true, intent: assetIntent, wantCalls: 0},
		{name: "asset_owned_disabled", cutover: true, assetOwned: false, backfill: true, intent: assetIntent, wantCalls: 0},
		{name: "vuln_intel_scope", cutover: true, assetOwned: true, backfill: true, intent: reducercontract.Intent{IntentID: "i-vi", ScopeID: "vuln-intel://nvd/cve", GenerationID: "g1", Domain: reducercontract.DomainSupplyChainImpact}, wantCalls: 0},
		{name: "cutover_enabled_asset_scope", cutover: true, assetOwned: true, backfill: true, intent: assetIntent, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, port := newHandler(tc.cutover, tc.assetOwned, tc.backfill)
			if _, err := h.postWriteFanOutAndInvalidate(context.Background(), tc.intent, evidence.SupplyChainImpactLoadedEvidence{}, nil, writeRes, 1, fanout.InFlightAtLoadEnd{}); err != nil {
				t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
			}
			if port.cutoverReadyCalls != tc.wantCalls {
				t.Fatalf("IsCutoverReady calls = %d, want %d", port.cutoverReadyCalls, tc.wantCalls)
			}
		})
	}
}
