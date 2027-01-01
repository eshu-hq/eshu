// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestDiscoverEvidenceEmptyInputs(t *testing.T) {
	t.Parallel()

	if result := discoverEvidence(t, nil, nil); result != nil {
		t.Errorf("got %v, want nil", result)
	}
	if result := discoverEvidence(t, []facts.Envelope{{}}, nil); result != nil {
		t.Errorf("got %v, want nil for empty catalog", result)
	}
}

func TestDiscoverTerraformEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "payments-service"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service", "payments"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindTerraformAppRepo {
		t.Errorf("kind = %q", evidence[0].EvidenceKind)
	}
	if evidence[0].SourceRepoID != "repo-infra" {
		t.Errorf("source = %q", evidence[0].SourceRepoID)
	}
	if evidence[0].TargetRepoID != "repo-payments" {
		t.Errorf("target = %q", evidence[0].TargetRepoID)
	}
	if evidence[0].Confidence != 0.99 {
		t.Errorf("confidence = %f", evidence[0].Confidence)
	}
}

func TestDiscoverTerraformEvidenceFromTfvarsPath(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"relative_path": "env/prod/terraform.tfvars",
				"content":       `app_repo = "payments-service"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service", "payments"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].RelationshipType != RelProvisionsDependencyFor {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelProvisionsDependencyFor)
	}
}

func TestDiscoverTerraformGitHubEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "modules/iam.tf",
				"content":       `source = "github.com/myorg/api-gateway.git"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-api-gw", Aliases: []string{"api-gateway"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindTerraformGitHubRepo {
		t.Errorf("kind = %q", evidence[0].EvidenceKind)
	}
}

func TestDiscoverTerraformRuntimeServiceModuleEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "shared/resources.tf",
				"content": `module "api_service" {
  source = "registry.example.com/platform/ecs-application/aws"

  name = "payments-service"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if !hasEvidenceKind(evidence, EvidenceKind("TERRAFORM_ECS_SERVICE")) {
		t.Fatal("missing TERRAFORM_ECS_SERVICE evidence")
	}
	if !hasRelationshipType(evidence, RelProvisionsDependencyFor) {
		t.Fatalf("missing %q relationship evidence", RelProvisionsDependencyFor)
	}
}

func TestDiscoverTerraformIAMSSMConfigReadEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-terraform-stack",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "shared/resources.tf",
				"content": `data "aws_iam_policy_document" "consumer" {
  statement {
    sid = "AllowReadSSMParameters"
    actions = [
      "ssm:GetParameter",
      "ssm:GetParameters",
      "ssm:GetParametersByPath",
    ]
    resources = [
      "arn:aws:ssm:us-east-1:123456789012:parameter/configd/payments-service/client/*",
    ]
  }
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	var configRead *EvidenceFact
	for i := range evidence {
		item := evidence[i]
		if item.TargetRepoID == "repo-payments" && item.RelationshipType == RelReadsConfigFrom {
			configRead = &item
		}
		if item.TargetRepoID == "repo-payments" &&
			item.EvidenceKind == EvidenceKindTerraformConfigPath &&
			item.RelationshipType == RelProvisionsDependencyFor {
			t.Fatalf("IAM SSM config read must not emit provisioning evidence: %#v", item)
		}
	}
	if configRead == nil {
		t.Fatalf("missing %q evidence in %#v", RelReadsConfigFrom, evidence)
	}
	if configRead.EvidenceKind != EvidenceKindTerraformIAMPermission {
		t.Fatalf("kind = %q, want %q", configRead.EvidenceKind, EvidenceKindTerraformIAMPermission)
	}
	if got, want := configRead.Details["permission_family"], "ssm_config_read"; got != want {
		t.Fatalf("permission_family = %#v, want %#v", got, want)
	}
	if got, want := configRead.Details["matched_resource"], "/configd/payments-service/client/*"; got != want {
		t.Fatalf("matched_resource = %#v, want %#v", got, want)
	}
}

func TestDiscoverTerraformConfigPathWithoutIAMReadStillProvisions(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-terraform-stack",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "shared/resources.tf",
				"content":       `config_path = "/configd/payments-service/runtime.yaml"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindTerraformConfigPath) {
		t.Fatal("missing Terraform config path evidence")
	}
	if !hasRelationshipType(evidence, RelProvisionsDependencyFor) {
		t.Fatalf("missing %q relationship evidence", RelProvisionsDependencyFor)
	}
	if hasRelationshipType(evidence, RelReadsConfigFrom) {
		t.Fatalf("unexpected %q relationship evidence for a non-IAM config path", RelReadsConfigFrom)
	}
}

func TestDiscoverTerraformModuleSourceEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-stack",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "main.tf",
				"content": `module "service" {
  source = "git::https://github.com/example/terraform-modules-shared.git//modules/edge-service?ref=v1.2.3"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-shared-modules", Aliases: []string{"terraform-modules-shared"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if !hasEvidenceKind(evidence, EvidenceKindTerraformModuleSource) {
		t.Fatal("missing TERRAFORM_MODULE_SOURCE evidence")
	}
	if !hasRelationshipType(evidence, RelUsesModule) {
		t.Fatalf("missing %q relationship evidence", RelUsesModule)
	}
}

func TestDiscoverTerragruntModuleSourceEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-live",
			Payload: map[string]any{
				"artifact_type": "terragrunt",
				"relative_path": "env/dev/terragrunt.hcl",
				"content": `terraform {
  source = "git::git@github.com:example-org/terraform-module-eks.git//wrapper?ref=${feature.version.value}"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-terraform-module-eks", Aliases: []string{"terraform-module-eks"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if !hasEvidenceKind(evidence, EvidenceKindTerraformModuleSource) {
		t.Fatal("missing TERRAFORM_MODULE_SOURCE evidence")
	}
	if !hasRelationshipType(evidence, RelUsesModule) {
		t.Fatalf("missing %q relationship evidence", RelUsesModule)
	}
}

func TestDiscoverTerraformRegistryModuleSourceDoesNotCreateRepoEdge(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-live",
			Payload: map[string]any{
				"artifact_type": "terragrunt",
				"relative_path": "env/dev/terragrunt.hcl",
				"content": `terraform {
  source = "tfr:///terraform-aws-modules/eks/aws?version=19.0.0"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-local-eks", Aliases: []string{"eks"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if hasRelationshipType(evidence, RelUsesModule) {
		t.Fatalf("unexpected %q relationship evidence for registry module source", RelUsesModule)
	}
}

func TestDiscoverHelmChartEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/Chart.yaml",
				"content":       "name: my-app\ndependencies:\n  - name: base\n    repository: payments-service\n",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindHelmChart {
		t.Errorf("kind = %q", evidence[0].EvidenceKind)
	}
	if evidence[0].RelationshipType != RelDeploysFrom {
		t.Errorf("type = %q", evidence[0].RelationshipType)
	}
}

// TestDiscoverHelmValuesEvidence proves the HELM_VALUES_REFERENCE positive
// path runs through the structured helm_values.image_repositories bucket
// (issue #12640). Raw values content alone emits no evidence -- see
// TestHelmValuesWithoutParsedDataEmitsNoEvidence -- so this test feeds the
// parsed_file_data shape the YAML parser emits for a values file.
func TestDiscoverHelmValuesEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name":               "values",
							"image_repositories": "ghcr.io/example/payments-service:1.2.3",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindHelmValues {
		t.Errorf("kind = %q", evidence[0].EvidenceKind)
	}
	if evidence[0].RelationshipType != RelDeploysFrom {
		t.Errorf("type = %q", evidence[0].RelationshipType)
	}
}

func TestDiscoverStructuredHelmEvidenceIncludesNormalizedFirstPartyDetails(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/Chart.yaml",
				"parsed_file_data": map[string]any{
					"helm_charts": []any{
						map[string]any{
							"name":                    "payments",
							"dependencies":            "payments-service",
							"dependency_repositories": "file://../payments-service",
						},
					},
				},
			},
		},
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/app/values.yaml",
				"parsed_file_data": map[string]any{
					"helm_values": []any{
						map[string]any{
							"name":               "values",
							"image_repositories": "ghcr.io/example/payments-service:1.2.3",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 3 {
		t.Fatalf("len(evidence) = %d, want 3", len(evidence))
	}

	var sawDependencyRepository bool
	var sawImageRepository bool
	for _, item := range evidence {
		switch item.Details["first_party_ref_kind"] {
		case "helm_dependency_repository":
			sawDependencyRepository = true
			if got, want := item.Details["first_party_ref_normalized"], "../payments-service"; got != want {
				t.Fatalf("dependency repository normalized = %#v, want %#v", got, want)
			}
			if got, want := item.Details["helm_chart_name"], "payments"; got != want {
				t.Fatalf("helm_chart_name = %#v, want %#v", got, want)
			}
		case "helm_image_repository":
			sawImageRepository = true
			if got, want := item.Details["first_party_ref_normalized"], "ghcr.io/example/payments-service"; got != want {
				t.Fatalf("image repository normalized = %#v, want %#v", got, want)
			}
			if got, want := item.Details["helm_values_name"], "values"; got != want {
				t.Fatalf("helm_values_name = %#v, want %#v", got, want)
			}
		}
	}
	if !sawDependencyRepository {
		t.Fatal("missing normalized Helm dependency repository evidence details")
	}
	if !sawImageRepository {
		t.Fatal("missing normalized Helm image repository evidence details")
	}
}

func TestDiscoverKustomizeEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"relative_path": "overlays/prod/kustomization.yaml",
				"content":       "resources:\n  - ../../payments-service/base\nnamePrefix: dev-\n",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) < 1 {
		t.Fatalf("len = %d, want >= 1", len(evidence))
	}
	found := false
	for _, e := range evidence {
		if e.EvidenceKind == EvidenceKindKustomizeResource {
			found = true
		}
	}
	if !found {
		t.Error("expected KUSTOMIZE_RESOURCE_REFERENCE evidence")
	}
}

func TestDiscoverKustomizeEvidenceTypedKinds(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"relative_path": "overlays/prod/kustomization.yaml",
				"content": `resources:
  - ../../payments-service/base
helmCharts:
  - name: payments-service
    repo: https://github.com/myorg/payments-service
images:
  - name: payments-service
    newName: ghcr.io/myorg/payments-service
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindKustomizeResource) {
		t.Fatal("missing KUSTOMIZE_RESOURCE_REFERENCE evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindKustomizeHelmChart) {
		t.Fatal("missing KUSTOMIZE_HELM_CHART_REFERENCE evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindKustomizeImage) {
		t.Fatal("missing KUSTOMIZE_IMAGE_REFERENCE evidence")
	}
}

func TestDiscoverArgoCDEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/payments.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  source:
    repoURL: 'https://github.com/myorg/payments-service.git'
    targetRevision: HEAD
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindArgoCDAppSource {
		t.Errorf("kind = %q", evidence[0].EvidenceKind)
	}
	if evidence[0].Confidence != 0.95 {
		t.Errorf("confidence = %f", evidence[0].Confidence)
	}
}

func TestDiscoverStructuredArgoCDEvidenceIncludesNormalizedFirstPartyDetails(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/payments.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":            "payments",
							"source_repo":     "https://github.com/myorg/payments-service.git",
							"source_path":     "deploy/overlays/prod",
							"source_root":     "deploy/",
							"source_revision": "main",
							"dest_name":       "prod-cluster",
						},
					},
					"argocd_applicationsets": []any{
						map[string]any{
							"name":                   "payments-appset",
							"generator_source_repos": "https://github.com/myorg/payments-config.git",
							"generator_source_paths": "argocd/payments/*/config.yaml",
							"source_roots":           "argocd/payments/",
							"template_source_repos":  "https://github.com/myorg/payments-service.git",
							"template_source_paths":  "deploy/overlays/prod",
							"template_source_roots":  "deploy/",
							"dest_name":              "prod-cluster",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"payments-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 4 {
		t.Fatalf("len(evidence) = %d, want 4", len(evidence))
	}

	var sawAppSource bool
	var sawDiscovery bool
	var sawDeploySource bool
	for _, item := range evidence {
		switch item.EvidenceKind {
		case EvidenceKindArgoCDAppSource:
			sawAppSource = true
			if got, want := item.Details["first_party_ref_kind"], "argocd_application_source"; got != want {
				t.Fatalf("application ref kind = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_path"], "deploy/overlays/prod"; got != want {
				t.Fatalf("application ref path = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_root"], "deploy/"; got != want {
				t.Fatalf("application ref root = %#v, want %#v", got, want)
			}
		case EvidenceKindArgoCDApplicationSetDiscovery:
			sawDiscovery = true
			if got, want := item.Details["first_party_ref_kind"], "argocd_applicationset_discovery"; got != want {
				t.Fatalf("appset discovery ref kind = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_root"], "argocd/payments/"; got != want {
				t.Fatalf("appset discovery ref root = %#v, want %#v", got, want)
			}
		case EvidenceKindArgoCDApplicationSetDeploySource:
			sawDeploySource = true
			if got, want := item.Details["first_party_ref_kind"], "argocd_applicationset_template_source"; got != want {
				t.Fatalf("appset deploy ref kind = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_root"], "deploy/"; got != want {
				t.Fatalf("appset deploy ref root = %#v, want %#v", got, want)
			}
		}
	}

	if !sawAppSource {
		t.Fatal("missing structured ArgoCD application evidence")
	}
	if !sawDiscovery {
		t.Fatal("missing structured ArgoCD ApplicationSet discovery evidence")
	}
	if !sawDeploySource {
		t.Fatal("missing structured ArgoCD ApplicationSet deploy evidence")
	}
}

func TestDiscoverStructuredArgoCDEvidenceMatchesApplicationMultiSourceRepos(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/multi-source.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":             "multi-source",
							"source_repos":     "https://github.com/myorg/helm-charts.git,https://github.com/myorg/config-repo.git",
							"source_paths":     "charts/comprehensive-app,",
							"source_revisions": "main,main",
							"source_roots":     "charts/comprehensive-app/,",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-charts", Aliases: []string{"helm-charts"}},
		{RepoID: "repo-config", Aliases: []string{"config-repo"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len(evidence) = %d, want 2: %#v", len(evidence), evidence)
	}

	targets := map[string]bool{}
	for _, item := range evidence {
		if item.EvidenceKind != EvidenceKindArgoCDAppSource {
			t.Fatalf("EvidenceKind = %q, want %q", item.EvidenceKind, EvidenceKindArgoCDAppSource)
		}
		targets[item.TargetRepoID] = true
		switch item.TargetRepoID {
		case "repo-charts":
			if got, want := item.Details["first_party_ref_path"], "charts/comprehensive-app"; got != want {
				t.Fatalf("repo-charts first_party_ref_path = %#v, want %#v", got, want)
			}
			if got, want := item.Details["first_party_ref_root"], "charts/comprehensive-app/"; got != want {
				t.Fatalf("repo-charts first_party_ref_root = %#v, want %#v", got, want)
			}
		case "repo-config":
			if _, ok := item.Details["first_party_ref_path"]; ok {
				t.Fatalf("repo-config must not inherit first_party_ref_path: %#v", item.Details)
			}
			if _, ok := item.Details["first_party_ref_root"]; ok {
				t.Fatalf("repo-config must not inherit first_party_ref_root: %#v", item.Details)
			}
		}
	}
	for _, want := range []string{"repo-charts", "repo-config"} {
		if !targets[want] {
			t.Fatalf("missing ArgoCD Application multi-source evidence for %s in %#v", want, evidence)
		}
	}
}

func TestDiscoverGitHubActionsReusableWorkflowEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/deploy.yaml",
				"content": `name: Deploy
jobs:
  deploy:
    uses: myorg/deployment-helm/.github/workflows/deploy.yaml@main
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-deploy", Aliases: []string{"deployment-helm"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindGitHubActionsReusableWorkflow {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindGitHubActionsReusableWorkflow)
	}
	if evidence[0].RelationshipType != RelDeploysFrom {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDeploysFrom)
	}
	if evidence[0].TargetRepoID != "repo-deploy" {
		t.Fatalf("target = %q, want %q", evidence[0].TargetRepoID, "repo-deploy")
	}
	if got, want := evidence[0].Details["first_party_ref_kind"], "github_actions_reusable_workflow"; got != want {
		t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_path"], ".github/workflows/deploy.yaml"; got != want {
		t.Fatalf("first_party_ref_path = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_version"], "main"; got != want {
		t.Fatalf("first_party_ref_version = %#v, want %#v", got, want)
	}
}

func TestDiscoverGitHubActionsCheckoutRepositoryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/deploy.yaml",
				"content": `name: Deploy
jobs:
  deploy:
    steps:
      - uses: actions/checkout@v4
        with:
          repository: myorg/deployment-kustomize
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-kustomize", Aliases: []string{"deployment-kustomize"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindGitHubActionsCheckoutRepository {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindGitHubActionsCheckoutRepository)
	}
	if evidence[0].RelationshipType != RelDiscoversConfigIn {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDiscoversConfigIn)
	}
	if evidence[0].TargetRepoID != "repo-kustomize" {
		t.Fatalf("target = %q, want %q", evidence[0].TargetRepoID, "repo-kustomize")
	}
}

func TestDiscoverGitHubActionsAutomationRepositoryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/pr-command-dispatch.yml",
				"content": `name: 'Pull Request: Command Dispatch'
jobs:
  dispatch-command:
    uses: example-org/shared-automation/.github/workflows/node-api-command-processing.yml@v2
    with:
      automation-repo: 'example-org/shared-automation'
      automation-repo-ref: 'refs/tags/v2'
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-automation", Aliases: []string{"shared-automation", "example-org/shared-automation"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len = %d, want 2", len(evidence))
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsReusableWorkflow) {
		t.Fatal("missing reusable workflow evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsWorkflowInputRepository) {
		t.Fatal("missing automation repository evidence")
	}
	if !hasRelationshipType(evidence, RelDiscoversConfigIn) {
		t.Fatalf("missing %q evidence", RelDiscoversConfigIn)
	}
}

func TestDiscoverGitHubActionsWorkflowInputRepositoryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/pr-command-dispatch.yml",
				"content": `name: 'Pull Request: Command Dispatch'
jobs:
  dispatch-command:
    uses: example-org/shared-automation/.github/workflows/node-api-command-processing.yml@v2
    with:
      workflow_input_repository: 'example-org/shared-automation'
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-automation", Aliases: []string{"shared-automation", "example-org/shared-automation"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len = %d, want 2", len(evidence))
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsReusableWorkflow) {
		t.Fatal("missing reusable workflow evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsWorkflowInputRepository) {
		t.Fatal("missing workflow input repository evidence")
	}
	if !hasRelationshipType(evidence, RelDiscoversConfigIn) {
		t.Fatalf("missing %q evidence", RelDiscoversConfigIn)
	}
}

func TestDiscoverGitHubActionsWorkflowInputRepositoriesEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/deploy.yaml",
				"content": `jobs:
  deploy:
    uses: example-org/shared-automation/.github/workflows/deploy.yaml@main
    with:
      workflow_input_repositories:
        - example-org/automation-fallback
        - example-org/shared-automation
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-automation-fallback", Aliases: []string{"example-org/automation-fallback", "automation-fallback"}},
		{RepoID: "repo-core-automation", Aliases: []string{"example-org/shared-automation", "shared-automation"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 3 {
		t.Fatalf("len(evidence) = %d, want 3", len(evidence))
	}
	if !hasRelationshipType(evidence, RelDiscoversConfigIn) {
		t.Fatalf("missing %q evidence", RelDiscoversConfigIn)
	}

	targetRepoIDs := make(map[string]struct{}, len(evidence))
	for _, item := range evidence {
		targetRepoIDs[item.TargetRepoID] = struct{}{}
	}
	for _, want := range []string{"repo-automation-fallback", "repo-core-automation"} {
		if _, ok := targetRepoIDs[want]; !ok {
			t.Fatalf("missing target repo %q in %#v", want, targetRepoIDs)
		}
	}
}

func TestDiscoverGitHubActionsActionRepositoryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/update-providers.yml",
				"content": `name: Update providers
jobs:
  update:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: hashicorp/setup-terraform@v3
      - uses: peter-evans/create-pull-request@v5
      - uses: ./.github/actions/local-helper
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-hashicorp-setup-terraform", Aliases: []string{"hashicorp/setup-terraform", "setup-terraform"}},
		{RepoID: "repo-peter-evans-create-pr", Aliases: []string{"peter-evans/create-pull-request", "create-pull-request"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len = %d, want 2", len(evidence))
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsActionRepository) {
		t.Fatal("missing GitHub Actions action repository evidence")
	}
	if !hasRelationshipType(evidence, RelDependsOn) {
		t.Fatalf("missing %q evidence", RelDependsOn)
	}
	for _, item := range evidence {
		if item.EvidenceKind != EvidenceKindGitHubActionsActionRepository {
			continue
		}
		if got, want := item.Details["first_party_ref_kind"], "github_actions_action"; got != want {
			t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
		}
		if got, ok := item.Details["first_party_ref_version"].(string); !ok || got == "" {
			t.Fatalf("first_party_ref_version = %#v, want non-empty string", item.Details["first_party_ref_version"])
		}
	}
}

func TestDiscoverGitHubActionsLocalReusableWorkflowEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "github_actions_workflow",
				"relative_path": ".github/workflows/deploy-local.yml",
				"content": `name: Deploy local
jobs:
  deploy:
    uses: ./.github/workflows/release.yaml
  verify:
    uses: .github/workflows/verify.yaml@main
`,
			},
		},
	}

	evidence := discoverEvidence(t, envelopes, nil)
	if len(evidence) != 2 {
		t.Fatalf("len = %d, want 2", len(evidence))
	}
	if !hasEvidenceKind(evidence, EvidenceKindGitHubActionsLocalReusableWorkflow) {
		t.Fatal("missing local reusable workflow evidence")
	}
	if !hasRelationshipType(evidence, RelDeploysFrom) {
		t.Fatalf("missing %q evidence", RelDeploysFrom)
	}
	for _, item := range evidence {
		if item.EvidenceKind != EvidenceKindGitHubActionsLocalReusableWorkflow {
			continue
		}
		if item.SourceRepoID != "repo-service" || item.TargetRepoID != "repo-service" {
			t.Fatalf("same-repo workflow evidence = %#v, want repo-service self edge", item)
		}
	}
}

func TestDiscoverDockerComposeEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "docker_compose",
				"relative_path": "docker-compose.yaml",
				"content": `services:
  payments:
    build:
      context: ../payments-service
    depends_on:
      - checkout-service
  checkout:
    image: ghcr.io/myorg/checkout-service:latest
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-checkout", Aliases: []string{"checkout-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 3 {
		t.Fatalf("len = %d, want 3", len(evidence))
	}
	if !hasEvidenceKind(evidence, EvidenceKindDockerComposeBuildContext) {
		t.Fatal("missing Docker Compose build-context evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindDockerComposeImage) {
		t.Fatal("missing Docker Compose image evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindDockerComposeDependsOn) {
		t.Fatal("missing Docker Compose depends_on evidence")
	}
}

func TestDiscoverJenkinsSharedLibraryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content":       "@Library('pipelines') _\n",
				"parsed_file_data": map[string]any{
					"shared_libraries": []any{"pipelines"},
					"pipeline_calls":   []any{"deployService"},
					"entry_points":     []any{"dist/api.js"},
					"shell_commands":   []any{"ansible-playbook playbooks/deploy.yml -i inventories/prod.yml"},
					"ansible_playbook_hints": []any{
						map[string]any{
							"playbook":  "playbooks/deploy.yml",
							"inventory": "inventories/prod.yml",
							"command":   "ansible-playbook playbooks/deploy.yml -i inventories/prod.yml",
						},
					},
					"use_configd":    true,
					"has_pre_deploy": true,
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-pipelines", Aliases: []string{"pipelines"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindJenkinsSharedLibrary {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindJenkinsSharedLibrary)
	}
	if evidence[0].RelationshipType != RelDiscoversConfigIn {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDiscoversConfigIn)
	}
	if evidence[0].TargetRepoID != "repo-pipelines" {
		t.Fatalf("target = %q, want %q", evidence[0].TargetRepoID, "repo-pipelines")
	}
	if got, want := evidence[0].Details["pipeline_calls"], []string{"deployService"}; !stringSlicesEqual(got, want) {
		t.Fatalf("pipeline_calls = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["entry_points"], []string{"dist/api.js"}; !stringSlicesEqual(got, want) {
		t.Fatalf("entry_points = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["shell_commands"], []string{"ansible-playbook playbooks/deploy.yml -i inventories/prod.yml"}; !stringSlicesEqual(got, want) {
		t.Fatalf("shell_commands = %#v, want %#v", got, want)
	}
	hints, ok := evidence[0].Details["ansible_playbook_hints"].([]map[string]any)
	if !ok || len(hints) != 1 {
		t.Fatalf("ansible_playbook_hints = %#v, want 1 hint", evidence[0].Details["ansible_playbook_hints"])
	}
	if got, want := hints[0]["playbook"], "playbooks/deploy.yml"; got != want {
		t.Fatalf("ansible_playbook_hints[0].playbook = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["use_configd"], true; got != want {
		t.Fatalf("use_configd = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["has_pre_deploy"], true; got != want {
		t.Fatalf("has_pre_deploy = %#v, want %#v", got, want)
	}
}

func TestDiscoverJenkinsSharedLibraryEvidenceTrimsVersionSuffix(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content":       "@Library('pipelines@v2') _\n",
				"parsed_file_data": map[string]any{
					"shared_libraries": []any{"pipelines@v2", "pipelines"},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-pipelines", Aliases: []string{"pipelines"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindJenkinsSharedLibrary {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindJenkinsSharedLibrary)
	}
	if got, want := evidence[0].Details["shared_library"], "pipelines"; got != want {
		t.Fatalf("shared_library = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_kind"], "jenkins_shared_library"; got != want {
		t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
	}
}

func TestDiscoverJenkinsGitHubRepositoryEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content": `node {
  git url: "https://github.com/example-org/terraform-modules-aws.git"
}`,
				"parsed_file_data": map[string]any{
					"pipeline_calls": []any{"deployService"},
					"entry_points":   []any{"dist/api.js"},
					"shell_commands": []any{
						`git clone https://github.com/example-org/terraform-modules-aws.git`,
					},
					"github_repositories": []any{
						map[string]any{"repo_name": "terraform-modules-aws", "name": "terraform-modules-aws"},
					},
					"use_configd": true,
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-modules", Aliases: []string{"terraform-modules-aws"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindJenkinsGitHubRepository {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindJenkinsGitHubRepository)
	}
	if evidence[0].RelationshipType != RelDiscoversConfigIn {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDiscoversConfigIn)
	}
	if evidence[0].TargetRepoID != "repo-modules" {
		t.Fatalf("target = %q, want %q", evidence[0].TargetRepoID, "repo-modules")
	}
	if got, want := evidence[0].Details["pipeline_calls"], []string{"deployService"}; !stringSlicesEqual(got, want) {
		t.Fatalf("pipeline_calls = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["entry_points"], []string{"dist/api.js"}; !stringSlicesEqual(got, want) {
		t.Fatalf("entry_points = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["use_configd"], true; got != want {
		t.Fatalf("use_configd = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_kind"], "jenkins_repository"; got != want {
		t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_name"], "terraform-modules-aws"; got != want {
		t.Fatalf("first_party_ref_name = %#v, want %#v", got, want)
	}
}

func TestDiscoverAnsibleRoleReferenceEvidenceIncludesResolvedMetadata(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ops",
			Payload: map[string]any{
				"artifact_type": "ansible_playbook",
				"relative_path": "playbooks/site.yml",
				"content": `- hosts: all
  roles:
    - role: payments-service
      src: git+https://github.com/myorg/payments-service.git
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindAnsibleRoleReference {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindAnsibleRoleReference)
	}
	if evidence[0].RelationshipType != RelDependsOn {
		t.Fatalf("type = %q, want %q", evidence[0].RelationshipType, RelDependsOn)
	}
	if evidence[0].TargetRepoID != "repo-payments" {
		t.Fatalf("target = %q, want %q", evidence[0].TargetRepoID, "repo-payments")
	}
	if got, want := evidence[0].Details["role_name"], "payments-service"; got != want {
		t.Fatalf("role_name = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["reference_key"], "roles"; got != want {
		t.Fatalf("reference_key = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["source_ref"], "git+https://github.com/myorg/payments-service.git"; got != want {
		t.Fatalf("source_ref = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_kind"], "ansible_role_source"; got != want {
		t.Fatalf("first_party_ref_kind = %#v, want %#v", got, want)
	}
	if got, want := evidence[0].Details["first_party_ref_name"], "payments-service"; got != want {
		t.Fatalf("first_party_ref_name = %#v, want %#v", got, want)
	}
}

func TestDiscoverDockerfileSourceLabelEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-runtime",
			Payload: map[string]any{
				"artifact_type": "dockerfile",
				"relative_path": "Dockerfile",
				"content":       `FROM alpine:3.20`,
				"parsed_file_data": map[string]any{
					"dockerfile_labels": []any{
						map[string]any{
							"name":  "org.opencontainers.image.source",
							"value": "https://github.com/acme/payments-service.git",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if got, want := evidence[0].EvidenceKind, EvidenceKindDockerfileSourceLabel; got != want {
		t.Fatalf("kind = %q, want %q", got, want)
	}
	if got, want := evidence[0].RelationshipType, RelDeploysFrom; got != want {
		t.Fatalf("type = %q, want %q", got, want)
	}
	if got, want := evidence[0].TargetRepoID, "repo-payments"; got != want {
		t.Fatalf("target = %q, want %q", got, want)
	}
	if got, want := evidence[0].Details["source_label"], "org.opencontainers.image.source"; got != want {
		t.Fatalf("source_label = %#v, want %#v", got, want)
	}
}

func TestDiscoverDockerfileBaseImageDoesNotEmitRepoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-runtime",
			Payload: map[string]any{
				"artifact_type":    "dockerfile",
				"relative_path":    "Dockerfile",
				"content":          `FROM ghcr.io/acme/payments-service:latest`,
				"parsed_file_data": map[string]any{},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len = %d, want 0", len(evidence))
	}
}

func TestDiscoverDockerfileStageAliasDoesNotEmitRepoEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-runtime",
			Payload: map[string]any{
				"artifact_type": "dockerfile",
				"relative_path": "Dockerfile",
				"content": `FROM golang:1.24 AS builder
COPY --from=builder /out/app /app
FROM alpine:3.20 AS runtime
COPY --from=builder /out/app /app
`,
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{
						map[string]any{
							"name":        "builder",
							"base_image":  "golang",
							"copies_from": "",
						},
						map[string]any{
							"name":        "runtime",
							"base_image":  "alpine",
							"copies_from": "builder",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len = %d, want 0 for Dockerfile stage aliases", len(evidence))
	}
}

func stringSlicesEqual(got any, want []string) bool {
	values, ok := got.([]string)
	if !ok {
		return false
	}
	return slices.Equal(values, want)
}

func TestIsTerraformArtifactIncludesVariableFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		artifactType string
		filePath     string
		want         bool
	}{
		{
			name:     "tfvars suffix",
			filePath: "env/prod/terraform.tfvars",
			want:     true,
		},
		{
			name:     "tfvars json suffix",
			filePath: "env/prod/terraform.tfvars.json",
			want:     true,
		},
		{
			name:         "terraform hcl artifact type",
			artifactType: "terraform_hcl",
			filePath:     "env/prod/terraform.tfvars.json",
			want:         true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := isTerraformArtifact(tt.artifactType, tt.filePath); got != tt.want {
				t.Fatalf("isTerraformArtifact(%q, %q) = %t, want %t", tt.artifactType, tt.filePath, got, tt.want)
			}
		})
	}
}

func TestDiscoverArgoCDApplicationSetEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/applicationset.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/payments-config.git
        files:
          - path: argocd/*/config.yaml
  template:
    spec:
      destination:
        name: prod-cluster
      source:
        repoURL: https://github.com/myorg/payments-service.git
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"payments-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery) {
		t.Fatal("missing ARGOCD_APPLICATIONSET_DISCOVERY evidence")
	}
	if !hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource) {
		t.Fatal("missing ARGOCD_APPLICATIONSET_DEPLOY_SOURCE evidence")
	}
	if !hasRelationshipType(evidence, RelDiscoversConfigIn) {
		t.Fatal("missing DISCOVERS_CONFIG_IN relationship evidence")
	}
}

func TestDiscoverArgoCDApplicationSetEvaluatesGitFileGeneratorYAML(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/services.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: services/**/service.yaml
  template:
    spec:
      sources:
        - repoURL: "{{ .service.repoURL }}"
          path: "{{ .service.overlayPath }}"
        - repoURL: https://charts.example.invalid
          chart: "{{ .helm.chart }}"
`,
			},
		},
		{
			ScopeID: "repo-config",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "services/prod/payments/service.yaml",
				"content": `service:
  repoURL: https://github.com/myorg/payments-service.git
  overlayPath: deploy/overlays/prod
helm:
  chart: payments
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	discovery, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery)
	if !ok {
		t.Fatal("missing ApplicationSet discovery evidence")
	}
	if got, want := discovery.TargetRepoID, "repo-config"; got != want {
		t.Fatalf("discovery target = %q, want %q", got, want)
	}

	deploySource, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource)
	if !ok {
		t.Fatal("missing evaluated ApplicationSet deploy-source evidence")
	}
	if got, want := deploySource.SourceRepoID, "repo-payments"; got != want {
		t.Fatalf("deploy source = %q, want %q", got, want)
	}
	if got, want := deploySource.TargetRepoID, "repo-config"; got != want {
		t.Fatalf("deploy target = %q, want %q", got, want)
	}
	if got, want := deploySource.Details["deploy_repo_url"], "https://github.com/myorg/payments-service.git"; got != want {
		t.Fatalf("deploy repo url = %#v, want %#v", got, want)
	}
}

func TestDiscoverArgoCDApplicationSetSharedChartConfigDoesNotInventDeploySource(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/platform.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: platform/*/settings.yaml
  template:
    spec:
      sources:
        - repoURL: "{{ .helm.repoURL }}"
          chart: "{{ .helm.chart }}"
        - repoURL: "{{ .git.repoURL }}"
          path: platform/{{ .environment }}
`,
			},
		},
		{
			ScopeID: "repo-config",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "platform/prod/settings.yaml",
				"content": `environment: prod
helm:
  repoURL: https://charts.example.invalid
  chart: shared-platform
git:
  repoURL: https://github.com/myorg/platform-config.git
client:
  repository: payments-service
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery) {
		t.Fatal("missing ApplicationSet discovery evidence")
	}
	if hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource) {
		t.Fatalf("unexpected deploy-source evidence: %#v", evidence)
	}
}

func TestDiscoverArgoCDApplicationSetDeploySourceFromConfigServiceIdentity(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/services.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: services/*/config.yaml
  template:
    spec:
      sources:
        - repoURL: "{{ .helm.repoURL }}"
          chart: "{{ .helm.chart }}"
        - repoURL: "{{ .git.repoURL }}"
          path: "{{ .git.overlayPath }}"
`,
			},
		},
		{
			ScopeID: "repo-config",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "services/prod/config.yaml",
				"content": `addon: payments-service
environment: prod
git:
  repoURL: https://github.com/myorg/platform-config.git
  overlayPath: services/prod
helm:
  repoURL: https://charts.example.invalid
  chart: shared-service
  releaseName: payments-service
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	deploySource, ok := findEvidenceByKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource)
	if !ok {
		t.Fatalf("missing service-identity deploy-source evidence: %#v", evidence)
	}
	if got, want := deploySource.SourceRepoID, "repo-payments"; got != want {
		t.Fatalf("deploy source = %q, want %q", got, want)
	}
	if got, want := deploySource.TargetRepoID, "repo-config"; got != want {
		t.Fatalf("deploy target = %q, want %q", got, want)
	}
}

func TestDiscoverArgoCDApplicationSetUnsupportedTemplateStaysDiscoveryOnly(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/services.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: services/*/service.yaml
  template:
    spec:
      source:
        repoURL: "{{ index .service \"repoURL\" }}"
`,
			},
		},
		{
			ScopeID: "repo-config",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "services/payments/service.yaml",
				"content": `service:
  repoURL: https://github.com/myorg/payments-service.git
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery) {
		t.Fatal("missing ApplicationSet discovery evidence")
	}
	if hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource) {
		t.Fatalf("unexpected deploy-source evidence: %#v", evidence)
	}
}

func TestDiscoverArgoCDApplicationSetTemplateLiteralDoesNotMatchBroadAlias(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "applicationsets/services.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - git:
        repoURL: https://github.com/myorg/platform-config.git
        files:
          - path: services/*/service.yaml
  template:
    spec:
      source:
        repoURL: "{{ .service.repoURL }}"
`,
			},
		},
		{
			ScopeID: "repo-config",
			Payload: map[string]any{
				"artifact_type": "yaml",
				"relative_path": "services/payments/service.yaml",
				"content":       `service: {}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-config", Aliases: []string{"platform-config"}},
		{RepoID: "repo-service", Aliases: []string{"service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if !hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDiscovery) {
		t.Fatal("missing ApplicationSet discovery evidence")
	}
	if hasEvidenceKind(evidence, EvidenceKindArgoCDApplicationSetDeploySource) {
		t.Fatalf("unexpected deploy-source evidence: %#v", evidence)
	}
}

func TestDiscoverEvidenceSelfReferenceSkipped(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "infra-repo"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-infra", Aliases: []string{"infra-repo"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 0 {
		t.Errorf("len = %d, want 0 (self-reference)", len(evidence))
	}
}

func TestDiscoverEvidenceDeduplication(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"parsed_file_data": map[string]any{
					"terraform_repo_references": []any{
						map[string]any{"ref_kind": "app_repo", "value": "payments-service"},
						map[string]any{"ref_kind": "app_repo", "value": "payments-service"},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	// Even with two identical matches in the same file, dedup by (kind, src, tgt, path).
	if len(evidence) != 1 {
		t.Errorf("len = %d, want 1 (deduped per file)", len(evidence))
	}
}

func TestIsTerraformArtifact(t *testing.T) {
	t.Parallel()

	tests := []struct {
		artifactType string
		filePath     string
		want         bool
	}{
		{"terraform", "main.tf", true},
		{"terragrunt", "terragrunt.hcl", true},
		{"", "modules/vpc.tf", true},
		{"", "config.tf.json", true},
		{"", "data.hcl", true},
		{"", "values.yaml", false},
		{"helm", "Chart.yaml", false},
	}
	for _, tt := range tests {
		got := isTerraformArtifact(tt.artifactType, tt.filePath)
		if got != tt.want {
			t.Errorf("isTerraformArtifact(%q, %q) = %v, want %v",
				tt.artifactType, tt.filePath, got, tt.want)
		}
	}
}

func TestIsHelmArtifact(t *testing.T) {
	t.Parallel()

	tests := []struct {
		artifactType string
		filePath     string
		want         bool
	}{
		{"helm", "Chart.yaml", true},
		{"", "charts/app/Chart.yaml", true},
		{"", "charts/app/Chart.yml", true},
		{"", "values.yaml", true},
		{"", "values-prod.yaml", true},
		{"", "main.tf", false},
	}
	for _, tt := range tests {
		got := isHelmArtifact(tt.artifactType, tt.filePath)
		if got != tt.want {
			t.Errorf("isHelmArtifact(%q, %q) = %v, want %v",
				tt.artifactType, tt.filePath, got, tt.want)
		}
	}
}

func TestIsKustomizeArtifact(t *testing.T) {
	t.Parallel()

	tests := []struct {
		filePath string
		want     bool
	}{
		{"overlays/prod/kustomization.yaml", true},
		{"overlays/prod/kustomization.yml", true},
		{"main.tf", false},
		{"Chart.yaml", false},
	}
	for _, tt := range tests {
		got := isKustomizeArtifact(tt.filePath)
		if got != tt.want {
			t.Errorf("isKustomizeArtifact(%q) = %v, want %v",
				tt.filePath, got, tt.want)
		}
	}
}

// isArgoCDArtifact is retained only as a test oracle for historical content
// markers. Production discovery reads parser-emitted Argo CD buckets.
func isArgoCDArtifact(artifactType, content string) bool {
	if artifactType == "argocd" {
		return true
	}
	return strings.Contains(content, "kind: Application") ||
		strings.Contains(content, "kind: ApplicationSet")
}

func TestIsArgoCDArtifact(t *testing.T) {
	t.Parallel()

	tests := []struct {
		artifactType string
		content      string
		want         bool
	}{
		{"argocd", "", true},
		{"", "kind: Application", true},
		{"", "kind: ApplicationSet", true},
		{"", "kind: Deployment", false},
	}
	for _, tt := range tests {
		got := isArgoCDArtifact(tt.artifactType, tt.content)
		if got != tt.want {
			t.Errorf("isArgoCDArtifact(%q, %q) = %v, want %v",
				tt.artifactType, tt.content, got, tt.want)
		}
	}
}

// TestDiscoverEvidenceFromGoCollectorContentFacts verifies that evidence
// discovery works with the Go collector's content fact payload format, which
// uses content_path/content_body instead of relative_path/content.
func TestDiscoverEvidenceFromGoCollectorContentFacts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type":  "terraform",
				"content_path":   "modules/iam.tf",
				"content_body":   `app_repo = "payments-service"`,
				"content_digest": "sha256:abc123",
				"repo_id":        "repo-infra",
				"language":       "terraform_hcl",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1 (Go collector content fact format)", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindTerraformAppRepo {
		t.Errorf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindTerraformAppRepo)
	}
	if evidence[0].SourceRepoID != "repo-infra" {
		t.Errorf("source = %q, want repo-infra", evidence[0].SourceRepoID)
	}
	if evidence[0].TargetRepoID != "repo-payments" {
		t.Errorf("target = %q, want repo-payments", evidence[0].TargetRepoID)
	}
}

func TestDiscoverEvidenceNormalizesScopedSourceRepositoryID(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "git-repository-scope:repository:r_infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "payments-service"`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repository:r_payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if got, want := evidence[0].SourceRepoID, "repository:r_infra"; got != want {
		t.Fatalf("source repo = %q, want %q", got, want)
	}
}

// TestDiscoverEvidenceFromGoCollectorHelmFacts verifies Helm evidence
// extraction using Go collector content fact format (content_path/content_body).
// It uses Chart.yaml because values files without parsed structured data emit
// no evidence (issue #12640); the content-identity path for values files is
// covered by TestHelmValuesWithoutParsedDataEmitsNoEvidence.
func TestDiscoverEvidenceFromGoCollectorHelmFacts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"content_path": "charts/app/Chart.yaml",
				"content_body": "name: my-app\ndependencies:\n  - name: base\n    repository: payments-service\n",
				"repo_id":      "repo-deploy",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1 (Helm chart via content_path/content_body)", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindHelmChart {
		t.Errorf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindHelmChart)
	}
}

// TestDiscoverEvidenceFromGoCollectorArgoCDFacts verifies ArgoCD evidence
// extraction using Go collector content fact format.
func TestDiscoverEvidenceFromGoCollectorArgoCDFacts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"content_path": "apps/payments.yaml",
				"content_body": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  source:
    repoURL: 'https://github.com/myorg/payments-service.git'
`,
				"repo_id": "repo-gitops",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1 (ArgoCD via content_path/content_body)", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindArgoCDAppSource {
		t.Errorf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindArgoCDAppSource)
	}
}

func TestFileBaseName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path string
		want string
	}{
		{"charts/app/Chart.yaml", "Chart.yaml"},
		{"main.tf", "main.tf"},
		{"a/b/c/d.hcl", "d.hcl"},
	}
	for _, tt := range tests {
		got := fileBaseName(tt.path)
		if got != tt.want {
			t.Errorf("fileBaseName(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestMatchesEntry(t *testing.T) {
	t.Parallel()

	entry := CatalogEntry{RepoID: "repo-1", Aliases: []string{"payments-service", "payments"}}

	if got := matchesEntry("payments-service", entry); got != "payments-service" {
		t.Errorf("got %q, want payments-service", got)
	}
	if got := matchesEntry("PAYMENTS-SERVICE", entry); got != "payments-service" {
		t.Errorf("got %q for case-insensitive match", got)
	}
	if got := matchesEntry("unrelated-repo", entry); got != "" {
		t.Errorf("got %q, want empty for no match", got)
	}
}

func hasEvidenceKind(evidence []EvidenceFact, want EvidenceKind) bool {
	for _, fact := range evidence {
		if fact.EvidenceKind == want {
			return true
		}
	}
	return false
}

func hasRelationshipType(evidence []EvidenceFact, want RelationshipType) bool {
	for _, fact := range evidence {
		if fact.RelationshipType == want {
			return true
		}
	}
	return false
}

// TestDiscoverTerraformEvidenceCapturesByteOffset proves that the Terraform
// evidence extractor records real byte-level citation (start_line, end_line,
// byte_offset, byte_length, commit_sha) in the EvidenceFact.Details map when
// the envelope carries that information.
//
// This is the TDD anchor for issue #3636. The test MUST FAIL before the
// byte-citation capture implementation is added to discoverTerraformEvidence /
// matchCatalog.
func TestDiscoverTerraformEvidenceCapturesByteOffset(t *testing.T) {
	t.Parallel()

	// "app_repo" match starts at byte 0, the value "payments-service" starts
	// after `app_repo = "` (12 bytes). The full match is the whole line.
	content := `app_repo = "payments-service"`
	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       content,
				"commit_sha":    "abc123def456",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	f := evidence[0]

	// commit_sha must flow from envelope payload into Details.
	if got, _ := f.Details["commit_sha"].(string); got != "abc123def456" {
		t.Errorf("Details[commit_sha] = %q, want abc123def456", got)
	}
	// byte_offset must be non-zero or zero but present, and byte_length > 0.
	byteOffset, hasOffset := f.Details["byte_offset"]
	if !hasOffset {
		t.Errorf("Details missing byte_offset")
	}
	byteLength, hasLength := f.Details["byte_length"]
	if !hasLength {
		t.Errorf("Details missing byte_length")
	}
	// The matched capture group "payments-service" is 16 bytes. The full
	// pattern match `app_repo = "payments-service"` is 28 bytes. We expect
	// byte_length to be the length of the full regex match.
	if hasLength {
		switch typed := byteLength.(type) {
		case int:
			if typed <= 0 {
				t.Errorf("byte_length = %d, want > 0", typed)
			}
		case float64:
			if typed <= 0 {
				t.Errorf("byte_length = %v, want > 0", typed)
			}
		default:
			t.Errorf("byte_length type = %T, want int or float64", byteLength)
		}
	}
	if hasOffset {
		switch byteOffset.(type) {
		case int, float64:
			// valid
		default:
			t.Errorf("byte_offset type = %T, want int or float64", byteOffset)
		}
	}

	// start_line and end_line must be present and ≥ 1.
	startLine, hasStart := f.Details["start_line"]
	endLine, hasEnd := f.Details["end_line"]
	if !hasStart {
		t.Errorf("Details missing start_line")
	}
	if !hasEnd {
		t.Errorf("Details missing end_line")
	}
	if hasStart {
		switch typed := startLine.(type) {
		case int:
			if typed < 1 {
				t.Errorf("start_line = %d, want >= 1", typed)
			}
		case float64:
			if typed < 1 {
				t.Errorf("start_line = %v, want >= 1", typed)
			}
		default:
			t.Errorf("start_line type = %T, want int or float64", startLine)
		}
	}
	if hasEnd {
		switch typed := endLine.(type) {
		case int:
			if typed < 1 {
				t.Errorf("end_line = %d, want >= 1", typed)
			}
		case float64:
			if typed < 1 {
				t.Errorf("end_line = %v, want >= 1", typed)
			}
		default:
			t.Errorf("end_line type = %T, want int or float64", endLine)
		}
	}

	// Canonical() must pass Validate() with the captured citation.
	ev := f.Canonical()
	if err := ev.Validate(); err != nil {
		t.Fatalf("Canonical().Validate() error = %v, want nil", err)
	}
	if ev.Citation.CommitSHA != "abc123def456" {
		t.Errorf("Canonical Citation.CommitSHA = %q, want abc123def456", ev.Citation.CommitSHA)
	}
	if ev.Citation.ByteLength <= 0 {
		t.Errorf("Canonical Citation.ByteLength = %d, want > 0", ev.Citation.ByteLength)
	}
	if ev.Citation.StartLine < 1 {
		t.Errorf("Canonical Citation.StartLine = %d, want >= 1", ev.Citation.StartLine)
	}
}

// TestDiscoverTerraformEvidenceMultilineCapturesCorrectLine proves that when a
// Terraform file has multiple lines, the extractor records the correct 1-based
// line number for a match on a non-first line.
func TestDiscoverTerraformEvidenceMultilineCapturesCorrectLine(t *testing.T) {
	t.Parallel()

	// The match is on line 3 (1-based).
	content := "# infra config\nregion = \"us-east-1\"\napp_repo = \"payments-service\"\n"
	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "env/prod/main.tf",
				"content":       content,
				"commit_sha":    "deadbeef",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	f := evidence[0]

	startLine, hasStart := f.Details["start_line"]
	if !hasStart {
		t.Fatalf("Details missing start_line")
	}
	var startLineInt int
	switch typed := startLine.(type) {
	case int:
		startLineInt = typed
	case float64:
		startLineInt = int(typed)
	default:
		t.Fatalf("start_line type = %T", startLine)
	}
	if startLineInt != 3 {
		t.Errorf("start_line = %d, want 3 (match is on third line)", startLineInt)
	}
	if got, _ := f.Details["commit_sha"].(string); got != "deadbeef" {
		t.Errorf("commit_sha = %q, want deadbeef", got)
	}
}

// TestDiscoverEvidenceNoCommitSHAInEnvelopeDegradesSafely proves that when the
// envelope does not carry a commit_sha, the extractor does not fabricate one
// — commit_sha is simply absent from Details (or empty) and the extracted
// evidence still validates via Canonical().
func TestDiscoverEvidenceNoCommitSHAInEnvelopeDegradesSafely(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "payments-service"`,
				// No commit_sha in payload.
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	f := evidence[0]

	// commit_sha must not be fabricated.
	if got, _ := f.Details["commit_sha"].(string); got != "" {
		t.Errorf("Details[commit_sha] = %q, want empty (no fabrication)", got)
	}

	// Canonical must still validate (file path locator is enough).
	ev := f.Canonical()
	if err := ev.Validate(); err != nil {
		t.Fatalf("Canonical().Validate() error = %v, want nil (safe degradation)", err)
	}
}

// TestDiscoverKustomizeDocumentEvidenceCapturesCommitSHA proves that
// discoverKustomizeDocumentEvidence forwards commit_sha into Details for
// resources, helmCharts, and images matches when the envelope carries a SHA.
// This is item 2 of issue #3650: the matchCatalog calls inside
// discoverKustomizeDocumentEvidence previously passed nil extra-details, losing
// the commit_sha even when the envelope carried it.
func TestDiscoverKustomizeDocumentEvidenceCapturesCommitSHA(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		document map[string]any
		kind     EvidenceKind
	}{
		{
			name:     "resources",
			document: map[string]any{"resources": []any{"payments-service"}},
			kind:     EvidenceKindKustomizeResource,
		},
		{
			name:     "helmCharts",
			document: map[string]any{"helmCharts": []any{map[string]any{"name": "payments-service"}}},
			kind:     EvidenceKindKustomizeHelmChart,
		},
		{
			name:     "images",
			document: map[string]any{"images": []any{map[string]any{"name": "payments-service"}}},
			kind:     EvidenceKindKustomizeImage,
		},
	}

	const wantSHA = "kustomize-commit-abc"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matcher := registryRoutingMatcher("payments-service", "repo-payments")
			seen := make(map[evidenceKey]struct{})

			parsed := map[string]any{"kustomize_overlays": []any{map[string]any{
				"resource_refs": []any{"payments-service"},
				"helm_refs":     []any{"payments-service"},
				"image_refs":    []any{"payments-service"},
			}}}
			evidence := discoverStructuredKustomizeEvidence(
				"repo-infra", "overlays/kustomization.yaml", wantSHA, parsed, nil, matcher, seen,
			)

			if len(evidence) == 0 {
				t.Fatalf("no evidence emitted for %s", tc.name)
			}
			for _, f := range evidence {
				got, _ := f.Details["commit_sha"].(string)
				if got != wantSHA {
					t.Errorf("Details[commit_sha] = %q, want %q (kind=%s)", got, wantSHA, tc.kind)
				}
			}
		})
	}
}

// TestDiscoverKustomizeDocumentEvidenceNoCommitSHADegradesSafely proves that
// when the envelope has no commit_sha, discoverKustomizeDocumentEvidence does
// not fabricate one — commit_sha is simply absent from Details.
func TestDiscoverKustomizeDocumentEvidenceNoCommitSHADegradesSafely(t *testing.T) {
	t.Parallel()

	matcher := registryRoutingMatcher("payments-service", "repo-payments")
	seen := make(map[evidenceKey]struct{})

	parsed := map[string]any{"kustomize_overlays": []any{map[string]any{
		"resource_refs": []any{"payments-service"},
	}}}
	evidence := discoverStructuredKustomizeEvidence(
		"repo-infra", "overlays/kustomization.yaml", "", parsed, nil, matcher, seen,
	)

	if len(evidence) == 0 {
		t.Fatal("no evidence emitted")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "" {
			t.Errorf("Details[commit_sha] = %q, want empty (no fabrication)", got)
		}
	}
}

// TestDiscoverJenkinsEvidenceCapturesCommitSHA proves the Jenkins extractor
// forwards commit_sha from the envelope into Details (item 3 of #3650).
func TestDiscoverJenkinsEvidenceCapturesCommitSHA(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content":       "@Library('pipelines') _\n",
				"commit_sha":    "jenkins-commit-abc",
				"parsed_file_data": map[string]any{
					"shared_libraries": []any{"pipelines"},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-pipelines", Aliases: []string{"pipelines"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) == 0 {
		t.Fatal("no Jenkins evidence emitted")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "jenkins-commit-abc" {
			t.Errorf("Details[commit_sha] = %q, want jenkins-commit-abc", got)
		}
	}
}

// TestDiscoverJenkinsEvidenceNoCommitSHADegradesSafely proves the Jenkins
// extractor does not fabricate a commit_sha when the envelope lacks one.
func TestDiscoverJenkinsEvidenceNoCommitSHADegradesSafely(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"relative_path": "Jenkinsfile",
				"content":       "@Library('pipelines') _\n",
				"parsed_file_data": map[string]any{
					"shared_libraries": []any{"pipelines"},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-pipelines", Aliases: []string{"pipelines"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) == 0 {
		t.Fatal("no Jenkins evidence emitted")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "" {
			t.Errorf("Details[commit_sha] = %q, want empty (no fabrication)", got)
		}
	}
}

// TestDiscoverDockerfileEvidenceCapturesCommitSHA proves the Dockerfile
// extractor forwards commit_sha from the envelope into Details (item 3 of
// #3650).
func TestDiscoverDockerfileEvidenceCapturesCommitSHA(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "dockerfile",
				"relative_path": "Dockerfile",
				"content":       "FROM scratch\n",
				"commit_sha":    "docker-commit-abc",
				"parsed_file_data": map[string]any{
					"dockerfile_labels": []any{
						map[string]any{
							"name":  "org.opencontainers.image.source",
							"value": "https://github.com/acme/payments-service",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) == 0 {
		t.Fatal("no Dockerfile evidence emitted")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "docker-commit-abc" {
			t.Errorf("Details[commit_sha] = %q, want docker-commit-abc", got)
		}
	}
}

// TestDiscoverDockerfileEvidenceNoCommitSHADegradesSafely proves the Dockerfile
// extractor does not fabricate a commit_sha when the envelope lacks one.
func TestDiscoverDockerfileEvidenceNoCommitSHADegradesSafely(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-service",
			Payload: map[string]any{
				"artifact_type": "dockerfile",
				"relative_path": "Dockerfile",
				"content":       "FROM scratch\n",
				"parsed_file_data": map[string]any{
					"dockerfile_labels": []any{
						map[string]any{
							"name":  "org.opencontainers.image.source",
							"value": "https://github.com/acme/payments-service",
						},
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) == 0 {
		t.Fatal("no Dockerfile evidence emitted")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "" {
			t.Errorf("Details[commit_sha] = %q, want empty (no fabrication)", got)
		}
	}
}

// TestDiscoverHelmEvidenceCapturesCommitSHA proves that Helm evidence discovery
// also forwards the commit_sha from the envelope into Details, i.e., the fix is
// not limited to the Terraform code path. It uses Chart.yaml because values
// files without parsed structured data emit no evidence (issue #12640).
func TestDiscoverHelmEvidenceCapturesCommitSHA(t *testing.T) {
	t.Parallel()

	content := "name: my-app\ndependencies:\n  - name: base\n    repository: payments-service\n"
	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-platform",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "charts/web/Chart.yaml",
				"content":       content,
				"commit_sha":    "helm-commit-abc",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) == 0 {
		t.Fatal("Helm chart extractor did not match — check alias")
	}
	for _, f := range evidence {
		if got, _ := f.Details["commit_sha"].(string); got != "helm-commit-abc" {
			t.Errorf("Details[commit_sha] = %q, want helm-commit-abc", got)
		}
		ev := f.Canonical()
		if err := ev.Validate(); err != nil {
			t.Fatalf("Canonical().Validate() error = %v", err)
		}
	}
}

func TestDiscoverEvidenceSkipsTombstonedEnvelopesAndContentIndex(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-control", Aliases: []string{"repo-control", "control-repo"}},
		{RepoID: "repo-config", Aliases: []string{"repo-config", "config-repo"}},
		{RepoID: "repo-app", Aliases: []string{"repo-app", "payments-api"}},
	}

	tombstonedTerraform := facts.Envelope{
		FactID:       "fact-tf-tomb",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(1, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			"content":       `module "app" { source = "github.com/acme/payments-api" }`,
		},
	}

	if got := discoverEvidence(t, []facts.Envelope{tombstonedTerraform}, catalog); len(got) != 0 {
		t.Fatalf("discoverEvidence(t, tombstoned terraform) returned %d facts, want 0: %+v", len(got), got)
	}

	liveAppSet := facts.Envelope{
		FactID:       "fact-appset-live",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(2, 0).UTC(),
		IsTombstone:  false,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "argocd",
			"relative_path": "appsets/services.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: services
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/config-repo.git
        files:
          - path: "apps/*/config.yaml"
  template:
    spec:
      source:
        repoURL: https://github.com/acme/{{ .service }}.git
`,
		},
	}

	tombstonedConfigFile := facts.Envelope{
		FactID:       "fact-cfg-tomb",
		ScopeID:      "git-repository-scope:repo-config",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(3, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-config",
			"relative_path": "apps/payments/config.yaml",
			"content":       "service: payments-api\n",
		},
	}

	idx, _, _ := buildEvidenceIndexes([]facts.Envelope{tombstonedConfigFile})
	if len(idx) != 0 {
		t.Fatalf("buildEvidenceIndexes(tombstone) indexed %d repos, want 0: %+v", len(idx), idx)
	}

	got := discoverEvidence(t, []facts.Envelope{liveAppSet, tombstonedConfigFile}, catalog)
	for _, ev := range got {
		if ev.TargetRepoID == "repo-app" {
			t.Fatalf("DiscoverEvidence synthesized edge to repo-app from tombstoned config file: %+v", ev)
		}
	}
}

func TestResolveArgoCDGeneratorConfigReposSkipsTombstones(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-control", Aliases: []string{"repo-control"}},
		{RepoID: "repo-config", Aliases: []string{"repo-config", "config-repo"}},
	}

	tombstonedAppSet := facts.Envelope{
		FactID:       "fact-appset-tomb",
		ScopeID:      "git-repository-scope:repo-control",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(1, 0).UTC(),
		IsTombstone:  true,
		Payload: map[string]any{
			"repo_id":       "repo-control",
			"artifact_type": "argocd",
			"relative_path": "appsets/services.yaml",
			"content": `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: services
spec:
  generators:
    - git:
        repoURL: https://github.com/acme/config-repo.git
        files:
          - path: "apps/*/config.yaml"
`,
		},
	}

	refs := resolveArgoCDGeneratorConfigRepos(t, []facts.Envelope{tombstonedAppSet}, catalog)
	if len(refs) != 0 {
		t.Fatalf("resolveArgoCDGeneratorConfigRepos(t, tombstone) = %+v, want empty", refs)
	}
}

func TestDiscoverEvidenceSkipsTombstonedGCPCloudRelationship(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}
	live := emitterGCPRelationshipEnvelope(t, cloud.GCPCloudRelationshipSchemaVersion, gcpv1.Relationship{
		SourceFullResourceName: "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
		TargetFullResourceName: "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
		RelationshipType:       "run_service_uses_secret",
		SourceAssetType:        strptr("run.googleapis.com/Service"),
		TargetAssetType:        strptr("secretmanager.googleapis.com/Secret"),
		SupportState:           strptr("supported"),
	})
	if got := discoverEvidence(t, []facts.Envelope{live}, catalog); len(got) != 1 || got[0].EvidenceKind != EvidenceKindGCPCloudRelationship {
		t.Fatalf("live gcp_cloud_relationship = %+v, want 1 gcp_cloud_relationship evidence", got)
	}

	tombstoned := live
	tombstoned.IsTombstone = true
	if got := discoverEvidence(t, []facts.Envelope{tombstoned}, catalog); len(got) != 0 {
		t.Fatalf("discoverEvidence(t, tombstoned gcp_cloud_relationship) = %+v, want empty", got)
	}
	if got, _ := discoverEvidenceWithStats(t, []facts.Envelope{tombstoned}, catalog); len(got) != 0 {
		t.Fatalf("discoverEvidenceWithStats(t, tombstoned gcp_cloud_relationship) = %+v, want empty", got)
	}
}

func TestEvidenceFactToCanonicalCarriesConfidenceAndCitation(t *testing.T) {
	t.Parallel()

	fact := EvidenceFact{
		EvidenceKind:     EvidenceKindHelmChart,
		RelationshipType: RelDeploysFrom,
		SourceRepoID:     "repo-platform",
		TargetRepoID:     "repo-service",
		Confidence:       0.8,
		Rationale:        "Helm chart metadata references the target repository",
		Details: map[string]any{
			"path":          "charts/web/Chart.yaml",
			"matched_value": "repo-service",
			"start_line":    float64(4),
			"end_line":      float64(4),
			"content_hash":  "sha256:abc",
			"commit_sha":    "deadbeef",
		},
	}

	ev := fact.Canonical()
	if err := ev.Validate(); err != nil {
		t.Fatalf("Canonical().Validate() error = %v, want nil", err)
	}
	if ev.Kind != string(EvidenceKindHelmChart) {
		t.Fatalf("Kind = %q, want %q", ev.Kind, EvidenceKindHelmChart)
	}
	if ev.Confidence != 0.8 {
		t.Fatalf("Confidence = %v, want 0.8", ev.Confidence)
	}
	if ev.Citation.RepoID != "repo-platform" {
		t.Fatalf("Citation.RepoID = %q, want repo-platform", ev.Citation.RepoID)
	}
	if ev.Citation.RelativePath != "charts/web/Chart.yaml" {
		t.Fatalf("Citation.RelativePath = %q, want charts/web/Chart.yaml", ev.Citation.RelativePath)
	}
	if ev.Citation.StartLine != 4 || ev.Citation.EndLine != 4 {
		t.Fatalf("Citation line range = %d-%d, want 4-4", ev.Citation.StartLine, ev.Citation.EndLine)
	}
	if ev.Citation.ContentHash != "sha256:abc" || ev.Citation.CommitSHA != "deadbeef" {
		t.Fatalf("hash/commit = %q/%q, want sha256:abc/deadbeef", ev.Citation.ContentHash, ev.Citation.CommitSHA)
	}
	if ev.Provenance.Basis != truth.ProvenanceBasisSourceContent {
		t.Fatalf("Provenance.Basis = %q, want source_content", ev.Provenance.Basis)
	}
	if ev.Provenance.Rationale != fact.Rationale {
		t.Fatalf("Provenance.Rationale = %q, want %q", ev.Provenance.Rationale, fact.Rationale)
	}
}

func TestEvidenceFactToCanonicalWithoutPathUsesEntityLocator(t *testing.T) {
	t.Parallel()

	fact := EvidenceFact{
		EvidenceKind:   EvidenceKindGCPCloudRelationship,
		SourceRepoID:   "repo-a",
		TargetRepoID:   "repo-b",
		SourceEntityID: "entity:resource:bucket",
		Confidence:     0.6,
		Rationale:      "GCP cloud relationship",
	}

	ev := fact.Canonical()
	if err := ev.Validate(); err != nil {
		t.Fatalf("Canonical().Validate() error = %v, want nil", err)
	}
	if ev.Citation.EntityID != "entity:resource:bucket" {
		t.Fatalf("Citation.EntityID = %q, want entity:resource:bucket", ev.Citation.EntityID)
	}
}

func TestEvidenceFactCanonicalClampsConfidence(t *testing.T) {
	t.Parallel()

	fact := EvidenceFact{
		EvidenceKind: EvidenceKindTerraformAppRepo,
		SourceRepoID: "repo-a",
		Confidence:   1.7,
		Details:      map[string]any{"path": "main.tf"},
	}
	ev := fact.Canonical()
	if ev.Confidence != 1 {
		t.Fatalf("Confidence = %v, want clamped to 1", ev.Confidence)
	}
	if err := ev.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
}

// TestDiscoverArgoCDDocumentEvidenceCarriesSourceRevision is the #5441
// second-P0 regression guard, found while proving rc-156 against the live
// golden-corpus gate: a plain ArgoCD Application YAML manifest (the shape
// tests/fixtures/ecosystems/helm_argocd_platform/application.yaml and
// deployable-config/application.yaml both use, and the shape
// discoverArgoCDDocumentEvidence -- NOT discoverStructuredArgoCDEvidence --
// actually processes for a bare top-level Application object) declares
// spec.source.targetRevision, and the resulting EvidenceKindArgoCDAppSource
// fact must carry it as Details["source_revision"].
//
// Before this fix, discoverArgoCDDocumentEvidence's matchCatalog call passed
// nil for extraDetails, so the fact's Details never had a "source_revision"
// key at all -- the #5441 P0 fix (evidenceFactSourceRevision reading
// fact.Details["source_revision"] in aggregateCandidate) was correct but had
// no data to read for any evidence produced by this path, which is the
// dominant production path for a bare ArgoCD Application manifest (the
// separate discoverStructuredArgoCDEvidence path requires a parser to have
// already populated parsedFileData["argocd_applications"], which a bare
// top-level Application YAML file does not trigger in this corpus). The live
// golden-corpus gate caught this: rc-156_edge_prop_source_revision failed
// with "2/2 matching edges offending" even after the P0 fix landed, because
// both corpus edges came through this document-level path.
func TestDiscoverArgoCDDocumentEvidenceCarriesSourceRevision(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/payments.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  source:
    repoURL: 'https://github.com/myorg/payments-service.git'
    targetRevision: v1.4.0
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if evidence[0].EvidenceKind != EvidenceKindArgoCDAppSource {
		t.Fatalf("kind = %q, want %q", evidence[0].EvidenceKind, EvidenceKindArgoCDAppSource)
	}
	if got, want := stringValue(evidence[0].Details["source_revision"]), "v1.4.0"; got != want {
		t.Fatalf("Details[source_revision] = %q, want %q; Details=%#v", got, want, evidence[0].Details)
	}
}

// TestDiscoverArgoCDDocumentEvidenceOmitsSourceRevisionWhenAbsent is the
// negative counterpart: an ArgoCD Application with no targetRevision must
// not fabricate a non-empty source_revision.
func TestDiscoverArgoCDDocumentEvidenceOmitsSourceRevisionWhenAbsent(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/payments.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  source:
    repoURL: 'https://github.com/myorg/payments-service.git'
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if got := stringValue(evidence[0].Details["source_revision"]); got != "" {
		t.Fatalf("Details[source_revision] = %q, want empty when targetRevision is absent", got)
	}
}

// TestDiscoverArgoCDDocumentEvidenceCarriesSourceRevisionFromMultiSource
// covers the spec.sources[] (multi-source Application) shape at the
// DiscoverEvidence layer only. Two things NOT to re-derive here (#5441
// review round 10 -- two prior review passes missed this and re-raised the
// gap; read this before concluding per-source isolation is untested):
//
//	(a) This fixture's second source (config-repo) is INTENTIONALLY not
//	    catalog-matched, so only one edge is ever produced. It cannot prove
//	    revisions stay isolated between sources -- it only proves one
//	    matched source's own revision reaches Details.
//	(b) Per-source isolation (revisions do not leak between sources) is
//	    proven end to end -- DiscoverEvidence -> Resolve ->
//	    buildResolvedEdgeIntentRows, two catalog-matched sources with
//	    different revisions -- by
//	    TestBuildResolvedEdgeIntentRowsPerSourceRevisionForMultiSourceApplication
//	    in go/internal/reducer/workload/cross/repo/intent_row_argocd_multisource_test.go.
//	    Falsified there: hoisting the revision computation out of the
//	    per-source loop makes that test fail with the exact leak Codex
//	    reported; reverting restores a clean diff. That is the real guard.
func TestDiscoverArgoCDDocumentEvidenceCarriesSourceRevisionFromMultiSource(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-gitops",
			Payload: map[string]any{
				"artifact_type": "argocd",
				"relative_path": "apps/payments.yaml",
				"content": `apiVersion: argoproj.io/v1alpha1
kind: Application
spec:
  sources:
    - repoURL: 'https://github.com/myorg/payments-service.git'
      targetRevision: release-2.0
    - repoURL: 'https://github.com/myorg/config-repo.git'
      ref: values
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}
	if got, want := stringValue(evidence[0].Details["source_revision"]), "release-2.0"; got != want {
		t.Fatalf("Details[source_revision] = %q, want %q", got, want)
	}
}

// These tests are the issue #12696 regression suite. Issue #12640 removed the
// raw `key: value` scalar scan for Helm values files; two more raw scans
// remained in evidence.go and produced the same bogus DEPLOYS_FROM edges to
// short-named repositories (`s3`, `install`, `report`, `provisioning`):
//
//   - discoverKustomizeEvidence ran the scalar scan over the WHOLE
//     kustomization.yaml after already walking the parsed document, so inline
//     IAM policy patches (`Action: s3:GetObject`) and annotation scalars
//     (`job: install`) became KUSTOMIZE_RESOURCE_REFERENCE evidence.
//   - discoverHelmEvidence ran it over the whole Chart.yaml, so free-text
//     fields (description, keywords, maintainers, appVersion) became
//     HELM_CHART_REFERENCE evidence.
//
// Evidence must come only from the fields that name a deployment source.

// shortNamedCatalog is a catalog whose first four repositories are literally
// named after words that appear as generic scalars in real manifests, plus the
// real deployment targets the positive assertions expect.
func shortNamedCatalog() []CatalogEntry {
	return []CatalogEntry{
		{RepoID: "repo-s3", Aliases: []string{"s3"}},
		{RepoID: "repo-install", Aliases: []string{"install"}},
		{RepoID: "repo-report", Aliases: []string{"report"}},
		{RepoID: "repo-provisioning", Aliases: []string{"provisioning"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-billing", Aliases: []string{"billing-service"}},
		{RepoID: "repo-orders", Aliases: []string{"orders-service"}},
		{RepoID: "repo-checkout", Aliases: []string{"checkout-service"}},
		{RepoID: "repo-inventory", Aliases: []string{"inventory-service"}},
		{RepoID: "repo-shipping", Aliases: []string{"shipping-service"}},
	}
}

var bogusShortRepos = map[string]bool{
	"repo-s3": true, "repo-install": true, "repo-report": true, "repo-provisioning": true,
}

// evidencePairs renders evidence as sorted "KIND->target" strings so a test
// can assert the exact emitted set.
func evidencePairs(evidence []EvidenceFact) []string {
	seen := map[string]struct{}{}
	for _, item := range evidence {
		seen[string(item.EvidenceKind)+"->"+item.TargetRepoID] = struct{}{}
	}
	pairs := make([]string, 0, len(seen))
	for pair := range seen {
		pairs = append(pairs, pair)
	}
	sort.Strings(pairs)
	return pairs
}

func requireNoBogusShortRepoEvidence(t *testing.T, evidence []EvidenceFact) {
	t.Helper()
	for _, item := range evidence {
		if bogusShortRepos[item.TargetRepoID] {
			t.Errorf("generic scalar produced bogus %s evidence to %s (matched %v): %+v",
				item.EvidenceKind, item.TargetRepoID, item.Details["matched_value"], item)
		}
	}
}

func requirePairs(t *testing.T, evidence []EvidenceFact, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := evidencePairs(evidence)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("evidence pairs = %v, want %v", got, want)
	}
}

const kustomizeInlinePolicyFixture = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../payments-service/base
helmCharts:
  - name: billing-chart
    repo: https://charts.example.test/billing-service
images:
  - name: web-frontend
    newName: registry.example.test/orders-service
commonAnnotations:
  job: install
  stage: report
  mode: provisioning
patches:
  - target:
      kind: ServiceAccount
    patch: |-
      Effect: Allow
      Action: s3:GetObject
      Resource: "arn:aws:s3:::my-bucket"
`

var kustomizeInlinePolicyWant = []string{
	"KUSTOMIZE_HELM_CHART_REFERENCE->repo-billing",
	"KUSTOMIZE_IMAGE_REFERENCE->repo-orders",
	"KUSTOMIZE_RESOURCE_REFERENCE->repo-payments",
}

// TestKustomizeInlinePolicyScalarsEmitNoEvidence proves inline patch and
// annotation scalars in a kustomization.yaml no longer reach the catalog,
// while resources, helmCharts, and images still do. The raw leg is the
// content fact; the structured leg is content plus the real parser's
// parsed_file_data, which is what the ingestion pipeline emits.
func TestKustomizeInlinePolicyScalarsEmitNoEvidence(t *testing.T) {
	t.Parallel()

	t.Run("raw content only", func(t *testing.T) {
		t.Parallel()
		evidence := discoverEvidence(t, []facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{
				"relative_path": "overlays/prod/kustomization.yaml",
				"content":       kustomizeInlinePolicyFixture,
			},
		}}, shortNamedCatalog())
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, kustomizeInlinePolicyWant...)
	})

	t.Run("content plus real parsed_file_data", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", kustomizeInlinePolicyFixture)
		evidence := discoverEvidence(t, []facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{
				"relative_path":    "overlays/prod/kustomization.yaml",
				"content":          kustomizeInlinePolicyFixture,
				"parsed_file_data": parsed,
			},
		}}, shortNamedCatalog())
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, kustomizeInlinePolicyWant...)
	})
}

// TestKustomizeLocalManifestFilenamesDoNotMatchCatalog proves a same-repo
// manifest filename in resources (`s3.yaml`, `./install.yaml`,
// `overlays/report.yaml`, `s3/provisioning.yaml`, and internal `..` folds such
// as `overlays/../s3.yaml`) cannot name another
// repository. The catalog matcher strips a trailing `.yaml`, so before the
// guard `s3.yaml` tokenized to the repo alias `s3`.
//
// The guard must not over-reach: a `..` path that escapes the repo (leading or
// mid-path, after cleaning) and a remote ref whose first segment is a host
// still reach the matcher. A local DIRECTORY base (`./base`, no manifest
// suffix) no longer does: issue #12708 drops explicit `./` and `/` same-repo
// refs before scoped matching, so repo-base is absent below.
func TestKustomizeLocalManifestFilenamesDoNotMatchCatalog(t *testing.T) {
	t.Parallel()

	const source = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - s3.yaml
  - ./install.yaml
  - overlays/report.yaml
  - s3/provisioning.yaml
  - overlays/../s3.yaml
  - ./overlays/../install.yaml
  - ../payments-service/deployment.yaml
  - overlays/../../orders-service/deployment.yaml
  - github.com/acme/billing-service/deploy.yaml
  - ./base
`
	catalog := append(shortNamedCatalog(), CatalogEntry{RepoID: "repo-base", Aliases: []string{"base"}})
	want := []string{
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-billing",
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-orders",
		"KUSTOMIZE_RESOURCE_REFERENCE->repo-payments",
	}

	t.Run("raw content only", func(t *testing.T) {
		t.Parallel()
		evidence := discoverEvidence(t, []facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "content": source},
		}}, catalog)
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, want...)
	})

	t.Run("structured parsed_file_data only", func(t *testing.T) {
		t.Parallel()
		parsed := parseFixtureForTest(t, "kustomization.yaml", source)
		evidence := discoverEvidence(t, []facts.Envelope{{
			ScopeID: "repo-overlay",
			Payload: map[string]any{"relative_path": "kustomization.yaml", "parsed_file_data": parsed},
		}}, catalog)
		requireNoBogusShortRepoEvidence(t, evidence)
		requirePairs(t, evidence, want...)
	})
}

// TestKustomizeThirdPartyImagePathsDoNotMatchShortNames pins that third-party
// registry paths (`bitnami/kubectl`, `kyverno/policy-reporter`) stay whole
// tokens. `policy-reporter` is one hyphenated token, so it cannot match a
// repository named `report`; only an exact `policy-reporter` repo would.
func TestKustomizeThirdPartyImagePathsDoNotMatchShortNames(t *testing.T) {
	t.Parallel()

	const source = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
images:
  - name: bitnami/kubectl
    newName: registry.example.test/bitnami/kubectl
  - name: ghcr.io/kyverno/policy-reporter
    newName: registry.example.test/kyverno/policy-reporter
`
	evidence := discoverEvidence(t, []facts.Envelope{{
		ScopeID: "repo-overlay",
		Payload: map[string]any{"relative_path": "kustomization.yaml", "content": source},
	}}, shortNamedCatalog())
	if len(evidence) != 0 {
		t.Fatalf("third-party image paths produced evidence: %v", evidencePairs(evidence))
	}
}

const chartFreeTextFixture = `apiVersion: v2
name: checkout-service
description: "Install s3 report provisioning chart"
type: application
version: 1.0.0
appVersion: "install"
keywords:
  - s3
  - install
  - report
maintainers:
  - name: provisioning
    email: team@example.test
annotations:
  category: report
home: https://github.com/acme/billing-service
sources:
  - https://github.com/acme/orders-service
dependencies:
  - name: inventory-service
    version: 1.0.0
    repository: file://../inventory-service
  - name: base
    version: 1.0.0
    repository: "https://github.com/acme/shipping-service"
`

// TestChartYAMLFreeTextEmitsNoEvidence proves Chart.yaml free-text fields no
// longer reach the catalog, while URL-shaped home and sources plus
// dependency names and repositories still emit HELM_CHART_REFERENCE evidence.
// The chart's own name (issue #12708) emits nothing: the fixture chart is
// named checkout-service, so repo-checkout is deliberately absent below.
func TestChartYAMLFreeTextEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	evidence := discoverEvidence(t, []facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type": "helm",
			"relative_path": "charts/app/Chart.yaml",
			"content":       chartFreeTextFixture,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
	requirePairs(t, evidence,
		"HELM_CHART_REFERENCE->repo-billing",
		"HELM_CHART_REFERENCE->repo-orders",
		"HELM_CHART_REFERENCE->repo-inventory",
		"HELM_CHART_REFERENCE->repo-shipping",
	)
	for _, item := range evidence {
		if item.RelationshipType != RelDeploysFrom {
			t.Errorf("RelationshipType = %q, want %q", item.RelationshipType, RelDeploysFrom)
		}
	}
}

// TestChartYAMLFreeTextWithRealParsedDataEmitsNoEvidence is the combined
// structured + content leg: content plus the real eshu-parser v0.4.0
// helm_charts bucket (dependencies/dependency_repositories only) must emit
// zero bogus short-repo targets while preserving all four true positives
// (home, sources, dependency name, dependency repository) with zero duplicates.
func TestChartYAMLFreeTextWithRealParsedDataEmitsNoEvidence(t *testing.T) {
	t.Parallel()

	parsed := parseFixtureForTest(t, "Chart.yaml", chartFreeTextFixture)
	evidence := discoverEvidence(t, []facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type":    "helm",
			"relative_path":    "charts/app/Chart.yaml",
			"content":          chartFreeTextFixture,
			"parsed_file_data": parsed,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
	requirePairs(t, evidence,
		"HELM_CHART_REFERENCE->repo-billing",
		"HELM_CHART_REFERENCE->repo-orders",
		"HELM_CHART_REFERENCE->repo-inventory",
		"HELM_CHART_REFERENCE->repo-shipping",
	)
	if deduped := DedupeEvidenceFacts(evidence); len(deduped) != len(evidence) {
		t.Fatalf("duplicate evidence emitted: len=%d deduped=%d (%+v)", len(evidence), len(deduped), evidence)
	}
}

// TestChartYAMLStructuredLegOnlyPreservesTruePositives isolates the
// parsed_file_data-only structured leg (no raw content fallback) so a recall
// regression in discoverStructuredHelmEvidence cannot be masked by the raw
// leg, while still proving free-text fields emit zero bogus short-repo edges.
func TestChartYAMLStructuredLegOnlyPreservesTruePositives(t *testing.T) {
	t.Parallel()

	parsed := parseFixtureForTest(t, "Chart.yaml", chartFreeTextFixture)
	evidence := discoverEvidence(t, []facts.Envelope{{
		ScopeID: "repo-deploy",
		Payload: map[string]any{
			"artifact_type":    "helm",
			"relative_path":    "charts/app/Chart.yaml",
			"parsed_file_data": parsed,
		},
	}}, shortNamedCatalog())

	requireNoBogusShortRepoEvidence(t, evidence)
	requirePairs(t, evidence,
		"HELM_CHART_REFERENCE->repo-billing",
		"HELM_CHART_REFERENCE->repo-orders",
		"HELM_CHART_REFERENCE->repo-inventory",
		"HELM_CHART_REFERENCE->repo-shipping",
	)
}

func TestDiscoverDockerComposeEvidencePromotesBuildContextAndImageReferences(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "docker_compose",
				"relative_path": "docker-compose.yaml",
				"content": `services:
  payments:
    build:
      context: ../payments-service
    depends_on:
      - checkout-service
  checkout:
    image: ghcr.io/myorg/checkout-service:latest
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
		{RepoID: "repo-checkout", Aliases: []string{"checkout-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 3 {
		t.Fatalf("len = %d, want 3", len(evidence))
	}

	got := make(map[EvidenceKind]EvidenceFact, len(evidence))
	for _, fact := range evidence {
		got[fact.EvidenceKind] = fact
	}

	buildContext, ok := got[EvidenceKindDockerComposeBuildContext]
	if !ok {
		t.Fatal("missing docker compose build-context evidence")
	}
	if got, want := buildContext.TargetRepoID, "repo-payments"; got != want {
		t.Fatalf("build context target = %q, want %q", got, want)
	}
	if got, want := buildContext.Details["build_context"], "../payments-service"; got != want {
		t.Fatalf("build context details = %#v, want %#v", got, want)
	}
	if got, want := buildContext.RelationshipType, RelDeploysFrom; got != want {
		t.Fatalf("build context relationship = %q, want %q", got, want)
	}

	imageRef, ok := got[EvidenceKindDockerComposeImage]
	if !ok {
		t.Fatal("missing docker compose image evidence")
	}
	if got, want := imageRef.TargetRepoID, "repo-checkout"; got != want {
		t.Fatalf("image ref target = %q, want %q", got, want)
	}
	if got, want := imageRef.Details["image_ref"], "ghcr.io/myorg/checkout-service:latest"; got != want {
		t.Fatalf("image ref details = %#v, want %#v", got, want)
	}
	if got, want := imageRef.RelationshipType, RelDeploysFrom; got != want {
		t.Fatalf("image ref relationship = %q, want %q", got, want)
	}

	dependsOn, ok := got[EvidenceKindDockerComposeDependsOn]
	if !ok {
		t.Fatal("missing docker compose depends_on evidence")
	}
	if got, want := dependsOn.TargetRepoID, "repo-checkout"; got != want {
		t.Fatalf("depends_on target = %q, want %q", got, want)
	}
	if got, want := dependsOn.RelationshipType, RelDependsOn; got != want {
		t.Fatalf("depends_on relationship = %q, want %q", got, want)
	}
	if got, want := dependsOn.Details["depends_on_service"], "checkout-service"; got != want {
		t.Fatalf("depends_on details = %#v, want %#v", got, want)
	}
}

func TestDiscoverDockerComposeEvidenceSupportsBuildShorthandContext(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-deploy",
			Payload: map[string]any{
				"artifact_type": "docker_compose",
				"relative_path": "docker-compose.yaml",
				"content": `services:
  api:
    build: ../payments-service
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1", len(evidence))
	}

	buildContext := evidence[0]
	if got, want := buildContext.EvidenceKind, EvidenceKindDockerComposeBuildContext; got != want {
		t.Fatalf("kind = %q, want %q", got, want)
	}
	if got, want := buildContext.TargetRepoID, "repo-payments"; got != want {
		t.Fatalf("target = %q, want %q", got, want)
	}
	if got, want := buildContext.Details["build_context"], "../payments-service"; got != want {
		t.Fatalf("details = %#v, want %#v", got, want)
	}
}

// emitterGCPRelationshipEnvelope builds a gcp_cloud_relationship envelope whose
// payload is produced by the SAME contracts-module encoder the collector emitter
// calls (factschema.EncodeGCPCloudRelationship in
// gcpcloud.NewCloudRelationshipEnvelope), so the test feeds the real emitter
// payload shape — the flat identity keys PLUS the collector's merged control-plane
// Attributes (collector_instance_id, parent_scope_kind, project ids,
// redaction_policy_version) — rather than a hand-built fixture. schemaVersion lets
// a caller pin the envelope's schema version to exercise the typed decode seam's
// major dispatch.
func emitterGCPRelationshipEnvelope(t *testing.T, schemaVersion string, rel gcpv1.Relationship) facts.Envelope {
	t.Helper()
	payload, err := factschema.EncodeGCPCloudRelationship(rel)
	if err != nil {
		t.Fatalf("EncodeGCPCloudRelationship: %v", err)
	}
	return facts.Envelope{
		FactKind:      cloud.GCPCloudRelationshipFactKind,
		SchemaVersion: schemaVersion,
		ScopeID:       "gcp:project:demo:relationship:global",
		StableFactKey: "gcp-rel-emitter-1",
		Payload:       payload,
	}
}

func strptr(s string) *string { return &s }

// TestDiscoverGCPCloudRelationshipEvidenceFromRealEmitterEnvelope feeds the real
// collector-emitted payload shape (built through factschema.EncodeGCPCloudRelationship,
// carrying the merged control-plane Attributes the collector adds) and asserts the
// typed decode seam still extracts the correct source/target evidence and details.
// It proves the W2d conversion reads through DecodeGCPCloudRelationship against the
// genuine wire shape, not just the slim hand-built fixture the older tests used.
func TestDiscoverGCPCloudRelationshipEvidenceFromRealEmitterEnvelope(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		emitterGCPRelationshipEnvelope(t, cloud.GCPCloudRelationshipSchemaVersion, gcpv1.Relationship{
			SourceFullResourceName: "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
			TargetFullResourceName: "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
			RelationshipType:       "run_service_uses_secret",
			SourceAssetType:        strptr("run.googleapis.com/Service"),
			TargetAssetType:        strptr("secretmanager.googleapis.com/Secret"),
			SupportState:           strptr("supported"),
			Attributes: map[string]any{
				"collector_instance_id":    "collector-1",
				"parent_scope_kind":        "project",
				"source_project_id":        "demo",
				"target_project_id":        "demo",
				"redaction_policy_version": "1.0.0",
			},
		}),
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1: %#v", len(evidence), evidence)
	}
	got := evidence[0]
	if got.EvidenceKind != EvidenceKindGCPCloudRelationship {
		t.Fatalf("kind = %q, want %q", got.EvidenceKind, EvidenceKindGCPCloudRelationship)
	}
	if got.SourceRepoID != "repo-orders" || got.TargetRepoID != "repo-payments" {
		t.Fatalf("source/target = %q/%q, want repo-orders/repo-payments", got.SourceRepoID, got.TargetRepoID)
	}
	if got.Details["gcp_relationship_type"] != "run_service_uses_secret" {
		t.Fatalf("gcp_relationship_type = %#v", got.Details["gcp_relationship_type"])
	}
	if got.Details["source_asset_type"] != "run.googleapis.com/Service" {
		t.Fatalf("source_asset_type = %#v, want run.googleapis.com/Service", got.Details["source_asset_type"])
	}
	if got.Details["target_asset_type"] != "secretmanager.googleapis.com/Secret" {
		t.Fatalf("target_asset_type = %#v, want secretmanager.googleapis.com/Secret", got.Details["target_asset_type"])
	}
}

// TestDiscoverGCPCloudRelationshipEvidenceRejectsUnsupportedSchemaMajor is the
// failing-first differentiator that proves the typed decode seam is exercised: a
// well-formed emitter payload carrying an unsupported schema major ("2.0.0")
// produces NO evidence, because DecodeGCPCloudRelationship rejects the major
// through decodeLatestMajor rather than best-effort reading the payload keys. A
// raw payloadString read ignores schema_version entirely and would emit evidence,
// so this test fails against the pre-conversion raw reads and passes only once the
// reads route through the contracts seam. The corpus carries only 1.0.0 gcp
// relationship facts, so this rejection changes no golden truth; it only stops a
// future unrecognized-major payload from being decoded as speculative evidence.
func TestDiscoverGCPCloudRelationshipEvidenceRejectsUnsupportedSchemaMajor(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		emitterGCPRelationshipEnvelope(t, "2.0.0", gcpv1.Relationship{
			SourceFullResourceName: "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
			TargetFullResourceName: "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
			RelationshipType:       "run_service_uses_secret",
			SupportState:           strptr("supported"),
		}),
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	if evidence := discoverEvidence(t, envelopes, catalog); len(evidence) != 0 {
		t.Fatalf("len = %d, want 0 for unsupported schema major: %#v", len(evidence), evidence)
	}
}

func TestDiscoverGCPCloudRelationshipEvidenceFromCatalogAnchoredResourceReference(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind:      cloud.GCPCloudRelationshipFactKind,
			ScopeID:       "gcp:project:demo:relationship:global",
			StableFactKey: "gcp-rel-1",
			SourceRef: facts.Ref{
				SourceURI:      "gcp://projects/demo/relationships/run_service_uses_secret",
				SourceRecordID: "run-service|secret",
			},
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
				"source_asset_type":         "run.googleapis.com/Service",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"target_asset_type":         "secretmanager.googleapis.com/Secret",
				"support_state":             "supported",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)

	if len(evidence) != 1 {
		t.Fatalf("len = %d, want 1: %#v", len(evidence), evidence)
	}
	got := evidence[0]
	if got.EvidenceKind != EvidenceKindGCPCloudRelationship {
		t.Fatalf("kind = %q, want %q", got.EvidenceKind, EvidenceKindGCPCloudRelationship)
	}
	if got.RelationshipType != RelDependsOn {
		t.Fatalf("relationship = %q, want %q", got.RelationshipType, RelDependsOn)
	}
	if got.SourceRepoID != "repo-orders" {
		t.Fatalf("source = %q, want repo-orders", got.SourceRepoID)
	}
	if got.TargetRepoID != "repo-payments" {
		t.Fatalf("target = %q, want repo-payments", got.TargetRepoID)
	}
	if got.Confidence < DefaultConfidenceThreshold {
		t.Fatalf("confidence = %f, want at least %f", got.Confidence, DefaultConfidenceThreshold)
	}
	if got.Details["extractor"] != "gcp-cloud-relationship" {
		t.Fatalf("extractor = %#v, want gcp-cloud-relationship", got.Details["extractor"])
	}
	if got.Details["gcp_relationship_type"] != "run_service_uses_secret" {
		t.Fatalf("gcp_relationship_type = %#v", got.Details["gcp_relationship_type"])
	}

	_, resolved := Resolve(DedupeEvidenceFacts(evidence), nil, DefaultConfidenceThreshold)
	if len(resolved) != 1 {
		t.Fatalf("resolved len = %d, want 1: %#v", len(resolved), resolved)
	}
}

func TestDiscoverGCPEvidenceRequiresSourceAndTargetCatalogMatches(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			ScopeID:  "gcp:project:demo:relationship:global",
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/unmatched-runtime",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "supported",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len = %d, want 0 for one-sided GCP catalog match: %#v", len(evidence), evidence)
	}
}

func TestDiscoverGCPCloudRelationshipSkipsAmbiguousOrSelfMatches(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			ScopeID:  "gcp:project:demo:relationship:global",
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/shared-api",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "supported",
			},
		},
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			ScopeID:  "gcp:project:demo:relationship:global",
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/payments-service",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "supported",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-shared-a", Aliases: []string{"shared-api"}},
		{RepoID: "repo-shared-b", Aliases: []string{"shared-api"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len = %d, want 0 for ambiguous or self GCP matches: %#v", len(evidence), evidence)
	}
}

func TestDiscoverGCPNonResolverFactsDoNotEmitRelationshipEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactKind: cloud.GCPIAMPolicyObservationFactKind,
			ScopeID:  "gcp:project:demo:iam:global",
			Payload: map[string]any{
				"repo_id":            "repo-infra",
				"role":               "roles/secretmanager.secretAccessor",
				"member_fingerprint": "payments-service",
			},
		},
		{
			FactKind: cloud.GCPDNSRecordFactKind,
			ScopeID:  "gcp:project:demo:dns:global",
			Payload: map[string]any{
				"repo_id":                 "repo-infra",
				"record_name_fingerprint": "payments-service",
				"target_fingerprints":     []any{"payments-service"},
			},
		},
		{
			FactKind: cloud.GCPImageReferenceFactKind,
			ScopeID:  "gcp:project:demo:image:global",
			Payload: map[string]any{
				"repo_id":               "repo-infra",
				"image_reference":       "us-docker.pkg.dev/demo/prod/payments-service@sha256:0123456789abcdef",
				"tag_digest_confidence": "digest",
			},
		},
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			ScopeID:  "gcp:project:demo:relationship:global",
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
				"relationship_type":         "premium_only",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "unsupported",
			},
		},
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			ScopeID:  "gcp:project:demo:relationship:global",
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len = %d, want 0 for non-resolver GCP facts: %#v", len(evidence), evidence)
	}
}

// TestHasSupportedGCPRelationshipFact pins the cheap O(envelopes) guard that lets
// ResolveGCPRelationshipRepoLinks skip the O(catalog) matcher build. The guard
// was dropped by the #3568 squash-merge while its only caller survived, breaking
// the build; this direct, in-package test fails to compile if it is dropped
// again, so a future squash cannot silently remove it.
func TestHasSupportedGCPRelationshipFact(t *testing.T) {
	t.Parallel()

	supported := func() facts.Envelope {
		return facts.Envelope{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "supported",
			},
		}
	}

	tombstone := supported()
	tombstone.IsTombstone = true

	unsupported := supported()
	unsupported.Payload["support_state"] = "unsupported"

	missingSupport := supported()
	delete(missingSupport.Payload, "support_state")

	missingSource := supported()
	missingSource.Payload["source_full_resource_name"] = "   "

	missingTarget := supported()
	missingTarget.Payload["target_full_resource_name"] = ""

	missingType := supported()
	delete(missingType.Payload, "relationship_type")

	wrongKind := supported()
	wrongKind.FactKind = cloud.GCPIAMPolicyObservationFactKind

	cases := []struct {
		name      string
		envelopes []facts.Envelope
		want      bool
	}{
		{name: "empty", envelopes: nil, want: false},
		{name: "supported", envelopes: []facts.Envelope{supported()}, want: true},
		{name: "tombstone skipped", envelopes: []facts.Envelope{tombstone}, want: false},
		{name: "unsupported skipped", envelopes: []facts.Envelope{unsupported}, want: false},
		{name: "missing support state skipped", envelopes: []facts.Envelope{missingSupport}, want: false},
		{name: "blank source skipped", envelopes: []facts.Envelope{missingSource}, want: false},
		{name: "blank target skipped", envelopes: []facts.Envelope{missingTarget}, want: false},
		{name: "missing relationship type skipped", envelopes: []facts.Envelope{missingType}, want: false},
		{name: "non relationship kind skipped", envelopes: []facts.Envelope{wrongKind}, want: false},
		{
			name:      "supported after skipped facts",
			envelopes: []facts.Envelope{tombstone, unsupported, supported()},
			want:      true,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := hasSupportedGCPRelationshipFact(tc.envelopes); got != tc.want {
				t.Fatalf("hasSupportedGCPRelationshipFact = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestResolveGCPRelationshipRepoLinksSourceThenTarget pins the source-match-then-
// target-match repo resolution that ResolveGCPRelationshipRepoLinks emits once the
// guard admits a supported fact. It guards both the positive link and the guard's
// short-circuit: a non-GCP envelope set must resolve to no links and never build
// a catalog match.
func TestResolveGCPRelationshipRepoLinksSourceThenTarget(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"order-gateway"}},
		{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
	}
	supported := []facts.Envelope{
		{
			FactKind: cloud.GCPCloudRelationshipFactKind,
			Payload: map[string]any{
				"source_full_resource_name": "//run.googleapis.com/projects/demo/locations/us-central1/services/order-gateway",
				"relationship_type":         "run_service_uses_secret",
				"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
				"support_state":             "supported",
			},
		},
	}

	links := ResolveGCPRelationshipRepoLinks(supported, catalog)
	if len(links) != 1 {
		t.Fatalf("links = %d, want 1: %#v", len(links), links)
	}
	if links[0].SourceRepoID != "repo-orders" {
		t.Fatalf("source repo = %q, want repo-orders", links[0].SourceRepoID)
	}
	if links[0].TargetRepoID != "repo-payments" {
		t.Fatalf("target repo = %q, want repo-payments", links[0].TargetRepoID)
	}

	noGCP := []facts.Envelope{
		{
			FactKind: cloud.GCPIAMPolicyObservationFactKind,
			Payload:  map[string]any{"repo_id": "repo-infra"},
		},
	}
	if links := ResolveGCPRelationshipRepoLinks(noGCP, catalog); len(links) != 0 {
		t.Fatalf("links = %d, want 0 when no supported GCP fact present: %#v", len(links), links)
	}
}
