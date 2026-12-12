// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestWorkingContextAddonsShapeSortsRelatedReposIntoSections is the positive
// addons-shaped proof: GitOps, CI, and Crossplane repositories land in their
// own sections, every section holds exactly the fixture's repositories (no
// invented targets), and counts and risk follow the documented rules.
func TestGetRepositoryWorkingContextAddonsShapeSortsRelatedReposIntoSections(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{fixture: addonsFixture()}
	resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(addonsID), true, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.status, resp.body)
	}
	t.Logf("addons-shape response bytes: %d", len(resp.body))
	if len(resp.body) >= MaxResponseBytes {
		t.Fatalf("body = %d bytes, want < %d", len(resp.body), MaxResponseBytes)
	}
	got := decodeEnvelope(t, resp.body)

	if got.Repo.ID != addonsID || got.Repo.Name != "iac-eks-addons" {
		t.Fatalf("repo = %#v, want addons identity", got.Repo)
	}
	assertSectionNames(t, "gitops_controllers", got.GitOpsControllers, []string{"iac-eks-argocd", "data-pipeline", "install", "report"})
	assertSectionNames(t, "ci_cd_dependencies", got.CICDDependencies, []string{".github", "iac-eks-preflight"})
	assertSectionNames(t, "platform_providers", got.PlatformProviders, []string{"crossplane-xrd-dynamodb", "crossplane-xrd-s3", "iac-eks-crossplane"})
	assertSectionNames(t, "package_and_tf_deps", got.PackageAndTFDeps, []string{})

	// Items with edges both ways lead, then the section's named direction
	// (incoming for controllers), then name.
	if want := []string{"data-pipeline", "iac-eks-argocd", "install", "report"}; !reflect.DeepEqual(itemNames(got.GitOpsControllers), want) {
		t.Errorf("gitops_controllers order = %v, want %v", itemNames(got.GitOpsControllers), want)
	}
	argocd, _ := findItem(got.GitOpsControllers, "iac-eks-argocd")
	if argocd.Direction != DirectionBoth {
		t.Errorf("iac-eks-argocd direction = %q, want %q", argocd.Direction, DirectionBoth)
	}
	wantTypes := []string{"CORRELATES_DEPLOYABLE_UNIT", "DEPLOYS_FROM", "DISCOVERS_CONFIG_IN"}
	if !reflect.DeepEqual(argocd.RelationshipTypes, wantTypes) {
		t.Errorf("iac-eks-argocd relationship_types = %v, want %v", argocd.RelationshipTypes, wantTypes)
	}
	crossplane, _ := findItem(got.PlatformProviders, "iac-eks-crossplane")
	if crossplane.Role != RoleProvider || crossplane.XRDCount != 2 || crossplane.ClaimCount != 3 {
		t.Errorf("iac-eks-crossplane = %#v, want provider with 2 XRDs and 3 claims", crossplane)
	}
	if got.ReverseDependentsCount != 4 {
		t.Errorf("reverse_dependents_count = %d, want 4", got.ReverseDependentsCount)
	}
	gotEnvs := make([]string, 0, len(got.Environments.Items))
	for _, env := range got.Environments.Items {
		gotEnvs = append(gotEnvs, env.Name)
	}
	if want := []string{"core-dev", "core-prod", "core-qa", "edge-prod", "edge-qa"}; !reflect.DeepEqual(gotEnvs, want) {
		t.Errorf("environments = %v, want %v", gotEnvs, want)
	}
	edgeQA := got.Environments.Items[4]
	if edgeQA.WorkloadCount != 3 || edgeQA.InstanceCount != 6 || edgeQA.EvidenceCount != 3 {
		t.Errorf("edge-qa = %#v, want 3 workloads, 6 instances, 3 evidence artifacts", edgeQA)
	}
	if got.RiskTier != RiskMedium {
		t.Errorf("risk_tier = %q, want %q (signals %#v)", got.RiskTier, RiskMedium, got.RiskSignals)
	}
}

func assertSectionNames(t *testing.T, name string, section Section, want []string) {
	t.Helper()
	got := itemNames(section)
	sortedGot := append([]string(nil), got...)
	sortedWant := append([]string(nil), want...)
	sort.Strings(sortedGot)
	sort.Strings(sortedWant)
	if !reflect.DeepEqual(sortedGot, sortedWant) {
		t.Errorf("%s items = %v, want exactly %v", name, got, want)
	}
	if section.Total != len(want) || !section.TotalExact || section.Truncated {
		t.Errorf("%s total=%d exact=%v truncated=%v, want %d exact untruncated", name, section.Total, section.TotalExact, section.Truncated, len(want))
	}
}

// TestWorkingContextEnvironmentFilterNarrowsEnvironments proves ?environment=
// narrows the environments section through the canonical alias contract and
// leaves repository-level sections and the risk signals unfiltered.
func TestWorkingContextEnvironmentFilterNarrowsEnvironments(t *testing.T) {
	t.Parallel()
	fixture := hubFixture(48)
	fixture.instanceEnvs = append(fixture.instanceEnvs, fakeEnvRow{environment: "production", workloadCount: 2, instanceCount: 3})
	fixture.targetEvidenceEnvs = append(fixture.targetEvidenceEnvs, fakeEnvRow{environment: "prod", evidenceCount: 5})
	graph := &fakeGraph{fixture: fixture}

	resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID)+"?environment=edge-qa", true, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.status, resp.body)
	}
	if len(resp.body) >= MaxResponseBytes {
		t.Fatalf("body = %d bytes, want < %d", len(resp.body), MaxResponseBytes)
	}
	got := decodeEnvelope(t, resp.body)
	if got.Filters.Environment != "edge-qa" {
		t.Errorf("filters.environment = %q, want edge-qa", got.Filters.Environment)
	}
	if got.Environments.Total != 1 || len(got.Environments.Items) != 1 || got.Environments.Items[0].Name != "edge-qa" {
		t.Fatalf("environments = %#v, want only edge-qa", got.Environments)
	}
	if got.GitOpsControllers.Total != 320 || got.ReverseDependentsCount != 250 {
		t.Errorf("repository-level sections filtered: gitops=%d reverse=%d", got.GitOpsControllers.Total, got.ReverseDependentsCount)
	}
	if got.RiskSignals.Environments != 16 {
		t.Errorf("risk_signals.environments = %d, want unfiltered 16", got.RiskSignals.Environments)
	}

	alias := decodeEnvelope(t, serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID)+"?environment=Production", true, nil).body)
	if len(alias.Environments.Items) != 1 {
		t.Fatalf("alias filter environments = %#v, want one canonical prod row", alias.Environments)
	}
	prod := alias.Environments.Items[0]
	if prod.Name != "prod" || prod.WorkloadCount != 2 || prod.EvidenceCount != 5 || alias.Filters.Environment != "prod" {
		t.Errorf("alias filter = %#v filters=%#v, want canonical prod with merged counts", prod, alias.Filters)
	}
}

func TestWorkingContextRejectsBadRequestsAndUnknownRepos(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		target string
		status int
	}{
		{name: "canonical id not in graph", target: workingContextPath("repository:r_missing"), status: http.StatusNotFound},
		{name: "name selector matches nothing", target: workingContextPath("no-such-repo"), status: http.StatusNotFound},
		{name: "environment too long", target: workingContextPath(addonsID) + "?environment=" + strings.Repeat("e", 129), status: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph := &fakeGraph{fixture: addonsFixture()}
			resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, tc.target, true, nil)
			if resp.status != tc.status {
				t.Fatalf("status = %d, want %d; body=%s", resp.status, tc.status, resp.body)
			}
			var body struct {
				Error  string `json:"error"`
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal(resp.body, &body); err != nil || body.Error != http.StatusText(tc.status) || body.Detail == "" {
				t.Fatalf("error body = %s (err %v), want the sibling {error, detail} contract", resp.body, err)
			}
		})
	}
}

func TestWorkingContextUnsupportedProfileReturns501(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{fixture: addonsFixture()}
	resp := serve(t, graph, querycontract.ProfileLocalLightweight, workingContextPath(addonsID), false, nil)
	if resp.status != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%s", resp.status, resp.body)
	}
	if n := len(graph.recorded()); n != 0 {
		t.Fatalf("graph calls = %d, want 0", n)
	}
}

func TestWorkingContextGraphFailureFailsTheRequest(t *testing.T) {
	t.Parallel()
	fixture := addonsFixture()
	fixture.failOn = "SATISFIED_BY"
	fixture.failErr = errors.New("neo4j: connection reset")
	graph := &fakeGraph{fixture: fixture}
	resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(addonsID), false, nil)
	if resp.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", resp.status, resp.body)
	}
	if strings.Contains(string(resp.body), "connection reset") {
		t.Fatalf("raw backend error leaked into body: %s", resp.body)
	}
}

func TestWorkingContextScopedCallerSeesOnlyGrantedRepos(t *testing.T) {
	t.Parallel()

	t.Run("empty grant fails closed with zero reads", func(t *testing.T) {
		t.Parallel()
		graph := &fakeGraph{fixture: addonsFixture()}
		resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(addonsID), false,
			&auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{}})
		if resp.status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", resp.status)
		}
		if n := len(graph.recorded()); n != 0 {
			t.Fatalf("graph calls = %d, want 0", n)
		}
	})

	t.Run("ungranted anchor returns 404", func(t *testing.T) {
		t.Parallel()
		graph := &fakeGraph{fixture: addonsFixture()}
		resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(addonsID), false,
			&auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{argocdID}})
		if resp.status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", resp.status, resp.body)
		}
	})

	t.Run("related repos outside the grant are absent from items and counts", func(t *testing.T) {
		t.Parallel()
		fixture := addonsFixture()
		fixture.targetEvidenceEnvs = append(fixture.targetEvidenceEnvs,
			fakeEnvRow{environment: "edge-qa", sourceRepoID: "repository:r_pipeline", evidenceCount: 4},
			fakeEnvRow{environment: "ungranted-only", sourceRepoID: "repository:r_pipeline", evidenceCount: 3},
		)
		graph := &fakeGraph{fixture: fixture}
		resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(addonsID), true,
			&auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{addonsID, argocdID, "repository:r_crossplane"}})
		if resp.status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", resp.status, resp.body)
		}
		got := decodeEnvelope(t, resp.body)
		assertSectionNames(t, "gitops_controllers", got.GitOpsControllers, []string{"iac-eks-argocd"})
		assertSectionNames(t, "ci_cd_dependencies", got.CICDDependencies, []string{})
		assertSectionNames(t, "platform_providers", got.PlatformProviders, []string{"iac-eks-crossplane"})
		if got.ReverseDependentsCount != 1 {
			t.Errorf("reverse_dependents_count = %d, want 1 (only granted argocd)", got.ReverseDependentsCount)
		}
		for _, name := range []string{"report", "install", "data-pipeline", "iac-eks-preflight", "crossplane-xrd-s3", "ungranted-only"} {
			if strings.Contains(string(resp.body), name) {
				t.Errorf("ungranted repository or environment %q leaked into body", name)
			}
		}
		envByName := map[string]Environment{}
		for _, env := range got.Environments.Items {
			envByName[env.Name] = env
		}
		if edgeQA, ok := envByName["edge-qa"]; !ok || edgeQA.EvidenceCount != 3 {
			t.Errorf("scoped edge-qa evidence_count = %+v, want 3 (1 owned + 2 from granted argocd; 4 from ungranted data-pipeline excluded)", edgeQA)
		}
		for _, call := range graph.recorded() {
			if (strings.Contains(call.cypher, "(other:Repository)") || strings.Contains(call.cypher, "(source:Repository)")) && !strings.Contains(call.cypher, "$allowed_repository_ids") {
				t.Errorf("scoped related-repo read lacks a grant predicate: %s", call.cypher)
			}
		}
	})
}
