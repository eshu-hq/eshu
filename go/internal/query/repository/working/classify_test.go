// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// TestClassifyEdge covers the edge shapes read from a live iac-eks-addons
// graph on 2026-12-12, both spellings of the reusable-workflow evidence type,
// and the edges whose type alone would misfile them.
func TestClassifyEdge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		edge edgeFact
		want sectionKind
	}{
		{"argocd appset template source", edgeFact{relType: "DEPLOYS_FROM", evidenceType: "argocd_applicationset_template_source", sourceTool: "argocd"}, sectionGitOps},
		{"argocd appset discovery", edgeFact{relType: "DISCOVERS_CONFIG_IN", evidenceType: "argocd_applicationset_discovery", sourceTool: "argocd"}, sectionGitOps},
		{"deployable unit correlation", edgeFact{relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation"}, sectionGitOps},
		{"deployable unit correlation never CI even with a CI kind", edgeFact{relType: "CORRELATES_DEPLOYABLE_UNIT", evidenceType: "deployable_unit_correlation", ciKind: true}, sectionGitOps},
		{"kustomize resource deploy", edgeFact{relType: "DEPLOYS_FROM", evidenceType: "kustomize_resource_reference", sourceTool: "kustomize"}, sectionGitOps},
		{"helm values deploy stays gitops", edgeFact{relType: "DEPLOYS_FROM", evidenceType: "helm_values_reference", sourceTool: "helm"}, sectionGitOps},
		{"terraform provisions dependency", edgeFact{relType: "PROVISIONS_DEPENDENCY_FOR", evidenceType: "terraform_app_repo", sourceTool: "terraform"}, sectionGitOps},
		{"reusable workflow, live spelling", edgeFact{relType: "DEPLOYS_FROM", evidenceType: "github_actions_reusable_workflow"}, sectionCI},
		{"reusable workflow, reducer spelling", edgeFact{relType: "DEPLOYS_FROM", evidenceType: "github_actions_reusable_workflow_ref"}, sectionCI},
		{"reusable workflow by evidence kind only", edgeFact{relType: "DEPLOYS_FROM", ciKind: true}, sectionCI},
		{"reusable workflow by source tool only", edgeFact{relType: "DEPENDS_ON", sourceTool: "github_actions"}, sectionCI},
		{"jenkins shared library", edgeFact{relType: "DEPENDS_ON", evidenceType: "jenkins_shared_library", sourceTool: "jenkins"}, sectionCI},
		{"terraform managing github actions repo is not CI", edgeFact{relType: "PROVISIONS_DEPENDENCY_FOR", evidenceType: "terraform_github_actions_repository", sourceTool: "terraform"}, sectionGitOps},
		{"terraform module", edgeFact{relType: "USES_MODULE", evidenceType: "terraform_module_source", sourceTool: "terraform"}, sectionPackage},
		{"package dependency", edgeFact{relType: "DEPENDS_ON", evidenceType: "docker_compose_depends_on", sourceTool: "docker_compose"}, sectionPackage},
		{"config read", edgeFact{relType: "READS_CONFIG_FROM", evidenceType: "terraform_config_path", sourceTool: "terraform"}, sectionPackage},
		{"terraform remote state read", edgeFact{relType: "READS_CONFIG_FROM", evidenceType: "terraform_remote_state", sourceTool: "terraform"}, sectionPackage},
		{"runs on a repository", edgeFact{relType: "RUNS_ON", evidenceType: "argocd_destination_platform", sourceTool: "argocd"}, sectionOther},
		{"unknown type", edgeFact{relType: "SOMETHING_NEW"}, sectionOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyEdge(tc.edge); got != tc.want {
				t.Fatalf("classifyEdge(%#v) = %v, want %v", tc.edge, got, tc.want)
			}
		})
	}
}

func TestDirectionOf(t *testing.T) {
	t.Parallel()
	cases := []struct {
		outgoing, incoming bool
		want               string
	}{
		{true, false, DirectionOutgoing},
		{false, true, DirectionIncoming},
		{true, true, DirectionBoth},
	}
	for _, tc := range cases {
		if got := directionOf(tc.outgoing, tc.incoming); got != tc.want {
			t.Errorf("directionOf(%v, %v) = %q, want %q", tc.outgoing, tc.incoming, got, tc.want)
		}
	}
}

func TestTruncateBytesKeepsRunesWhole(t *testing.T) {
	t.Parallel()
	got, cut := truncateBytes("ééé", 5)
	if !cut || got != "éé" {
		t.Fatalf("truncateBytes = %q cut=%v, want %q cut", got, cut, "éé")
	}
	if got, cut := truncateBytes("short", 5); cut || got != "short" {
		t.Fatalf("truncateBytes(short) = %q cut=%v, want unchanged", got, cut)
	}
}

// TestCIEvidenceKindsMatchRelationshipConstants pins the local CI evidence
// kinds to the persisted relationships.EvidenceKind values, so a renamed or
// added CI kind fails here instead of silently filing CI edges as GitOps.
func TestCIEvidenceKindsMatchRelationshipConstants(t *testing.T) {
	t.Parallel()
	want := []relationships.EvidenceKind{
		relationships.EvidenceKindGitHubActionsReusableWorkflow,
		relationships.EvidenceKindGitHubActionsLocalReusableWorkflow,
		relationships.EvidenceKindGitHubActionsCheckoutRepository,
		relationships.EvidenceKindGitHubActionsWorkflowInputRepository,
		relationships.EvidenceKindGitHubActionsActionRepository,
		relationships.EvidenceKindJenkinsSharedLibrary,
		relationships.EvidenceKindJenkinsGitHubRepository,
	}
	if len(ciEvidenceKinds) != len(want) {
		t.Fatalf("ciEvidenceKinds has %d entries, want %d", len(ciEvidenceKinds), len(want))
	}
	for i, kind := range want {
		if ciEvidenceKinds[i] != string(kind) {
			t.Errorf("ciEvidenceKinds[%d] = %q, want %q", i, ciEvidenceKinds[i], kind)
		}
	}
}
