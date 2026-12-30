// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsUsesProviderAlertWithOwnedLockfileEvidence(t *testing.T) {
	t.Parallel()

	repoID := "repo://github/example/api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-1", repoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(168),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"dependency_scope":      "runtime",
		"relationship":          "transitive",
		"ghsa_ids":              []string{"GHSA-provider-0001"},
		"cve_ids":               []string{"CVE-2026-47138"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
		"severity":              "high",
		"cvss":                  map[string]any{"score": 8.1, "vector": "CVSS:3.1/AV:N/AC:L"},
		"updated_at":            "2026-05-26T12:00:00Z",
	})
	consumption := testutil.PackageConsumptionCorrelationEnvelope("consume-1", repoID, packageID, "package-lock.json")
	consumption.Payload["dependency_range"] = "3.0.3"
	consumption.Payload["dependency_path"] = []string{"ajv", "fast-uri"}
	consumption.Payload["dependency_depth"] = 2
	consumption.Payload["direct_dependency"] = false
	consumption.Payload["dependency_scope"] = "runtime"

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{alert, consumption})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.CVEID != "CVE-2026-47138" || got.AdvisoryID != "GHSA-provider-0001" {
		t.Fatalf("advisory identity = (%q, %q), want provider CVE and GHSA", got.CVEID, got.AdvisoryID)
	}
	if got.ObservedVersion != "3.0.3" || got.RequestedRange != "3.0.3" {
		t.Fatalf("version evidence = observed %q requested %q, want lockfile version", got.ObservedVersion, got.RequestedRange)
	}
	if got.VulnerableRange != "< 3.1.0" || got.FixedVersion != "3.1.0" {
		t.Fatalf("advisory range/fix = %q/%q, want provider vulnerable range and patched version", got.VulnerableRange, got.FixedVersion)
	}
	if !strings.Contains(strings.Join(got.EvidencePath, " -> "), facts.SecurityAlertRepositoryAlertFactKind) {
		t.Fatalf("EvidencePath = %#v, want provider alert evidence", got.EvidencePath)
	}
	if got.DetectionProfile != DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want %q", got.DetectionProfile, DetectionProfilePrecise)
	}
}

func TestBuildSupplyChainImpactFindingsConnectsProviderAlertRuntimeContext(t *testing.T) {
	t.Parallel()

	repoID := "repo://github/example/api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-runtime-context", repoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(171),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"dependency_scope":      "runtime",
		"relationship":          "transitive",
		"ghsa_ids":              []string{"GHSA-provider-runtime"},
		"cve_ids":               []string{"CVE-2026-47140"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
		"severity":              "high",
		"updated_at":            "2026-05-26T12:00:00Z",
	})
	consumption := testutil.PackageConsumptionCorrelationEnvelope("consume-runtime-context", repoID, packageID, "package-lock.json")
	consumption.Payload["dependency_range"] = "3.0.3"
	consumption.Payload["dependency_scope"] = "runtime"

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		alert,
		consumption,
		testutil.WorkloadIdentityImpactFact("workload-runtime-context", repoID, testutil.ImpactWorkloadID),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-runtime-context",
			repoID,
			testutil.ImpactServiceID,
			testutil.ImpactWorkloadID,
			string(servicecatalog.ServiceCatalogCorrelationExact),
			"matches",
			false,
		),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.ServiceIDs, testutil.ImpactServiceID)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.ServiceCatalogCorrelationFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "workload-runtime-context")
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "catalog-runtime-context")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
}

func TestBuildSupplyChainImpactFindingsConnectsProviderAlertRuntimeContextFromRepositoryScope(t *testing.T) {
	t.Parallel()

	repoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-runtime-repository-scope", repoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(172),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"dependency_scope":      "runtime",
		"relationship":          "transitive",
		"ghsa_ids":              []string{"GHSA-provider-runtime-scope"},
		"cve_ids":               []string{"CVE-2026-47141"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
		"severity":              "high",
		"updated_at":            "2026-05-26T12:00:00Z",
	})
	consumption := testutil.PackageConsumptionCorrelationEnvelope("consume-runtime-repository-scope", repoID, packageID, "package-lock.json")
	consumption.Payload["dependency_range"] = "3.0.3"
	consumption.Payload["dependency_scope"] = "runtime"
	workload := testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-runtime-repository-scope", repoID, testutil.ImpactWorkloadID)

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		alert,
		consumption,
		workload,
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.EvidencePath, reducercontract.WorkloadIdentityFactKind)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "workload-runtime-repository-scope")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
}

func TestBuildSupplyChainImpactFindingsConnectsProviderAlertRuntimeContextFromRelatedRepositoryScope(t *testing.T) {
	t.Parallel()

	repoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-runtime-related-repository-scope", repoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(173),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"dependency_scope":      "runtime",
		"relationship":          "transitive",
		"ghsa_ids":              []string{"GHSA-provider-runtime-related-scope"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
		"severity":              "high",
		"updated_at":            "2026-05-26T12:00:00Z",
	})
	consumption := testutil.PackageConsumptionCorrelationEnvelope("consume-runtime-related-repository-scope", repoID, packageID, "package-lock.json")
	consumption.Payload["dependency_range"] = "3.0.3"
	consumption.Payload["dependency_scope"] = "runtime"
	workload := testutil.WorkloadIdentityRepositoryScopeImpactFact("workload-runtime-related-repository-scope", repoID, testutil.ImpactWorkloadID)
	workload.ScopeID = "workload-identity-scope:temporary"
	workload.Payload["scope_id"] = workload.ScopeID

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		alert,
		consumption,
		workload,
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
}

func TestBuildSupplyChainImpactFindingsResolvesProviderAlertRepositoryScope(t *testing.T) {
	t.Parallel()

	providerRepoID := "security-alert:github:acme/api"
	canonicalRepoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-provider-repo", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(169),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "packages/client/package-lock.json",
		"dependency_scope":      "runtime",
		"relationship":          "transitive",
		"ghsa_ids":              []string{"GHSA-provider-0002"},
		"cve_ids":               []string{"CVE-2026-47139"},
		"vulnerable_range":      "<= 3.1.1",
		"patched_version":       "3.1.2",
		"severity":              "high",
		"updated_at":            "2026-05-26T12:00:00Z",
	})
	consumption := testutil.PackageConsumptionCorrelationEnvelope(
		"consume-provider-repo",
		canonicalRepoID,
		packageID,
		"packages/client/package-lock.json",
	)
	consumption.Payload["repository_name"] = "api"
	consumption.Payload["dependency_range"] = "3.0.3"

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{alert, consumption})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.RepositoryID != canonicalRepoID {
		t.Fatalf("RepositoryID = %q, want canonical repository id %q", got.RepositoryID, canonicalRepoID)
	}
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
}

func TestBuildSupplyChainImpactFindingsSkipsAmbiguousProviderRepositoryScope(t *testing.T) {
	t.Parallel()

	providerRepoID := "security-alert:github:acme/api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-provider-ambiguous", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(170),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "packages/client/package-lock.json",
		"ghsa_ids":              []string{"GHSA-provider-0003"},
		"vulnerable_range":      "<= 3.1.1",
		"patched_version":       "3.1.2",
	})
	firstConsumption := testutil.PackageConsumptionCorrelationEnvelope(
		"consume-provider-ambiguous-1",
		"repository:r_api_1",
		packageID,
		"packages/client/package-lock.json",
	)
	firstConsumption.Payload["repository_name"] = "api"
	firstConsumption.Payload["dependency_range"] = "3.0.3"
	secondConsumption := testutil.PackageConsumptionCorrelationEnvelope(
		"consume-provider-ambiguous-2",
		"repository:r_api_2",
		packageID,
		"packages/client/package-lock.json",
	)
	secondConsumption.Payload["repository_name"] = "api"
	secondConsumption.Payload["dependency_range"] = "3.0.3"

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{alert, firstConsumption, secondConsumption})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want no impact finding for ambiguous repository scope: %#v", got, findings)
	}
}

func TestSupplyChainImpactHandlerLoadsActiveEvidenceAndWritesFindings(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8),
			testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		},
		active: []facts.Envelope{
			testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if writer.calls != 1 {
		t.Fatalf("WriteSupplyChainImpactFindings() calls = %d, want 1", writer.calls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), strings.Join(supplyChainImpactFactKinds(), ","); got != want {
		t.Fatalf("ListFactsByKind() kinds = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[0].PackageIDs, ","), testutil.PackageID; got != want {
		t.Fatalf("active package IDs = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
}

func TestSupplyChainImpactHandlerKeepsProviderAlertsRepositoryScoped(t *testing.T) {
	t.Parallel()

	providerRepoID := "security-alert:github:acme/api"
	packageID := "npm://registry.npmjs.org/fast-uri"
	alert := testutil.SecurityAlertEnvelope("alert-provider-scope", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(171),
		"provider_state":        "open",
		"package_id":            packageID,
		"ecosystem":             "npm",
		"package_name":          "fast-uri",
		"manifest_path":         "package-lock.json",
		"repository_name":       "api",
		"cve_ids":               []string{"CVE-2026-47140"},
		"ghsa_ids":              []string{"GHSA-provider-0004"},
		"vulnerable_range":      "< 3.1.0",
		"patched_version":       "3.1.0",
	})
	unrelatedConsumption := testutil.PackageConsumptionCorrelationEnvelope(
		"consume-other-repo",
		"repository:r_other",
		packageID,
		"package-lock.json",
	)
	unrelatedConsumption.Payload["repository_name"] = "other"
	unrelatedConsumption.Payload["dependency_range"] = "3.0.3"
	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{alert},
		active: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-provider-scope", "CVE-2026-47140", 7.5),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-provider-scope",
				"CVE-2026-47140",
				packageID,
				"npm",
				"fast-uri",
				"< 3.1.0",
				"3.1.0",
			),
			unrelatedConsumption,
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-provider-scope",
		ScopeID:      providerRepoID,
		GenerationID: "generation-provider-scope",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if got := len(writer.write.Findings); got != 0 {
		t.Fatalf("len(writer.write.Findings) = %d, want no cross-repository provider-alert findings: %#v", got, writer.write.Findings)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 without same-repository dependency evidence", result.CanonicalWrites)
	}
}

func TestSupplyChainImpactHandlerLoadsActiveEvidenceFromPackageIdentity(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			packageRegistryPackageImpactFact("package-1", testutil.PackageID),
		},
		activeCalls: [][]facts.Envelope{
			{
				testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
				testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
			},
			{
				testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8),
			},
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "package-registry:npm:example",
		GenerationID: "generation-package",
		SourceSystem: "package_registry",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "package registry identity observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if got, want := strings.Join(loader.filters[0].PackageIDs, ","), testutil.PackageID; got != want {
		t.Fatalf("active package IDs = %q, want %q", got, want)
	}
	if got, want := len(loader.filters), 3; got != want {
		t.Fatalf("active evidence loads = %d, want %d", got, want)
	}
	if got, want := strings.Join(loader.filters[1].CVEIDs, ","), "CVE-2026-0001"; got != want {
		t.Fatalf("follow-up CVE IDs = %q, want %q", got, want)
	}
	// The alias arm (#10407) closes over the loaded cve fact's own aliases:
	// the cve fact aliases its own id, so the until-stable loop issues one
	// alias-closure probe that returns nothing new and the next filter is
	// empty.
	if got, want := strings.Join(loader.filters[2].AliasIDs, ","), "CVE-2026-0001"; got != want {
		t.Fatalf("alias follow-up IDs = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	findingtest.AssertSupplyChainImpactStatus(t, writer.write.Findings[0], SupplyChainImpactAffectedExact)
}
