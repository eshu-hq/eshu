// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	addonsID = "repository:r_addons"
	argocdID = "repository:r_argocd"
)

// addonsFixture models the iac-eks-addons edge set read from a live graph on
// 2026-12-12, after the #12657 helm_values_reference cleanup removed the
// raw-YAML-scalar DEPLOYS_FROM targets. The Crossplane links are the
// Claim -> XRD SATISFIED_BY shape the platform reads traverse.
func addonsFixture() fakeFixture {
	return fakeFixture{
		repoID:   addonsID,
		repoName: "iac-eks-addons",
		outgoing: []fakeEdge{
			{otherID: argocdID, otherName: "iac-eks-argocd", relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"},
			{otherID: "repository:r_preflight", otherName: "iac-eks-preflight", relType: "DEPLOYS_FROM", evidenceType: "github_actions_reusable_workflow", sourceTool: "github_actions", ciKind: true},
			{otherID: "repository:r_dotgithub", otherName: ".github", relType: "DEPLOYS_FROM", evidenceType: "github_actions_reusable_workflow_ref", ciKind: true},
			{otherID: "repository:r_pipeline", otherName: "data-pipeline", relType: "DEPLOYS_FROM", evidenceType: "kustomize_resource_reference", sourceTool: "kustomize"},
		},
		incoming: []fakeEdge{
			{otherID: argocdID, otherName: "iac-eks-argocd", relType: "DISCOVERS_CONFIG_IN", evidenceType: "argocd_applicationset_discovery", sourceTool: "argocd"},
			{otherID: argocdID, otherName: "iac-eks-argocd", relType: "DEPLOYS_FROM", evidenceType: "argocd_applicationset_template_source", sourceTool: "argocd"},
			{otherID: "repository:r_report", otherName: "report", relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"},
			{otherID: "repository:r_install", otherName: "install", relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"},
			{otherID: "repository:r_pipeline", otherName: "data-pipeline", relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"},
		},
		providers: []fakePlatformLink{
			{otherID: "repository:r_crossplane", otherName: "iac-eks-crossplane", xrdCount: 2, claimCount: 3},
			{otherID: "repository:r_xrd_dynamodb", otherName: "crossplane-xrd-dynamodb", xrdCount: 1, claimCount: 1},
			{otherID: "repository:r_xrd_s3", otherName: "crossplane-xrd-s3", xrdCount: 1, claimCount: 2},
		},
		instanceEnvs: []fakeEnvRow{
			{environment: "edge-qa", workloadCount: 3, instanceCount: 6},
			{environment: "edge-prod", workloadCount: 3, instanceCount: 6},
		},
		ownedEvidenceEnvs: []fakeEnvRow{
			{environment: "core-qa", evidenceCount: 2},
			{environment: "core-dev", evidenceCount: 1},
			{environment: "core-prod", evidenceCount: 1},
			{environment: "edge-prod", evidenceCount: 2},
			{environment: "edge-qa", evidenceCount: 1},
		},
		targetEvidenceEnvs: []fakeEnvRow{
			{environment: "edge-qa", sourceRepoID: argocdID, evidenceCount: 2},
		},
	}
}

// hubFixture models a hub GitOps controller shaped like iac-eks-argocd:
// hundreds of reverse dependents and dozens of edges in every section.
// nameWidth pads every related repository name to make the byte budget work
// for its guarantee rather than ride on short fixture strings.
func hubFixture(nameWidth int) fakeFixture {
	name := func(prefix string, i int) string {
		base := fmt.Sprintf("%s-%04d", prefix, i)
		for len(base) < nameWidth {
			base += "-x"
		}
		return base
	}
	f := fakeFixture{repoID: argocdID, repoName: "iac-eks-argocd"}
	for i := range 70 {
		id := fmt.Sprintf("repository:r_target_%04d", i)
		f.outgoing = append(f.outgoing, fakeEdge{otherID: id, otherName: name("gitops-target", i), relType: "DEPLOYS_FROM", evidenceType: "argocd_application_source", sourceTool: "argocd"})
		if i%3 == 0 {
			f.outgoing = append(f.outgoing, fakeEdge{otherID: id, otherName: name("gitops-target", i), relType: "DISCOVERS_CONFIG_IN", evidenceType: "argocd_applicationset_discovery", sourceTool: "argocd"})
		}
	}
	for i := range 52 {
		f.outgoing = append(f.outgoing, fakeEdge{otherID: fmt.Sprintf("repository:r_ci_%04d", i), otherName: name("reusable-workflows", i), relType: "DEPLOYS_FROM", evidenceType: "github_actions_reusable_workflow_ref", sourceTool: "github_actions", ciKind: true})
	}
	for i := range 55 {
		f.outgoing = append(f.outgoing, fakeEdge{otherID: fmt.Sprintf("repository:r_tf_%04d", i), otherName: name("terraform-module", i), relType: "USES_MODULE", evidenceType: "terraform_module_source", sourceTool: "terraform"})
	}
	for i := range 250 {
		f.incoming = append(f.incoming, fakeEdge{otherID: fmt.Sprintf("repository:r_dependent_%04d", i), otherName: name("workload-repo", i), relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"})
	}
	for i := range 30 {
		f.providers = append(f.providers, fakePlatformLink{otherID: fmt.Sprintf("repository:r_xrd_%04d", i), otherName: name("crossplane-xrd", i), xrdCount: 2, claimCount: 4})
	}
	for i := range 55 {
		f.consumers = append(f.consumers, fakePlatformLink{otherID: fmt.Sprintf("repository:r_claim_%04d", i), otherName: name("claim-consumer", i), xrdCount: 1, claimCount: 1})
	}
	for i := range 14 {
		f.instanceEnvs = append(f.instanceEnvs, fakeEnvRow{environment: fmt.Sprintf("cluster-env-%02d", i), workloadCount: 40 + i, instanceCount: 80 + i})
	}
	f.instanceEnvs = append(f.instanceEnvs, fakeEnvRow{environment: "edge-qa", workloadCount: 12, instanceCount: 24})
	return f
}

type served struct {
	status int
	body   []byte
}

// serve runs one request through a mounted Handler. envelope asks for the
// {data, truth, error} envelope; access, when non-nil, scopes the caller.
func serve(t *testing.T, graph *fakeGraph, profile querycontract.QueryProfile, target string, envelope bool, access *auth.AuthContext) served {
	t.Helper()
	h := &Handler{Neo4j: graph, Profile: profile}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if envelope {
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	}
	if access != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *access))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return served{status: w.Code, body: w.Body.Bytes()}
}

func workingContextPath(repoID string) string {
	return "/api/v0/repositories/" + repoID + "/working-context"
}

// decodeEnvelope decodes an envelope body into its data payload.
func decodeEnvelope(t *testing.T, body []byte) Response {
	t.Helper()
	var envelope struct {
		Data  Response                     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body=%s", err, body)
	}
	if envelope.Truth == nil {
		t.Fatalf("envelope missing truth; body=%s", body)
	}
	return envelope.Data
}

func itemNames(section Section) []string {
	names := make([]string, 0, len(section.Items))
	for _, item := range section.Items {
		names = append(names, item.Name)
	}
	return names
}

func findItem(section Section, name string) (Item, bool) {
	for _, item := range section.Items {
		if item.Name == name {
			return item, true
		}
	}
	return Item{}, false
}
