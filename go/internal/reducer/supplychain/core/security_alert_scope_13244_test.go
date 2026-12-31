// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestIsolateAssetOwnedEnvelopesPreservesSecurityAlertManifestViaRepositoryFact13244(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "alert-widget",
			ScopeID:  "security-alert:github:org:acme",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":          "github_dependabot",
				"provider_alert_id": "101",
				"provider_state":    "open",
				"repository_id":     "security-alert:github:acme/widget",
				"repository_name":   "widget",
				"package_id":        "npm://registry.npmjs.org/axios",
				"package_name":      "axios",
				"ecosystem":         "npm",
			},
		},
		{
			FactID:   "repo-widget",
			ScopeID:  "git-repository-scope:repository:r_widget",
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repository:r_widget",
				"name":    "widget",
			},
		},
		{
			FactID:   "repo-other",
			ScopeID:  "git-repository-scope:repository:r_other",
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id": "repository:r_other",
				"name":    "other",
			},
		},
		// Real git parser content_entity facts carry only repo_id (no repository_name).
		{
			FactID:   "manifest-widget",
			ScopeID:  "git-repository-scope:repository:r_widget",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_widget",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
		{
			FactID:   "manifest-other",
			ScopeID:  "git-repository-scope:repository:r_other",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_other",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
		// Real package_consumption facts may omit repository_name and rely on repo_id.
		{
			FactID:   "cons-widget",
			ScopeID:  "git-repository-scope:repository:r_widget",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id": "repository:r_widget",
				"package_id":    "npm://registry.npmjs.org/axios",
			},
		},
		{
			FactID:   "cons-other",
			ScopeID:  "git-repository-scope:repository:r_other",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id": "repository:r_other",
				"package_id":    "npm://registry.npmjs.org/axios",
			},
		},
	}

	got := isolateAssetOwnedEnvelopes("security-alert:github:org:acme", envelopes)
	ids := make([]string, 0, len(got))
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	if !slices.Contains(ids, "manifest-widget") {
		t.Fatalf("isolateAssetOwnedEnvelopes dropped canonical-repo manifest-widget: got %v", ids)
	}
	if !slices.Contains(ids, "cons-widget") {
		t.Fatalf("isolateAssetOwnedEnvelopes dropped canonical-repo cons-widget: got %v", ids)
	}
	if slices.Contains(ids, "manifest-other") || slices.Contains(ids, "cons-other") {
		t.Fatalf("isolateAssetOwnedEnvelopes leaked foreign repo envelopes: got %v", ids)
	}
}

type recordingSecurityAlertAssetLoader13244 struct {
	stubSupplyChainImpactFactLoader
	repositories              []facts.Envelope
	manifestDependencies      []facts.Envelope
	manifestRequestedPackages []string
	pythonFoldedRepos         []string
}

func (l *recordingSecurityAlertAssetLoader13244) ListActiveRepositoryFacts(_ context.Context) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.repositories...), nil
}

func (l *recordingSecurityAlertAssetLoader13244) ListActivePackageManifestDependencyFactsWithRefusals(
	_ context.Context,
	_ []string,
	packageNames []string,
) ([]facts.Envelope, bool, error) {
	l.manifestRequestedPackages = append(l.manifestRequestedPackages, packageNames...)
	return l.manifestDependencies, false, nil
}

func (l *recordingSecurityAlertAssetLoader13244) FoldPythonReachabilityFiles(
	_ context.Context,
	_ string,
	_ string,
	_ string,
	payloadValues []string,
	_ contractsupply.FileFoldSnapshot,
) (int, int64, error) {
	l.pythonFoldedRepos = append(l.pythonFoldedRepos, payloadValues...)
	return 0, 0, nil
}

func (l *recordingSecurityAlertAssetLoader13244) ListActiveJVMReachabilityFacts(
	_ context.Context,
	_ []string,
) ([]facts.Envelope, error) {
	return nil, nil
}

func TestSupplyChainImpactHandlerAssetOwnedSecurityAlertProducesFindingAndBoundedInterest13244(t *testing.T) {
	t.Parallel()

	openAlert := testutil.SecurityAlertEnvelope("alert-open-widget", "security-alert:github:acme/widget", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(201),
		"provider_state":        "open",
		"repository_name":       "widget",
		"package_id":            "npm://registry.npmjs.org/axios",
		"ecosystem":             "npm",
		"package_name":          "axios",
		"manifest_path":         "package-lock.json",
		"cve_ids":               []string{"CVE-2026-13244"},
		"ghsa_ids":              []string{"GHSA-1324-4000-0001"},
		"vulnerable_range":      "< 1.8.0",
		"patched_version":       "1.8.0",
		"severity":              "high",
	})
	openAlert.ScopeID = "security-alert:github:org:acme"

	closedAlert := testutil.SecurityAlertEnvelope("alert-fixed-other", "security-alert:github:acme/closed-repo", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(202),
		"provider_state":        "fixed",
		"repository_name":       "closed-repo",
		"package_id":            "pypi://pypi.org/closed-only-pkg",
		"ecosystem":             "pypi",
		"package_name":          "closed-only-pkg",
		"manifest_path":         "requirements.txt",
		"cve_ids":               []string{"CVE-2026-13245"},
		"vulnerable_range":      "< 2.0.0",
		"patched_version":       "2.0.0",
		"severity":              "medium",
	})
	closedAlert.ScopeID = "security-alert:github:org:acme"

	// Over-cap (>1024) container image identities for the alerted repo should NOT
	// force cross_scope_interest_unbounded=true on a security-alert scope because
	// security-alert scopes join container_image_identity and ci_cd_run_correlation
	// strictly by repository_id.
	active := make([]facts.Envelope, 0, reducercontract.MaxCrossScopeTargetingKeys+16)
	for i := 0; i <= reducercontract.MaxCrossScopeTargetingKeys+5; i++ {
		active = append(active, facts.Envelope{
			FactID:   fmt.Sprintf("cii-%04d", i),
			ScopeID:  "oci-registry://registry.example.com",
			FactKind: reducercontract.ContainerImageIdentityFactKind,
			Payload: map[string]any{
				"repository_id": "repository:r_widget",
				"digest":        fmt.Sprintf("sha256:%064x", i+1),
				"image_ref":     fmt.Sprintf("registry.example.com/widget:v%d", i),
			},
		})
	}
	// Add a PyPI consumption on a foreign repo to confirm security-alert scoping
	// drops foreign repos before Python reachability folds them.
	active = append(active, facts.Envelope{
		FactID:   "cons-foreign-pypi",
		ScopeID:  "git-repository-scope:repository:r_foreign",
		FactKind: correlation.PackageConsumptionFactKind,
		Payload: map[string]any{
			"repository_id": "repository:r_foreign",
			"ecosystem":     "pypi",
			"package_id":    "pypi://pypi.org/requests",
		},
	})

	loader := &recordingSecurityAlertAssetLoader13244{
		stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
			scopeFacts: []facts.Envelope{openAlert, closedAlert},
			active:     active,
		},
		repositories: []facts.Envelope{
			{
				FactID:   "repo-widget",
				ScopeID:  "git-repository-scope:repository:r_widget",
				FactKind: "repository",
				Payload:  map[string]any{"repo_id": "repository:r_widget", "name": "widget"},
			},
			{
				FactID:   "repo-foreign",
				ScopeID:  "git-repository-scope:repository:r_foreign",
				FactKind: "repository",
				Payload:  map[string]any{"repo_id": "repository:r_foreign", "name": "foreign"},
			},
		},
		manifestDependencies: []facts.Envelope{
			{
				FactID:   "manifest-widget-axios",
				ScopeID:  "git-repository-scope:repository:r_widget",
				FactKind: factload.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         "repository:r_widget",
					"relative_path":   "package-lock.json",
					"entity_type":     "Variable",
					"entity_name":     "axios",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
				},
			},
			{
				FactID:   "manifest-foreign-axios",
				ScopeID:  "git-repository-scope:repository:r_foreign",
				FactKind: factload.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         "repository:r_foreign",
					"relative_path":   "package-lock.json",
					"entity_type":     "Variable",
					"entity_name":     "axios",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
				},
			},
		},
	}

	writer := &recordingSupplyChainImpactWriter{}
	catalogStub := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer:          newTestImpactFencingTokenIssuer(),
		FactLoader:                  loader,
		Writer:                      writer,
		CatalogAssetIndex:           catalogStub,
		AssetOwnedEvaluationEnabled: true,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sec-alert-13244",
		ScopeID:      "security-alert:github:org:acme",
		GenerationID: "gen-13244",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.write.Findings) != 1 {
		t.Fatalf("len(writer.write.Findings) = %d, want 1 (alert-backed finding for repository:r_widget): %#v", len(writer.write.Findings), writer.write.Findings)
	}
	got := writer.write.Findings[0]
	if got.RepositoryID != "repository:r_widget" || got.CVEID != "CVE-2026-13244" {
		t.Fatalf("finding = (%q, %q), want (repository:r_widget, CVE-2026-13244)", got.RepositoryID, got.CVEID)
	}
	if slices.Contains(loader.manifestRequestedPackages, "closed-only-pkg") {
		t.Fatalf("manifest dependency loader queried fixed alert package closed-only-pkg: %v", loader.manifestRequestedPackages)
	}
	if len(loader.pythonFoldedRepos) > 0 {
		t.Fatalf("python reachability folded repos %v despite zero open PyPI alerts", loader.pythonFoldedRepos)
	}
	if res.CrossScopeInterest == nil {
		t.Fatal("CrossScopeInterest = nil, want bounded repository-keyed interest")
	}
	if res.CrossScopeInterest.Unbounded {
		t.Fatalf("CrossScopeInterest.Unbounded = true, want false (got %+v)", res.CrossScopeInterest)
	}
	if !res.CrossScopeInterest.ProducerRelevant {
		t.Fatalf("CrossScopeInterest.ProducerRelevant = false, want true (got %+v)", res.CrossScopeInterest)
	}
	if !slices.Contains(res.CrossScopeInterest.RepositoryIDs, "r_widget") {
		t.Fatalf("CrossScopeInterest.RepositoryIDs = %v, want normalized r_widget", res.CrossScopeInterest.RepositoryIDs)
	}
	for _, id := range res.CrossScopeInterest.RepositoryIDs {
		if id == "r_foreign" || id == "repository:r_foreign" || id == "git-repository-scope:repository:r_foreign" {
			t.Fatalf("CrossScopeInterest.RepositoryIDs leaked foreign repo %q: %v", id, res.CrossScopeInterest.RepositoryIDs)
		}
		if id == "git-repository-scope:security-alert:github:acme/widget" {
			t.Fatalf("CrossScopeInterest.RepositoryIDs leaked synthetic security-alert repo %q: %v", id, res.CrossScopeInterest.RepositoryIDs)
		}
	}
	if len(res.CrossScopeInterest.Digests) != 0 || len(res.CrossScopeInterest.ImageRefs) != 0 {
		t.Fatalf("security-alert CrossScopeInterest should carry repository IDs only, got digests=%d image_refs=%d", len(res.CrossScopeInterest.Digests), len(res.CrossScopeInterest.ImageRefs))
	}

	// Producer-consumer quiescence proof: unrelated repo completions must not
	// overlap this pass's bounded CrossScopeInterest (preventing self-re-enqueue
	// loops), while an alerted repo completion does overlap, and a second pass
	// converges to identical findings and bounded interest.
	unrelatedChanged := reducercontract.BuildCrossScopeChangedKeys(
		[]string{"sha256:0000000000000000000000000000000000000000000000000000000000000001"},
		[]string{"registry.example.com/foreign:v1"},
		[]string{"repository:r_foreign"},
		false,
	)
	for _, repo := range unrelatedChanged.RepositoryIDs {
		if slices.Contains(res.CrossScopeInterest.RepositoryIDs, repo) {
			t.Fatalf("unrelated producer repo %q overlapped security-alert interest %v", repo, res.CrossScopeInterest.RepositoryIDs)
		}
	}
	alertedChanged := reducercontract.BuildCrossScopeChangedKeys(nil, nil, []string{"repository:r_widget"}, false)
	matchedAlerted := false
	for _, repo := range alertedChanged.RepositoryIDs {
		if slices.Contains(res.CrossScopeInterest.RepositoryIDs, repo) {
			matchedAlerted = true
			break
		}
	}
	if !matchedAlerted {
		t.Fatalf("alerted producer changed keys %v did not overlap security-alert interest %v", alertedChanged.RepositoryIDs, res.CrossScopeInterest.RepositoryIDs)
	}
	res2, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sec-alert-13244-pass2",
		ScopeID:      "security-alert:github:org:acme",
		GenerationID: "gen-13244",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	})
	if err != nil {
		t.Fatalf("second pass Handle() error = %v", err)
	}
	if res2.CrossScopeInterest == nil || res2.CrossScopeInterest.Unbounded || !slices.Equal(res2.CrossScopeInterest.RepositoryIDs, res.CrossScopeInterest.RepositoryIDs) {
		t.Fatalf("second pass CrossScopeInterest = %+v, want identical bounded %+v", res2.CrossScopeInterest, res.CrossScopeInterest)
	}
	if len(writer.write.Findings) != 1 || writer.write.Findings[0].RepositoryID != "repository:r_widget" {
		t.Fatalf("second pass Findings = %#v, want stable single finding for repository:r_widget", writer.write.Findings)
	}
}

func TestSupplyChainImpactHandlerAllClosedSecurityAlertsStayScopedAndIrrelevant13244(t *testing.T) {
	t.Parallel()

	closedAlert := testutil.SecurityAlertEnvelope("alert-fixed-only", "security-alert:github:acme/widget", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(301),
		"provider_state":        "fixed",
		"repository_name":       "widget",
		"package_id":            "npm://registry.npmjs.org/axios",
		"ecosystem":             "npm",
		"package_name":          "axios",
		"manifest_path":         "package-lock.json",
		"cve_ids":               []string{"CVE-2026-13246"},
		"vulnerable_range":      "< 1.8.0",
		"patched_version":       "1.8.0",
	})
	closedAlert.ScopeID = "security-alert:github:org:acme"

	loader := &recordingSecurityAlertAssetLoader13244{
		stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
			scopeFacts: []facts.Envelope{closedAlert},
			active: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-unrelated", "CVE-2026-13246", 7.5),
				testutil.VulnerabilityAffectedPackageFact("aff-unrelated", "CVE-2026-13246", "npm://registry.npmjs.org/axios", "npm", "axios", "< 1.8.0", "1.8.0"),
				testutil.PackageConsumptionCorrelationEnvelope("cons-unrelated", "repository:r_foreign", "npm://registry.npmjs.org/axios", "package-lock.json"),
			},
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	catalogStub := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer:          newTestImpactFencingTokenIssuer(),
		FactLoader:                  loader,
		Writer:                      writer,
		CatalogAssetIndex:           catalogStub,
		AssetOwnedEvaluationEnabled: true,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sec-alert-all-closed-13244",
		ScopeID:      "security-alert:github:org:acme",
		GenerationID: "gen-all-closed-13244",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.write.Findings) != 0 {
		t.Fatalf("len(Findings) = %d, want 0 for all-fixed alerts", len(writer.write.Findings))
	}
	if len(loader.manifestRequestedPackages) != 0 {
		t.Fatalf("all-fixed alerts should not query manifest dependencies, got %v", loader.manifestRequestedPackages)
	}
	if res.CrossScopeInterest == nil || res.CrossScopeInterest.Unbounded || res.CrossScopeInterest.ProducerRelevant {
		t.Fatalf("all-fixed alerts CrossScopeInterest = %+v, want bounded ProducerRelevant=false", res.CrossScopeInterest)
	}
}

func TestSupplyChainImpactPythonReachabilityFoldsOnlyPyPIAlertRepos13244(t *testing.T) {
	t.Parallel()

	npmAlert := testutil.SecurityAlertEnvelope("alert-npm", "security-alert:github:acme/npm-repo", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(401),
		"provider_state":        "open",
		"repository_name":       "npm-repo",
		"package_id":            "npm://registry.npmjs.org/axios",
		"ecosystem":             "npm",
		"package_name":          "axios",
		"manifest_path":         "package-lock.json",
		"cve_ids":               []string{"CVE-2026-14001"},
		"vulnerable_range":      "< 1.8.0",
		"patched_version":       "1.8.0",
	})
	npmAlert.ScopeID = "security-alert:github:org:acme"

	pypiAlert := testutil.SecurityAlertEnvelope("alert-pypi", "security-alert:github:acme/py-repo", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(402),
		"provider_state":        "open",
		"repository_name":       "py-repo",
		"package_id":            "pypi://pypi.org/requests",
		"ecosystem":             "pypi",
		"package_name":          "requests",
		"manifest_path":         "requirements.txt",
		"cve_ids":               []string{"CVE-2026-14002"},
		"vulnerable_range":      "< 2.32.0",
		"patched_version":       "2.32.0",
	})
	pypiAlert.ScopeID = "security-alert:github:org:acme"

	loader := &recordingSecurityAlertAssetLoader13244{
		stubSupplyChainImpactFactLoader: stubSupplyChainImpactFactLoader{
			scopeFacts: []facts.Envelope{npmAlert, pypiAlert},
			active: []facts.Envelope{
				{
					FactID:   "aff-py",
					ScopeID:  "vuln-intel://osv/pypi/requests",
					FactKind: chain.VulnerabilityAffectedPackageFactKind,
					Payload: map[string]any{
						"cve_id":      "CVE-2026-14002",
						"advisory_id": "CVE-2026-14002",
						"package_id":  "pypi://pypi.org/requests",
						"ecosystem":   "pypi",
						"name":        "requests",
					},
				},
			},
		},
		repositories: []facts.Envelope{
			{
				FactID:       "repo-npm",
				ScopeID:      "git-repository-scope:repository:r_npm",
				GenerationID: "gen-npm",
				FactKind:     "repository",
				Payload:      map[string]any{"repo_id": "repository:r_npm", "name": "npm-repo"},
			},
			{
				FactID:       "repo-py",
				ScopeID:      "git-repository-scope:repository:r_py",
				GenerationID: "gen-py",
				FactKind:     "repository",
				Payload:      map[string]any{"repo_id": "repository:r_py", "name": "py-repo"},
			},
		},
		manifestDependencies: []facts.Envelope{
			{
				FactID:       "manifest-npm",
				ScopeID:      "git-repository-scope:repository:r_npm",
				GenerationID: "gen-npm",
				FactKind:     factload.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         "repository:r_npm",
					"relative_path":   "package-lock.json",
					"entity_type":     "Variable",
					"entity_name":     "axios",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
				},
			},
			{
				FactID:       "manifest-py",
				ScopeID:      "git-repository-scope:repository:r_py",
				GenerationID: "gen-py",
				FactKind:     factload.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         "repository:r_py",
					"relative_path":   "requirements.txt",
					"entity_type":     "Variable",
					"entity_name":     "requests",
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "pip", "value": "==2.31.0"},
				},
			},
		},
	}

	writer := &recordingSupplyChainImpactWriter{}
	catalogStub := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer:          newTestImpactFencingTokenIssuer(),
		FactLoader:                  loader,
		Writer:                      writer,
		CatalogAssetIndex:           catalogStub,
		AssetOwnedEvaluationEnabled: true,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sec-alert-py-13244",
		ScopeID:      "security-alert:github:org:acme",
		GenerationID: "gen-py-13244",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider security alert evidence observed",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !slices.Contains(loader.pythonFoldedRepos, "repository:r_py") {
		t.Fatalf("python reachability did not fold PyPI alert repo: got %v", loader.pythonFoldedRepos)
	}
	if slices.Contains(loader.pythonFoldedRepos, "repository:r_npm") {
		t.Fatalf("python reachability folded npm-only repo repository:r_npm: got %v", loader.pythonFoldedRepos)
	}
}

func TestAppendSecurityAlertImpactFindingsDroppedFindingsDoNotCorruptIndex13244(t *testing.T) {
	t.Parallel()

	t.Run("unsupported ecosystem multi-version alert on nil findings does not panic", func(t *testing.T) {
		t.Parallel()
		repoID := "repository:r_actions"
		pkgID := "github-actions://github.com/actions/checkout"
		alert := testutil.SecurityAlertEnvelope("alert-unsupported-eco", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(501),
			"provider_state":        "open",
			"package_id":            pkgID,
			"ecosystem":             "github-actions",
			"package_name":          "actions/checkout",
			"manifest_path":         ".github/workflows/ci.yml",
			"cve_ids":               []string{"CVE-2026-15001"},
			"ghsa_ids":              []string{"GHSA-1500-0001-0001"},
			"vulnerable_range":      "< 4.0.0",
			"patched_version":       "4.0.0",
		})
		c1 := testutil.PackageConsumptionCorrelationEnvelope("cons-act-1", repoID, pkgID, ".github/workflows/ci.yml")
		c1.Payload["observed_version"] = "1.0.0"
		c2 := testutil.PackageConsumptionCorrelationEnvelope("cons-act-2", repoID, pkgID, ".github/workflows/ci.yml")
		c2.Payload["observed_version"] = "2.0.0"

		findings, _, err := evaluate.AppendSecurityAlertImpactFindings(nil, []facts.Envelope{alert, c1, c2}, evaluate.SupplyChainImpactIndex{})
		if err != nil {
			t.Fatalf("appendSecurityAlertImpactFindings() error = %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("len(findings) = %d, want 0 for unsupported ecosystem", len(findings))
		}
	})

	t.Run("blank-repository name-matched consumptions do not panic", func(t *testing.T) {
		t.Parallel()
		pkgID := "npm://registry.npmjs.org/axios"
		alert := testutil.SecurityAlertEnvelope("alert-blank-repo", "security-alert:github:acme/widget", map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(502),
			"provider_state":        "open",
			"repository_name":       "widget",
			"package_id":            pkgID,
			"ecosystem":             "npm",
			"package_name":          "axios",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-15002"},
			"ghsa_ids":              []string{"GHSA-1500-0002-0001"},
			"vulnerable_range":      "< 1.8.0",
			"patched_version":       "1.8.0",
		})
		c1 := testutil.PackageConsumptionCorrelationEnvelope("cons-blank-1", "", pkgID, "package-lock.json")
		c1.Payload["repository_name"] = "widget"
		c1.Payload["observed_version"] = "1.6.0"
		c2 := testutil.PackageConsumptionCorrelationEnvelope("cons-blank-2", "", pkgID, "package-lock.json")
		c2.Payload["repository_name"] = "widget"
		c2.Payload["observed_version"] = "1.7.0"

		findings, _, err := evaluate.AppendSecurityAlertImpactFindings(nil, []facts.Envelope{alert, c1, c2}, evaluate.SupplyChainImpactIndex{})
		if err != nil {
			t.Fatalf("appendSecurityAlertImpactFindings() error = %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("len(findings) = %d, want 0 for blank-anchor consumptions", len(findings))
		}
	})

	t.Run("dropped finding does not alias pre-existing finding and suppress valid sibling", func(t *testing.T) {
		t.Parallel()
		repoID := "repository:r_alias"
		pkgID := "npm://registry.npmjs.org/axios"
		// Pre-existing finding for a DIFFERENT repository with the same CVE + version.
		existing := []SupplyChainImpactFinding{{
			CVEID:           "CVE-2026-15003",
			AdvisoryID:      "GHSA-1500-0003-0001",
			RepositoryID:    "repository:r_unrelated",
			PackageID:       "npm://registry.npmjs.org/other-pkg",
			ObservedVersion: "1.7.0",
		}}
		// First alert uses an unsupported ecosystem -> dropped by appendSupplyChainImpactFinding.
		droppedAlert := testutil.SecurityAlertEnvelope("alert-dropped", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(503),
			"provider_state":        "open",
			"package_id":            pkgID,
			"ecosystem":             "github-actions",
			"package_name":          "axios",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-15003"},
			"ghsa_ids":              []string{"GHSA-1500-0003-0001"},
			"vulnerable_range":      "< 1.8.0",
			"patched_version":       "1.8.0",
		})
		// Second alert has the exact same (repoID, pkgID, CVE, version) with a supported ecosystem.
		validAlert := testutil.SecurityAlertEnvelope("alert-valid", repoID, map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_number": int64(504),
			"provider_state":        "open",
			"package_id":            pkgID,
			"ecosystem":             "npm",
			"package_name":          "axios",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{"CVE-2026-15003"},
			"ghsa_ids":              []string{"GHSA-1500-0003-0001"},
			"vulnerable_range":      "< 1.8.0",
			"patched_version":       "1.8.0",
		})
		cons := testutil.PackageConsumptionCorrelationEnvelope("cons-alias", repoID, pkgID, "package-lock.json")
		cons.Payload["observed_version"] = "1.7.0"

		findings, _, err := evaluate.AppendSecurityAlertImpactFindings(existing, []facts.Envelope{droppedAlert, validAlert, cons}, evaluate.SupplyChainImpactIndex{})
		if err != nil {
			t.Fatalf("appendSecurityAlertImpactFindings() error = %v", err)
		}
		if len(findings) != 2 {
			t.Fatalf("len(findings) = %d, want 2 (pre-existing + valid sibling not falsely suppressed by dropped alias): %#v", len(findings), findings)
		}
	})
}

func TestIsolateAssetOwnedEnvelopesFailsClosedOnAmbiguousRepositoryName13244(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "alert-ambiguous-api",
			ScopeID:  "security-alert:github:org:acme",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":          "github_dependabot",
				"provider_alert_id": "601",
				"provider_state":    "open",
				"repository_id":     "security-alert:github:acme/api",
				"repository_name":   "api",
				"package_id":        "npm://registry.npmjs.org/axios",
				"package_name":      "axios",
				"ecosystem":         "npm",
			},
		},
		{
			FactID:   "alert-direct-canonical",
			ScopeID:  "security-alert:github:org:acme",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":          "github_dependabot",
				"provider_alert_id": "602",
				"provider_state":    "open",
				"repository_id":     "repository:r_direct",
				"repository_name":   "api",
				"package_id":        "npm://registry.npmjs.org/lodash",
				"package_name":      "lodash",
				"ecosystem":         "npm",
			},
		},
		{
			FactID:   "repo-api-1",
			ScopeID:  "git-repository-scope:repository:r_api_1",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_api_1", "name": "api"},
		},
		{
			FactID:   "repo-api-2",
			ScopeID:  "git-repository-scope:repository:r_api_2",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_api_2", "name": "api"},
		},
		{
			FactID:   "repo-direct",
			ScopeID:  "git-repository-scope:repository:r_direct",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_direct", "name": "api"},
		},
		{
			FactID:   "manifest-api-1",
			ScopeID:  "git-repository-scope:repository:r_api_1",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_api_1",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
		{
			FactID:   "manifest-api-2",
			ScopeID:  "git-repository-scope:repository:r_api_2",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_api_2",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "axios",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.7.0"},
			},
		},
		{
			FactID:   "manifest-direct",
			ScopeID:  "git-repository-scope:repository:r_direct",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"repo_id":         "repository:r_direct",
				"relative_path":   "package-lock.json",
				"entity_type":     "Variable",
				"entity_name":     "lodash",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "4.17.20"},
			},
		},
		{
			FactID:   "cons-api-1",
			ScopeID:  "git-repository-scope:repository:r_api_1",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id": "repository:r_api_1",
				"package_id":    "npm://registry.npmjs.org/axios",
			},
		},
		{
			FactID:   "cons-api-1-named",
			ScopeID:  "git-repository-scope:repository:r_api_1",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id":   "repository:r_api_1",
				"repository_name": "api",
				"package_id":      "npm://registry.npmjs.org/axios",
			},
		},
		{
			FactID:   "cons-direct-unrelated-pkg",
			ScopeID:  "git-repository-scope:repository:r_direct",
			FactKind: correlation.PackageConsumptionFactKind,
			Payload: map[string]any{
				"repository_id": "repository:r_direct",
				"package_id":    "npm://registry.npmjs.org/not-in-any-alert",
			},
		},
	}

	isolated := isolateAssetOwnedEnvelopes("security-alert:github:org:acme", envelopes)
	isolatedIDs := make([]string, 0, len(isolated))
	for _, env := range isolated {
		isolatedIDs = append(isolatedIDs, env.FactID)
	}
	if slices.Contains(isolatedIDs, "manifest-api-1") || slices.Contains(isolatedIDs, "manifest-api-2") || slices.Contains(isolatedIDs, "cons-api-1") || slices.Contains(isolatedIDs, "cons-api-1-named") {
		t.Fatalf("isolateAssetOwnedEnvelopes admitted ambiguous bare-name repositories: %v", isolatedIDs)
	}
	if !slices.Contains(isolatedIDs, "manifest-direct") {
		t.Fatalf("isolateAssetOwnedEnvelopes dropped direct canonical repository match: %v", isolatedIDs)
	}

	scoped := evidence.ScopeSupplyChainImpactEvidenceToSecurityAlerts(envelopes)
	scopedIDs := make([]string, 0, len(scoped))
	for _, env := range scoped {
		scopedIDs = append(scopedIDs, env.FactID)
	}
	if slices.Contains(scopedIDs, "cons-api-1") {
		t.Fatalf("scopeSupplyChainImpactEvidenceToSecurityAlerts admitted ambiguous bare-name ID-only consumption: %v", scopedIDs)
	}
	if slices.Contains(scopedIDs, "cons-direct-unrelated-pkg") {
		t.Fatalf("scopeSupplyChainImpactEvidenceToSecurityAlerts admitted consumption for unknown package (nil alertRepoScopeSet): %v", scopedIDs)
	}
	if !slices.Contains(scopedIDs, "manifest-direct") {
		t.Fatalf("scopeSupplyChainImpactEvidenceToSecurityAlerts dropped direct canonical repository manifest: %v", scopedIDs)
	}
}

func TestSecurityAlertManifestDependencyPackageSkipsClosedStateAndInterestUsesEitherFlag13244(t *testing.T) {
	t.Parallel()

	closedAlert := testutil.SecurityAlertEnvelope("alert-closed-pkg", "security-alert:github:acme/widget", map[string]any{
		"provider":       "github_dependabot",
		"provider_state": "fixed",
		"package_id":     "npm://registry.npmjs.org/axios",
		"ecosystem":      "npm",
		"package_name":   "axios",
	})
	if _, ok := evidence.SupplyChainImpactManifestDependencyPackage(closedAlert); ok {
		t.Fatal("supplyChainImpactManifestDependencyPackage(fixed) ok = true, want false")
	}

	openAlert := testutil.SecurityAlertEnvelope("alert-open-pkg", "security-alert:github:acme/widget", map[string]any{
		"provider":       "github_dependabot",
		"provider_state": "open",
		"package_id":     "npm://registry.npmjs.org/axios",
		"ecosystem":      "npm",
		"package_name":   "axios",
	})
	if _, ok := evidence.SupplyChainImpactManifestDependencyPackage(openAlert); !ok {
		t.Fatal("supplyChainImpactManifestDependencyPackage(open) ok = false, want true")
	}

	overCapDigests := make([]string, reducercontract.MaxCrossScopeTargetingKeys+5)
	for i := range overCapDigests {
		overCapDigests[i] = fmt.Sprintf("sha256:%064x", i+1)
	}
	baseLoaded := evidence.SupplyChainImpactLoadedEvidence{
		Filter: SupplyChainImpactFactFilter{
			SubjectDigests: overCapDigests,
			RepositoryIDs:  []string{"repository:r_widget"},
		},
	}

	// ScopeID is security-alert: even when securityAlertScopingApplied is false (e.g. 0 alerts).
	byScopeOnly := evidence.SupplyChainImpactCrossScopeInterest(
		reducercontract.Intent{ScopeID: "security-alert:github:org:acme"},
		baseLoaded,
	)
	if byScopeOnly.Unbounded || len(byScopeOnly.Digests) != 0 {
		t.Fatalf("byScopeOnly CrossScopeInterest = %+v, want bounded repo-only", byScopeOnly)
	}

	// securityAlertScopingApplied is true even when ScopeID does not use the security-alert: prefix.
	loadedApplied := baseLoaded
	loadedApplied.SecurityAlertScopingApplied = true
	byAppliedOnly := evidence.SupplyChainImpactCrossScopeInterest(
		reducercontract.Intent{ScopeID: "custom-security-scope"},
		loadedApplied,
	)
	if byAppliedOnly.Unbounded || len(byAppliedOnly.Digests) != 0 {
		t.Fatalf("byAppliedOnly CrossScopeInterest = %+v, want bounded repo-only", byAppliedOnly)
	}
}

func TestExtractUnambiguousRepositoryNamesByIDSkipsBlankFields13244(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "repo-id-only",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_no_name"},
		},
		{
			FactID:   "repo-name-only",
			FactKind: "repository",
			Payload:  map[string]any{"name": "orphan-name"},
		},
		{
			FactID:   "repo-valid",
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": "repository:r_valid", "name": "Valid-Repo"},
		},
	}
	names, ambiguous := evidence.ExtractUnambiguousRepositoryNamesByID(envelopes)
	if len(names) != 1 || names["repository:r_valid"] != "valid-repo" {
		t.Fatalf("names = %v, want only repository:r_valid -> valid-repo", names)
	}
	if len(ambiguous) != 0 {
		t.Fatalf("ambiguous = %v, want empty", ambiguous)
	}
}

func buildSecurityAlertScaleFixture13244(numRepos, alertsPerRepo, depsPerRepo int) []facts.Envelope {
	envelopes := make([]facts.Envelope, 0, numRepos*(1+alertsPerRepo+depsPerRepo))
	for r := 0; r < numRepos; r++ {
		repoName := fmt.Sprintf("service-repo-%03d", r)
		canonID := fmt.Sprintf("repository:r_%03d", r)
		envelopes = append(envelopes, facts.Envelope{
			FactID:   fmt.Sprintf("repo-%03d", r),
			ScopeID:  "git-repository-scope:" + canonID,
			FactKind: "repository",
			Payload:  map[string]any{"repo_id": canonID, "name": repoName},
		})
		for a := 0; a < alertsPerRepo; a++ {
			pkg := fmt.Sprintf("pkg-%03d", a%20)
			alert := testutil.SecurityAlertEnvelope(
				fmt.Sprintf("alert-%03d-%03d", r, a),
				"security-alert:github:acme/"+repoName,
				map[string]any{
					"provider":              "github_dependabot",
					"provider_alert_number": int64(r*1000 + a),
					"provider_state":        "open",
					"repository_name":       repoName,
					"package_id":            "npm://registry.npmjs.org/" + pkg,
					"ecosystem":             "npm",
					"package_name":          pkg,
					"manifest_path":         "package-lock.json",
					"cve_ids":               []string{fmt.Sprintf("CVE-2026-%05d", r*100+a)},
					"vulnerable_range":      "< 2.0.0",
					"patched_version":       "2.0.0",
				},
			)
			alert.ScopeID = "security-alert:github:org:acme"
			envelopes = append(envelopes, alert)
		}
		for d := 0; d < depsPerRepo; d++ {
			pkg := fmt.Sprintf("pkg-%03d", d%25)
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("dep-%03d-%03d", r, d),
				ScopeID:  "git-repository-scope:" + canonID,
				FactKind: factload.FactKindContentEntity,
				Payload: map[string]any{
					"repo_id":         canonID,
					"relative_path":   "package-lock.json",
					"entity_type":     "Variable",
					"entity_name":     pkg,
					"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "npm", "lockfile": true, "value": "1.5.0"},
				},
			})
		}
	}
	return envelopes
}

func BenchmarkSecurityAlertScopingAndIsolate13244(b *testing.B) {
	envelopes := buildSecurityAlertScaleFixture13244(50, 20, 20) // 1,000 alerts x 1,000 manifest deps across 50 repos
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scoped := evidence.ScopeSupplyChainImpactEvidenceToSecurityAlerts(envelopes)
		isolated := isolateAssetOwnedEnvelopes("security-alert:github:org:acme", scoped)
		if len(isolated) == 0 {
			b.Fatal("empty isolated output")
		}
	}
}

func BenchmarkAppendSecurityAlertImpactFindings13244(b *testing.B) {
	envelopes := buildSecurityAlertScaleFixture13244(50, 20, 20)
	index, _, err := evaluate.BuildSupplyChainImpactIndexWithQuarantineAt(envelopes, time.Time{}, advisory.SupplyChainAliasGroupConfig{})
	if err != nil {
		b.Fatalf("build index: %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		findings, _, err := evaluate.AppendSecurityAlertImpactFindings(nil, envelopes, index)
		if err != nil || len(findings) == 0 {
			b.Fatalf("appendSecurityAlertImpactFindings err=%v len=%d", err, len(findings))
		}
	}
}
