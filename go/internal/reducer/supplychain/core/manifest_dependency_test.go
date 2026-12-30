// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

type manifestBackedSupplyChainImpactLoader struct {
	scopeFacts            []facts.Envelope
	activeFacts           []facts.Envelope
	repositoryFacts       []facts.Envelope
	manifestFacts         []facts.Envelope
	manifestRefusalErr    error
	jvmReachabilityFacts  []facts.Envelope
	repositoryCalls       int
	manifestRefusingCalls int
	jvmReachabilityCalls  int
	jvmFilters            []JVMReachabilityFactFilter
	manifestEcosystem     []string
	manifestNames         []string
	kindCalls             [][]string
	filters               []SupplyChainImpactFactFilter
}

func (s *manifestBackedSupplyChainImpactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *manifestBackedSupplyChainImpactLoader) ListFactsByKind(
	_ context.Context,
	_ string,
	_ string,
	kinds []string,
) ([]facts.Envelope, error) {
	s.kindCalls = append(s.kindCalls, append([]string(nil), kinds...))
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *manifestBackedSupplyChainImpactLoader) ListActiveSupplyChainImpactFacts(
	_ context.Context,
	filter SupplyChainImpactFactFilter,
) ([]facts.Envelope, bool, error) {
	s.filters = append(s.filters, filter)
	return append([]facts.Envelope(nil), s.activeFacts...), false, nil
}

func (s *manifestBackedSupplyChainImpactLoader) ListActiveRepositoryFacts(
	context.Context,
) ([]facts.Envelope, error) {
	s.repositoryCalls++
	return append([]facts.Envelope(nil), s.repositoryFacts...), nil
}

func (s *manifestBackedSupplyChainImpactLoader) ListActiveJVMReachabilityFacts(
	_ context.Context,
	filter JVMReachabilityFactFilter,
) ([]facts.Envelope, error) {
	s.jvmReachabilityCalls++
	s.jvmFilters = append(s.jvmFilters, filter)
	return append([]facts.Envelope(nil), s.jvmReachabilityFacts...), nil
}

func TestSupplyChainImpactHandlerUsesManifestDependencyBeforeRegistryCorrelation(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 26, 8, 0, 0, 0, time.UTC)
	loader := &manifestBackedSupplyChainImpactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-undici", "CVE-2026-0001", 7.5),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-undici",
				"CVE-2026-0001",
				"npm://registry.npmjs.org/undici",
				"npm",
				"undici",
				"6.23.0",
				"6.23.1",
			),
		},
		manifestFacts: []facts.Envelope{
			testutil.PackageManifestDependencyFactWithMetadata(
				testutil.RepositoryID,
				"api",
				"package-lock.json",
				"undici",
				"npm",
				"6.23.0",
				observedAt,
				map[string]any{
					"section":           "package-lock",
					"lockfile":          true,
					"dependency_path":   []any{"fetch-client", "undici"},
					"dependency_depth":  2,
					"direct_dependency": false,
				},
			),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact-undici",
		ScopeID:      "vuln-intel://osv/npm/undici@6.23.0",
		GenerationID: "generation-impact-undici",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.manifestRefusingCalls != 1 {
		t.Fatalf("ListActivePackageManifestDependencyFactsWithRefusals() calls = %d, want 1", loader.manifestRefusingCalls)
	}
	if got, want := strings.Join(loader.manifestEcosystem, ","), "npm"; got != want {
		t.Fatalf("manifest ecosystems = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.manifestNames, ","), "undici"; got != want {
		t.Fatalf("manifest names = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	finding := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, finding, SupplyChainImpactAffectedExact)
	if finding.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", finding.RepositoryID, testutil.RepositoryID)
	}
	if finding.ObservedVersion != "6.23.0" {
		t.Fatalf("ObservedVersion = %q, want lockfile version 6.23.0", finding.ObservedVersion)
	}
	if !strings.Contains(strings.Join(finding.EvidencePath, " -> "), factload.FactKindContentEntity) {
		t.Fatalf("EvidencePath = %#v, want content_entity source dependency evidence", finding.EvidencePath)
	}
}

func TestSupplyChainImpactHandlerUsesRepositoryScopedSecurityAlertLockfileEvidence(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 26, 9, 0, 0, 0, time.UTC)
	providerRepoID := "security-alert:github:acme/api"
	canonicalRepoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	loader := &manifestBackedSupplyChainImpactLoader{
		scopeFacts: []facts.Envelope{
			testutil.SecurityAlertEnvelope("alert-provider-lockfile", providerRepoID, map[string]any{
				"provider":              "github_dependabot",
				"provider_alert_number": int64(172),
				"provider_state":        "open",
				"package_id":            packageID,
				"ecosystem":             "npm",
				"package_name":          "fast-uri",
				"manifest_path":         "package-lock.json",
				"dependency_scope":      "runtime",
				"relationship":          "transitive",
				"ghsa_ids":              []string{"GHSA-provider-9670"},
				"cve_ids":               []string{"CVE-2026-9670"},
				"vulnerable_range":      "< 3.1.0",
				"patched_version":       "3.1.0",
				"severity":              "high",
				"updated_at":            "2026-05-26T12:00:00Z",
			}),
		},
		activeFacts: []facts.Envelope{
			testutil.WorkloadIdentityImpactFact("workload-provider-lockfile", canonicalRepoID, "workload:api"),
			testutil.ServiceCatalogCorrelationImpactFact(
				"catalog-provider-lockfile",
				canonicalRepoID,
				"service:api",
				"workload:api",
				string(servicecatalog.ServiceCatalogCorrelationExact),
				"matches",
				false,
			),
		},
		repositoryFacts: []facts.Envelope{
			testutil.PackageSourceRepositoryFact(
				canonicalRepoID,
				"api",
				"https://github.com/acme/api",
				false,
				observedAt,
			),
		},
		manifestFacts: []facts.Envelope{
			testutil.PackageManifestDependencyFactWithMetadata(
				canonicalRepoID,
				"",
				"package-lock.json",
				"fast-uri",
				"npm",
				"3.0.3",
				observedAt.Add(time.Minute),
				map[string]any{
					"section":           "package-lock",
					"lockfile":          true,
					"dependency_scope":  "runtime",
					"dependency_path":   []any{"ajv", "fast-uri"},
					"dependency_depth":  2,
					"direct_dependency": false,
				},
			),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-provider-lockfile",
		ScopeID:      providerRepoID,
		GenerationID: "security-alert-generation-967",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if loader.repositoryCalls != 1 {
		t.Fatalf("ListActiveRepositoryFacts() calls = %d, want 1", loader.repositoryCalls)
	}
	if loader.manifestRefusingCalls != 1 {
		t.Fatalf("ListActivePackageManifestDependencyFactsWithRefusals() calls = %d, want 1", loader.manifestRefusingCalls)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d: %#v", got, want, writer.write.Findings)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	finding := writer.write.Findings[0]
	if finding.RepositoryID != canonicalRepoID {
		t.Fatalf("RepositoryID = %q, want canonical repository id %q", finding.RepositoryID, canonicalRepoID)
	}
	findingtest.AssertSupplyChainImpactStatus(t, finding, SupplyChainImpactAffectedExact)
	if finding.ObservedVersion != "3.0.3" {
		t.Fatalf("ObservedVersion = %q, want lockfile version 3.0.3", finding.ObservedVersion)
	}
	testutil.AssertContainsString(t, finding.WorkloadIDs, "workload:api")
	testutil.AssertContainsString(t, finding.ServiceIDs, "service:api")
	testutil.AssertContainsString(t, finding.EvidenceFactIDs, "workload-provider-lockfile")
	testutil.AssertContainsString(t, finding.EvidenceFactIDs, "catalog-provider-lockfile")
	testutil.AssertNotContainsString(t, finding.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, finding.MissingEvidence, "service evidence missing")
	if !strings.Contains(strings.Join(finding.EvidencePath, " -> "), factload.FactKindContentEntity) {
		t.Fatalf("EvidencePath = %#v, want manifest dependency evidence", finding.EvidencePath)
	}
}

func TestBuildSupplyChainImpactFindingsUsesProviderAlertManifestDependencyEvidence(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 26, 10, 0, 0, 0, time.UTC)
	providerRepoID := "security-alert:github:acme/api"
	canonicalRepoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-provider-manifest", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(173),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"ghsa_ids":              []string{"GHSA-provider-9671"},
		"cve_ids":               []string{"CVE-2026-9671"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
	})
	repository := testutil.PackageSourceRepositoryFact(
		canonicalRepoID,
		"api",
		"https://github.com/acme/api",
		false,
		observedAt,
	)
	dependency := testutil.PackageManifestDependencyFactWithMetadata(
		canonicalRepoID,
		"",
		"package-lock.json",
		"fast-uri",
		"npm",
		"3.0.3",
		observedAt.Add(time.Minute),
		map[string]any{
			"section":          "package-lock",
			"lockfile":         true,
			"dependency_scope": "runtime",
		},
	)

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{alert, repository, dependency})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	if findings[0].RepositoryID != canonicalRepoID {
		t.Fatalf("RepositoryID = %q, want canonical repository id %q", findings[0].RepositoryID, canonicalRepoID)
	}
	findingtest.AssertSupplyChainImpactStatus(t, findings[0], SupplyChainImpactAffectedExact)
}

func BenchmarkAddManifestDependencySupplyChainConsumption(b *testing.B) {
	observedAt := time.Date(2026, 5, 26, 8, 30, 0, 0, time.UTC)
	affectedPackages := make(map[string][]supplychainmodel.AffectedPackage, 1)
	envelopes := make([]facts.Envelope, 0, 200)
	for i := 0; i < 200; i++ {
		packageName := "package-" + strings.Repeat("x", i%8) + string(rune('a'+i%26))
		packageID := "npm://registry.npmjs.org/" + packageName
		affectedPackages["CVE-2026-0001"] = append(affectedPackages["CVE-2026-0001"], supplychainmodel.AffectedPackage{
			FactID:    "affected-" + packageName,
			CVEID:     "CVE-2026-0001",
			PackageID: packageID,
			Ecosystem: "npm",
			Name:      packageName,
		})
		envelopes = append(envelopes, testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"api",
			"package-lock.json",
			packageName,
			"npm",
			"1.0.0",
			observedAt,
			map[string]any{"lockfile": true},
		))
	}

	b.ReportAllocs()
	for b.Loop() {
		index := &evaluate.SupplyChainImpactIndex{
			AffectedPackages: affectedPackages,
			Consumption:      map[string][]supplychainmodel.PackageConsumption{},
		}
		evaluate.AddManifestDependencySupplyChainConsumption(index, envelopes)
	}
}
