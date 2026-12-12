// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package environment

import "testing"

func TestFromPathReadsDeclaredEnvironmentDirectory(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{"overlay names an account-scoped environment", "argocd/eshu/overlays/platform-qa/app-values.yaml", "platform-qa"},
		{"overlay kustomization", "argocd/addons/overlays/retail-prod/kustomization.yaml", "retail-prod"},
		{"overlay at the repository root", "overlays/platform-prod/deployment.yaml", "platform-prod"},
		{"overlay retail-dev", "overlays/retail-dev/deployment.yaml", "retail-dev"},
		{"overlay retail-qa", "overlays/retail-qa/deployment.yaml", "retail-qa"},
		{"environments directory", "environments/retail-qa/main.tf", "retail-qa"},
		{"environments directory with a nested stack", "environments/platform-prod/eks/terragrunt.hcl", "platform-prod"},
		{"envs directory", "envs/dev/main.tf", "dev"},
		{"bare environment names stay as written", "overlays/qa/service.yaml", "qa"},
		{"mixed case is normalized", "overlays/Platform-QA/service.yaml", "platform-qa"},
		{"production alias is canonicalized", "overlays/production/service.yaml", "prod"},
		{"staging alias is canonicalized", "environments/Staging/main.tf", "stage"},
		{"development alias is canonicalized", "envs/development/main.tf", "dev"},
		{"same environment declared twice", "environments/prod/k8s/overlays/prod/deployment.yaml", "prod"},
		{"alias and canonical form agree", "environments/production/k8s/overlays/prod/deployment.yaml", "prod"},
		{"marker keyword is not an environment", "environments/overlays/prod/deployment.yaml", "prod"},
		{"directory path with a trailing slash", "overlays/platform-qa/", "platform-qa"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FromPath(tt.path); got != tt.want {
				t.Fatalf("FromPath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestFromPathKeepsAccountScopedEnvironmentsDistinct(t *testing.T) {
	platformQA := FromPath("overlays/platform-qa/deployment.yaml")
	retailQA := FromPath("overlays/retail-qa/deployment.yaml")
	if platformQA == retailQA || platformQA == "qa" || retailQA == "qa" {
		t.Fatalf("FromPath collapsed account-scoped names: platform-qa -> %q, retail-qa -> %q", platformQA, retailQA)
	}
}

func TestFromPathDeclaresNothingWithoutAnEnvironmentDirectory(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{"empty path", ""},
		{"kustomize base", "base/deployment.yaml"},
		{"helm chart template", "charts/app/templates/deployment.yaml"},
		{"terraform module", "modules/vpc/main.tf"},
		{"template directory", "templates/service.yaml"},
		{"environment-looking directory without a marker", "deploy/prod/deployment.yaml"},
		{"file directly inside the marker", "environments/values.yaml"},
		{"file named like a marker child", "overlays/kustomization.yaml"},
		{"marker as the last segment", "argocd/overlays"},
		{"markers back to back", "environments/environments/values.yaml"},
		{"dot segment", "overlays/../deployment.yaml"},
		{"blank segment", "overlays//deployment.yaml"},
		{"marker as a substring of a directory name", "my-overlays/prod/deployment.yaml"},
		{"singular env directory is not a marker", "env/lib/site.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FromPath(tt.path); got != "" {
				t.Fatalf("FromPath(%q) = %q, want no environment", tt.path, got)
			}
		})
	}
}

func TestFromPathDeclaresNothingWhenDirectoriesDisagree(t *testing.T) {
	for _, path := range []string{
		"environments/prod/k8s/overlays/us-east-1/deployment.yaml",
		"overlays/us-east-1/environments/prod/deployment.yaml",
		"envs/qa/overlays/canary/deployment.yaml",
	} {
		if got := FromPath(path); got != "" {
			t.Fatalf("FromPath(%q) = %q, want no environment for conflicting directories", path, got)
		}
	}
}
