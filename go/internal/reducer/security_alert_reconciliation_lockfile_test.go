// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
)

// This file stayed in the reducer root rather than moving with the rest of
// security_alert_reconciliation's tests into securityalert (issue #6061):
// every test here exercises real manifest/lockfile-dependency matching, which
// the securityalert package can no longer perform on its own —
// correlation.ExtractSecurityAlertManifestConsumptions (security_alert_manifest_dependency_match.go)
// is the root-owned bridge a securityalert package cannot import (it would be
// a reducer-root import from a family subpackage). These tests wire the same
// bridge production code uses via securityalert.ManifestConsumptionExtractor.

func TestBuildSecurityAlertReconciliationsUsesSupportedNpmLockfileEvidence(t *testing.T) {
	t.Parallel()

	repoID := "repo://github/acme/api"
	matchedPackageID := "npm://registry.npmjs.org/matched-lib"
	lockfilePackageID := "npm://registry.npmjs.org/lockfile-lib"
	providerOnlyPackageID := "npm://registry.npmjs.org/provider-only-lib"
	stalePackageID := "npm://registry.npmjs.org/stale-lib"
	observedAt := time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC)
	envelopes := []facts.Envelope{
		securityAlertEnvelope("alert-matched", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(10),
			"provider_state":        "open",
			"package_id":            matchedPackageID,
			"package_name":          "matched-lib",
			"ecosystem":             "npm",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-9471"},
			"ghsa_ids":              []string{"GHSA-synthetic-9471"},
			"vulnerable_range":      "<1.2.4",
			"patched_version":       "1.2.4",
		}),
		securityAlertEnvelope("alert-lockfile", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(11),
			"provider_state":        "open",
			"package_id":            lockfilePackageID,
			"package_name":          "lockfile-lib",
			"ecosystem":             "npm",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-9472"},
			"ghsa_ids":              []string{"GHSA-synthetic-9472"},
			"vulnerable_range":      "<2.3.5",
			"patched_version":       "2.3.5",
		}),
		securityAlertEnvelope("alert-provider-only", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(12),
			"provider_state":        "open",
			"package_id":            providerOnlyPackageID,
			"package_name":          "provider-only-lib",
			"ecosystem":             "npm",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-9473"},
			"ghsa_ids":              []string{"GHSA-synthetic-9473"},
			"vulnerable_range":      "<3.4.6",
			"patched_version":       "3.4.6",
		}),
		securityAlertEnvelope("alert-stale", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(13),
			"provider_state":        "open",
			"package_id":            stalePackageID,
			"package_name":          "stale-lib",
			"ecosystem":             "npm",
			"manifest_path":         "old-package-lock.json",
			"updated_at":            "2026-05-24T00:00:00Z",
			"cve_ids":               []string{"CVE-2026-9474"},
			"ghsa_ids":              []string{"GHSA-synthetic-9474"},
		}),
		packageConsumptionCorrelationEnvelope("consume-matched", repoID, matchedPackageID, "package-lock.json"),
		supplyChainImpactFindingEnvelope("impact-matched", repoID, matchedPackageID, "CVE-2026-9471", "affected_exact"),
		packageManifestDependencyFactWithMetadata(
			repoID,
			"api",
			"package-lock.json",
			"lockfile-lib",
			"npm",
			"2.3.4",
			observedAt,
			map[string]any{
				"section":           "package-lock",
				"lockfile":          true,
				"dependency_path":   []any{"root", "lockfile-lib"},
				"dependency_depth":  2,
				"direct_dependency": false,
			},
		),
		supplyChainImpactFindingEnvelope("impact-lockfile", repoID, lockfilePackageID, "CVE-2026-9472", "affected_exact"),
		packageConsumptionCorrelationEnvelope("consume-stale", repoID, stalePackageID, "package-lock.json"),
	}
	envelopes[len(envelopes)-1].ObservedAt = time.Date(2026, 5, 25, 11, 0, 0, 0, time.UTC)

	decisions := securityalert.BuildSecurityAlertReconciliations(envelopes, correlation.ExtractSecurityAlertManifestConsumptions)
	got := securityAlertDecisionsByFactID(decisions)

	if got["alert-matched"].Status != securityalert.SecurityAlertReconciliationMatched {
		t.Fatalf("matched status = %q, want matched", got["alert-matched"].Status)
	}
	lockfile := got["alert-lockfile"]
	if lockfile.Status != securityalert.SecurityAlertReconciliationMatched {
		t.Fatalf("lockfile status = %q, want matched; reason=%q", lockfile.Status, lockfile.Reason)
	}
	if got, want := lockfile.DependencyEvidenceID, "manifest-dep:"+repoID+":lockfile-lib"; got != want {
		t.Fatalf("lockfile DependencyEvidenceID = %q, want supported lockfile fact %q", got, want)
	}
	if got["alert-provider-only"].Status != securityalert.SecurityAlertReconciliationProviderOnly {
		t.Fatalf("provider-only status = %q, want provider_only", got["alert-provider-only"].Status)
	}
	if !strings.Contains(got["alert-provider-only"].Reason, "no matching owned dependency evidence") {
		t.Fatalf("provider-only reason = %q, want missing dependency evidence reason", got["alert-provider-only"].Reason)
	}
	if got["alert-stale"].Status != securityalert.SecurityAlertReconciliationStale {
		t.Fatalf("stale status = %q, want stale", got["alert-stale"].Status)
	}
}

func TestSecurityAlertReconciliationHandlerDefersPackageTriggeredLockfileEvidence(t *testing.T) {
	t.Parallel()

	repoID := "repo://github/acme/api"
	packageID := "npm://registry.npmjs.org/pending-lib"
	loader := &recordingSecurityAlertReconciliationFactLoader{
		scopeFacts: []facts.Envelope{
			packageRegistryPackageFact(
				packageID,
				"npm",
				"pending-lib",
				"",
				time.Date(2026, 5, 25, 9, 0, 0, 0, time.UTC),
			),
		},
		activeFacts: []facts.Envelope{
			securityAlertEnvelope("alert-pending", repoID, map[string]any{
				"provider":              "github_dependabot",
				"provider_alert_number": int64(14),
				"provider_state":        "open",
				"package_id":            packageID,
				"package_name":          "pending-lib",
				"ecosystem":             "npm",
				"manifest_path":         "package-lock.json",
				"cve_ids":               []string{"CVE-2026-9475"},
				"ghsa_ids":              []string{"GHSA-synthetic-9475"},
				"vulnerable_range":      "<4.5.7",
				"patched_version":       "4.5.7",
			}),
		},
		manifestFacts: []facts.Envelope{
			packageManifestDependencyFactWithMetadata(
				repoID,
				"api",
				"package-lock.json",
				"pending-lib",
				"npm",
				"4.5.6",
				time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC),
				map[string]any{
					"section":           "package-lock",
					"lockfile":          true,
					"dependency_path":   []any{"root", "pending-lib"},
					"dependency_depth":  2,
					"direct_dependency": false,
				},
			),
		},
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := securityalert.SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: correlation.ExtractSecurityAlertManifestConsumptions,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-package-triggered-reconciliation",
		ScopeID:      packageID,
		GenerationID: "package-generation-1",
		SourceSystem: "package_registry",
		Domain:       DomainSecurityAlertReconciliation,
		Cause:        "package registry identity observed",
		AttemptCount: 1,
	})
	if err == nil {
		t.Fatal("Handle() error = nil, want retryable pending-impact error")
	}
	if retryable, ok := err.(interface{ Retryable() bool }); !ok || !retryable.Retryable() {
		t.Fatalf("Handle() error = %T %v, want retryable pending-impact error", err, err)
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("Handle() error = %T %v, want an expected wait the reducer records as deferred", err, err)
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 while impact evidence is pending", writer.calls)
	}
	if got, want := strings.Join(loader.manifestEcosystems, ","), "npm"; got != want {
		t.Fatalf("manifest ecosystems = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.manifestPackageNames, ","), "pending-lib"; got != want {
		t.Fatalf("manifest package names = %q, want %q", got, want)
	}
}

func TestSecurityAlertReconciliationHandlerDefersProviderTriggeredPendingImpactEvidence(t *testing.T) {
	t.Parallel()

	repoID := "repo://github/acme/api"
	packageID := "npm://registry.npmjs.org/pending-provider-lib"
	loader := &recordingSecurityAlertReconciliationFactLoader{
		scopeFacts: []facts.Envelope{
			securityAlertEnvelope("alert-provider-pending-impact", repoID, map[string]any{
				"provider":              "github_dependabot",
				"provider_alert_number": int64(15),
				"provider_state":        "open",
				"package_id":            packageID,
				"package_name":          "pending-provider-lib",
				"ecosystem":             "npm",
				"manifest_path":         "package-lock.json",
				"cve_ids":               []string{"CVE-2026-9680"},
				"ghsa_ids":              []string{"GHSA-synthetic-9680"},
				"vulnerable_range":      "<8.9.1",
				"patched_version":       "8.9.1",
			}),
		},
		manifestFacts: []facts.Envelope{
			packageManifestDependencyFactWithMetadata(
				repoID,
				"api",
				"package-lock.json",
				"pending-provider-lib",
				"npm",
				"8.9.0",
				time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC),
				map[string]any{
					"section":           "package-lock",
					"lockfile":          true,
					"dependency_path":   []any{"root", "pending-provider-lib"},
					"dependency_depth":  2,
					"direct_dependency": false,
				},
			),
		},
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := securityalert.SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: correlation.ExtractSecurityAlertManifestConsumptions,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-provider-triggered-pending-impact",
		ScopeID:      repoID,
		GenerationID: "security-alert-generation-1",
		SourceSystem: "security_alert",
		Domain:       DomainSecurityAlertReconciliation,
		Cause:        "provider alert observed",
		AttemptCount: 1,
	})
	if err == nil {
		t.Fatal("Handle() error = nil, want retryable pending-impact error")
	}
	if retryable, ok := err.(interface{ Retryable() bool }); !ok || !retryable.Retryable() {
		t.Fatalf("Handle() error = %T %v, want retryable pending-impact error", err, err)
	}
	if !reducercontract.IsExpectedWait(err) {
		t.Fatalf("Handle() error = %T %v, want an expected wait the reducer records as deferred", err, err)
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 while provider-triggered impact evidence is pending", writer.calls)
	}
}

func TestSecurityAlertReconciliationHandlerUsesRepositoryFactsForLockfileScope(t *testing.T) {
	t.Parallel()

	providerRepoID := "security-alert:github:acme/api"
	canonicalRepoID := "repository:r_api"
	packageID := "npm://registry.npmjs.org/provider-scoped-lib"
	loader := &recordingSecurityAlertReconciliationFactLoader{
		scopeFacts: []facts.Envelope{
			securityAlertEnvelope("alert-provider-scope-lockfile", providerRepoID, map[string]any{
				"provider":              "github_dependabot",
				"provider_alert_number": int64(15),
				"provider_state":        "open",
				"package_id":            packageID,
				"package_name":          "provider-scoped-lib",
				"ecosystem":             "npm",
				"manifest_path":         "package-lock.json",
				"cve_ids":               []string{"CVE-2026-9550"},
				"ghsa_ids":              []string{"GHSA-synthetic-9550"},
			}),
		},
		activeFacts: []facts.Envelope{
			supplyChainImpactFindingEnvelope(
				"impact-provider-scope-lockfile",
				canonicalRepoID,
				packageID,
				"CVE-2026-9550",
				"affected_exact",
			),
		},
		repositoryFacts: []facts.Envelope{
			packageSourceRepositoryFact(
				canonicalRepoID,
				"api",
				"",
				false,
				time.Date(2026, 5, 25, 9, 30, 0, 0, time.UTC),
			),
		},
		manifestFacts: []facts.Envelope{
			packageManifestDependencyFactWithMetadata(
				canonicalRepoID,
				"",
				"package-lock.json",
				"provider-scoped-lib",
				"npm",
				"1.2.3",
				time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC),
				map[string]any{
					"section":           "package-lock",
					"lockfile":          true,
					"dependency_path":   []any{"provider-scoped-lib"},
					"dependency_depth":  1,
					"direct_dependency": true,
				},
			),
		},
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := securityalert.SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: correlation.ExtractSecurityAlertManifestConsumptions,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-provider-scope-lockfile",
		ScopeID:      providerRepoID,
		GenerationID: "security-alert-generation-1",
		SourceSystem: "security_alert",
		Domain:       DomainSecurityAlertReconciliation,
		Cause:        "provider alert observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("Handle() status = %q, want succeeded", result.Status)
	}
	if got, want := writer.write.Decisions[0].Status, securityalert.SecurityAlertReconciliationMatched; got != want {
		t.Fatalf("decision status = %q, want %q; reason=%q", got, want, writer.write.Decisions[0].Reason)
	}
	if got, want := writer.write.Decisions[0].RepositoryID, canonicalRepoID; got != want {
		t.Fatalf("decision RepositoryID = %q, want canonical repo id %q", got, want)
	}
	if got, want := loader.repositoryCalls, 1; got != want {
		t.Fatalf("ListActiveRepositoryFacts calls = %d, want %d", got, want)
	}
}

// TestSecurityAlertReconciliationHandlerEnforcesCanonicalRepositoryFilterForSupportsJoin
// reproduces #12420: in production, ListActiveSecurityAlertReconciliationFacts
// scopes the supply_chain_impact_finding_supports drain strictly to
// filter.RepositoryIDs (plus SecurityAlertSupportsKeyMatches). When a provider
// alert names a provider repository id (security-alert:github:acme/api) while
// impact findings are stored under canonical repository:r_api, Handle must
// load active repository facts BEFORE loadActiveEvidence and include the
// resolved canonical repository id in filter.RepositoryIDs.
func TestSecurityAlertReconciliationHandlerEnforcesCanonicalRepositoryFilterForSupportsJoin(t *testing.T) {
	t.Parallel()

	providerRepoID := "security-alert:github:acme/api"
	canonicalRepoID := "repository:r_api"
	otherCanonicalRepoID := "repository:r_other"
	observedAt := time.Date(2026, 5, 25, 10, 0, 0, 0, time.UTC)

	alertMatched := securityAlertEnvelope("alert-canonical-matched", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(21),
		"provider_state":        "open",
		"package_id":            "pkg:npm/lodash",
		"package_name":          "lodash",
		"ecosystem":             "npm",
		"manifest_path":         "package-lock.json",
		"vulnerable_range":      "<4.17.21",
		"patched_version":       "4.17.21",
		"ghsa_ids":              []string{"GHSA-35jh-r3h4-6jhm"},
	})
	alertVersionRange := securityAlertEnvelope("alert-canonical-version-range", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(22),
		"provider_state":        "open",
		"package_id":            "npm://registry.npmjs.org/semver",
		"package_name":          "semver",
		"ecosystem":             "npm",
		"manifest_path":         "package-lock.json",
		"vulnerable_range":      "<7.5.2",
		"patched_version":       "7.5.2",
		"cve_ids":               []string{"CVE-2022-25883"},
	})
	alertNegativeWrongAdvisory := securityAlertEnvelope("alert-canonical-unmatched", providerRepoID, map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(23),
		"provider_state":        "open",
		"package_id":            "npm://registry.npmjs.org/lodash",
		"package_name":          "lodash",
		"ecosystem":             "npm",
		"manifest_path":         "package-lock.json",
		"cve_ids":               []string{"CVE-2026-99999"},
	})

	impactConsolidatedNVD := supplyChainImpactFindingEnvelope(
		"impact-nvd-consolidated",
		canonicalRepoID,
		"npm://registry.npmjs.org/lodash",
		"CVE-2021-23337",
		"affected_exact",
	)
	impactConsolidatedNVD.Payload["advisory_id"] = "CVE-2021-23337"
	impactConsolidatedNVD.Payload["observed_version"] = "4.17.20"
	impactConsolidatedNVD.Payload["provenance"] = map[string]any{
		"advisory_sources": []map[string]any{
			{"source": "nvd", "advisory_id": "CVE-2021-23337"},
			{"source": "ghsa", "advisory_id": "GHSA-35jh-r3h4-6jhm"},
		},
	}

	impactSemverAffected := supplyChainImpactFindingEnvelope(
		"impact-semver-affected",
		canonicalRepoID,
		"npm://registry.npmjs.org/semver",
		"CVE-2022-25883",
		"affected_exact",
	)
	impactSemverAffected.Payload["observed_version"] = "7.5.1"

	impactSemverFixed := supplyChainImpactFindingEnvelope(
		"impact-semver-fixed",
		canonicalRepoID,
		"npm://registry.npmjs.org/semver",
		"CVE-2022-25883",
		"not_affected_known_fixed",
	)
	impactSemverFixed.Payload["observed_version"] = "7.5.4"

	// Negative control: an impact for the same package and advisory in a
	// different canonical repository must never be returned or matched.
	impactOtherRepo := supplyChainImpactFindingEnvelope(
		"impact-other-repo",
		otherCanonicalRepoID,
		"npm://registry.npmjs.org/lodash",
		"CVE-2026-99999",
		"affected_exact",
	)

	loader := &recordingSecurityAlertReconciliationFactLoader{
		enforceSupportsFilter: true,
		scopeFacts: []facts.Envelope{
			alertMatched,
			alertVersionRange,
			alertNegativeWrongAdvisory,
		},
		activeFacts: []facts.Envelope{
			impactConsolidatedNVD,
			impactSemverAffected,
			impactSemverFixed,
			impactOtherRepo,
		},
		repositoryFacts: []facts.Envelope{
			packageSourceRepositoryFact(
				canonicalRepoID,
				"api",
				"https://github.com/acme/api.git",
				false,
				observedAt.Add(-time.Hour),
			),
			packageSourceRepositoryFact(
				otherCanonicalRepoID,
				"other-service",
				"https://github.com/acme/other-service.git",
				false,
				observedAt.Add(-time.Hour),
			),
		},
		manifestFacts: []facts.Envelope{
			packageManifestDependencyFactWithMetadata(
				canonicalRepoID,
				"",
				"package-lock.json",
				"lodash",
				"npm",
				"4.17.20",
				observedAt,
				map[string]any{"section": "package-lock", "lockfile": true},
			),
			packageManifestDependencyFactWithMetadata(
				canonicalRepoID,
				"",
				"package-lock.json",
				"semver",
				"npm",
				"7.5.1",
				observedAt,
				map[string]any{"section": "package-lock", "lockfile": true},
			),
			packageManifestDependencyFactWithMetadata(
				canonicalRepoID,
				"",
				"package-lock.json",
				"semver",
				"npm",
				"7.5.4",
				observedAt,
				map[string]any{"section": "package-lock", "lockfile": true},
			),
		},
	}

	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := securityalert.SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: correlation.ExtractSecurityAlertManifestConsumptions,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-canonical-supports-join",
		ScopeID:      providerRepoID,
		GenerationID: "security-alert-generation-1",
		SourceSystem: "security_alert",
		Domain:       DomainSecurityAlertReconciliation,
		Cause:        "provider alert observed",
		AttemptCount: 3, // at attempt cap so genuine unmatched writes instead of deferring
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("Handle() status = %q, want succeeded", result.Status)
	}
	if got, want := loader.repositoryCalls, 1; got != want {
		t.Fatalf("ListActiveRepositoryFacts calls = %d, want %d", got, want)
	}
	if !stringSliceContains(loader.lastFilter.RepositoryIDs, canonicalRepoID) {
		t.Fatalf("filter.RepositoryIDs = %v, want canonical repository id %q included", loader.lastFilter.RepositoryIDs, canonicalRepoID)
	}
	if stringSliceContains(loader.lastFilter.RepositoryIDs, otherCanonicalRepoID) {
		t.Fatalf("filter.RepositoryIDs = %v, must not include unrelated repository id %q", loader.lastFilter.RepositoryIDs, otherCanonicalRepoID)
	}

	got := securityAlertDecisionsByFactID(writer.write.Decisions)
	matched := got["alert-canonical-matched"]
	if matched.Status != securityalert.SecurityAlertReconciliationMatched {
		t.Fatalf("alert-canonical-matched status = %q, want matched; reason=%q reason_code=%q", matched.Status, matched.Reason, matched.ReasonCode)
	}
	if matched.EshuImpactFindingID != "impact-nvd-consolidated" {
		t.Fatalf("alert-canonical-matched EshuImpactFindingID = %q, want impact-nvd-consolidated", matched.EshuImpactFindingID)
	}
	if matched.RepositoryID != canonicalRepoID {
		t.Fatalf("alert-canonical-matched RepositoryID = %q, want %q", matched.RepositoryID, canonicalRepoID)
	}

	versionRange := got["alert-canonical-version-range"]
	if versionRange.Status != securityalert.SecurityAlertReconciliationMatched {
		t.Fatalf("alert-canonical-version-range status = %q, want matched; reason=%q", versionRange.Status, versionRange.Reason)
	}
	if versionRange.EshuImpactFindingID != "impact-semver-affected" || versionRange.ObservedVersion != "7.5.1" {
		t.Fatalf("alert-canonical-version-range matched (%q, version=%q), want (impact-semver-affected, 7.5.1)", versionRange.EshuImpactFindingID, versionRange.ObservedVersion)
	}

	unmatched := got["alert-canonical-unmatched"]
	if unmatched.Status != securityalert.SecurityAlertReconciliationUnmatched {
		t.Fatalf("alert-canonical-unmatched status = %q, want unmatched (other repo's impact must not cross-match)", unmatched.Status)
	}
}

func stringSliceContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func securityAlertDecisionsByFactID(
	decisions []securityalert.SecurityAlertReconciliationDecision,
) map[string]securityalert.SecurityAlertReconciliationDecision {
	out := make(map[string]securityalert.SecurityAlertReconciliationDecision, len(decisions))
	for _, decision := range decisions {
		out[decision.ProviderAlertFactID] = decision
	}
	return out
}

type recordingSecurityAlertReconciliationFactLoader struct {
	scopeFacts            []facts.Envelope
	activeFacts           []facts.Envelope
	repositoryFacts       []facts.Envelope
	manifestFacts         []facts.Envelope
	manifestEcosystems    []string
	manifestPackageNames  []string
	repositoryCalls       int
	enforceSupportsFilter bool
	lastFilter            securityalert.SecurityAlertReconciliationFactFilter
}

func (l *recordingSecurityAlertReconciliationFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *recordingSecurityAlertReconciliationFactLoader) ListFactsByKind(
	context.Context,
	string,
	string,
	[]string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *recordingSecurityAlertReconciliationFactLoader) ListActiveSecurityAlertReconciliationFacts(
	_ context.Context,
	filter securityalert.SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	l.lastFilter = filter
	if !l.enforceSupportsFilter {
		return append([]facts.Envelope(nil), l.activeFacts...), nil
	}
	var out []facts.Envelope
	for _, env := range l.activeFacts {
		if env.FactKind != facts.ReducerSupplyChainImpactFindingFactKind {
			out = append(out, env)
			continue
		}
		repoID, _ := env.Payload["repository_id"].(string)
		if !stringSliceContains(filter.RepositoryIDs, repoID) {
			continue
		}
		if !securityalert.SecurityAlertSupportsKeyMatches(filter, env.Payload) {
			continue
		}
		out = append(out, env)
	}
	return out, nil
}

func (l *recordingSecurityAlertReconciliationFactLoader) ListActiveRepositoryFacts(
	context.Context,
) ([]facts.Envelope, error) {
	l.repositoryCalls++
	return append([]facts.Envelope(nil), l.repositoryFacts...), nil
}

func (l *recordingSecurityAlertReconciliationFactLoader) ListActivePackageManifestDependencyFacts(
	_ context.Context,
	ecosystems []string,
	packageNames []string,
) ([]facts.Envelope, error) {
	l.manifestEcosystems = append([]string(nil), ecosystems...)
	l.manifestPackageNames = append([]string(nil), packageNames...)
	return append([]facts.Envelope(nil), l.manifestFacts...), nil
}

type recordingSecurityAlertReconciliationWriter struct {
	calls int
	write securityalert.SecurityAlertReconciliationWrite
}

func (w *recordingSecurityAlertReconciliationWriter) WriteSecurityAlertReconciliations(
	_ context.Context,
	write securityalert.SecurityAlertReconciliationWrite,
) (securityalert.SecurityAlertReconciliationWriteResult, error) {
	w.calls++
	w.write = write
	return securityalert.SecurityAlertReconciliationWriteResult{CanonicalWrites: len(write.Decisions)}, nil
}
