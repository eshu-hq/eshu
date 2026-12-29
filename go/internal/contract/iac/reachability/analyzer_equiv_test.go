// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"reflect"
	"sort"
	"testing"
)

// buildEquivalenceCorpus builds a multi-family corpus covering static used,
// unused, ambiguous (${...} and {{...}), multi-match dynamic files, case-folded
// kustomization/compose filenames, unreached Ansible playbooks, and non-matching
// noise across all 5 IaC families.
func buildEquivalenceCorpus() map[string][]File {
	return map[string][]File{
		"repo-tf": {
			{RepoID: "repo-tf", RelativePath: "modules/vpc/main.tf", Content: `resource "aws_vpc" "main" {}`},
			{RepoID: "repo-tf", RelativePath: "modules/unused-rds/main.tf", Content: `resource "aws_db_instance" "x" {}`},
			{RepoID: "repo-tf", RelativePath: "modules/dyn-tf/main.tf", Content: `resource "aws_s3_bucket" "x" {}`},
			{RepoID: "repo-tf", RelativePath: "modules/dyn-tf-jinja/main.tf", Content: `resource "aws_s3_bucket" "y" {}`},
			{RepoID: "repo-tf", RelativePath: "stacks/prod/main.tf", Content: `
module "vpc" {
  source = "../../modules/vpc"
}
module "dyn1" {
  source = "../../modules/${var.target_a}"
}
module "dyn2" {
  source = "../../modules/{{ target_b }}"
}
variable "target_a" { default = "dyn-tf" }
variable "target_b" { default = "dyn-tf-jinja" }
`},
			{RepoID: "repo-tf", RelativePath: "stacks/noise/main.tf", Content: "# source without equals\nresource \"null_resource\" \"noop\" {}\n"},
		},
		"repo-helm": {
			{RepoID: "repo-helm", RelativePath: "charts/payments/Chart.yaml", Content: "name: payments\n"},
			{RepoID: "repo-helm", RelativePath: "charts/orphan-chart/Chart.yaml", Content: "name: orphan-chart\n"},
			{RepoID: "repo-helm", RelativePath: "charts/dyn-helm-brace/Chart.yaml", Content: "name: dyn-helm-brace\n"},
			{RepoID: "repo-helm", RelativePath: "charts/dyn-helm-dollar/Chart.yaml", Content: "name: dyn-helm-dollar\n"},
			{RepoID: "repo-helm", RelativePath: "deploy/apps.yaml", Content: "path: charts/payments\nref1: \"charts/{{svc}}\"\nref2: 'charts/${SVC}'\nvalues:\n  - dyn-helm-brace\n  - dyn-helm-dollar\n"},
		},
		"repo-ansible": {
			{RepoID: "repo-ansible", RelativePath: ".github/workflows/ops.yml", Content: "run: ansible-playbook ../repo-ansible/playbooks/deploy.yml\nrun2: ansible-playbook playbooks/dyn.yml\n"},
			{RepoID: "repo-ansible", RelativePath: "playbooks/deploy.yml", Content: "roles:\n  - web_tier\n"},
			{RepoID: "repo-ansible", RelativePath: "playbooks/dyn.yml", Content: "roles:\n  - \"{{ target_role }}\"\nvars:\n  target_role: dyn_role\n"},
			{RepoID: "repo-ansible", RelativePath: "playbooks/unreached.yml", Content: "roles:\n  - unreached_role\n"},
			{RepoID: "repo-ansible", RelativePath: "roles/web_tier/tasks/main.yml", Content: "- debug: msg=web\n"},
			{RepoID: "repo-ansible", RelativePath: "roles/unreached_role/tasks/main.yml", Content: "- debug: msg=unreached\n"},
			{RepoID: "repo-ansible", RelativePath: "roles/dyn_role/tasks/main.yml", Content: "- debug: msg=dyn\n"},
		},
		"repo-kustomize": {
			{RepoID: "repo-kustomize", RelativePath: "overlays/stage/Kustomization.YAML", Content: "resources:\n  - ../../base/core\n  - ../../bases/shared\n"},
			{RepoID: "repo-kustomize", RelativePath: "base/core/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repo-kustomize", RelativePath: "bases/shared/kustomization.yml", Content: "resources:\n  - cm.yaml\n"},
			{RepoID: "repo-kustomize", RelativePath: "base/orphan-kust/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repo-kustomize", RelativePath: "base/dyn-kust/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repo-kustomize", RelativePath: "argocd/stage.yaml", Content: "path: overlays/stage\npath: \"base/${ENV_BASE}\"\nenv: dyn-kust\n"},
		},
		"repo-compose": {
			{RepoID: "repo-compose", RelativePath: "Docker-Compose.YML", Content: "services:\n  frontend:\n    image: fe\n  jobs:\n    image: jobs\n  dead-svc:\n    image: dead\n  dyn-svc:\n    image: dyn\n"},
			{RepoID: "repo-compose", RelativePath: "ci/Jenkinsfile", Content: "sh 'docker compose up -d frontend'\nsh 'docker-compose run --rm jobs'\nsh 'docker compose start ${TARGET_SVC}'\n// TARGET_SVC=dyn-svc\n"},
		},
	}
}

func normalizeRowEvidence(rows []Row) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		cp := r
		if len(cp.Evidence) > 0 {
			cp.Evidence = append([]string(nil), cp.Evidence...)
			sort.Strings(cp.Evidence)
		}
		if len(cp.Limitations) > 0 {
			cp.Limitations = append([]string(nil), cp.Limitations...)
			sort.Strings(cp.Limitations)
		}
		out[i] = cp
	}
	return out
}

// TestAnalyzeEquivalenceAcrossAllFiveFamilies pins exact classification,
// confidence, evidence, limitations, and family-filter behavior across all
// 5 IaC families (including ${...} and {{...}} dynamic references).
func TestAnalyzeEquivalenceAcrossAllFiveFamilies(t *testing.T) {
	t.Parallel()

	corpus := buildEquivalenceCorpus()

	wantAll := []Row{
		{
			ID: "ansible:repo-ansible:roles/dyn_role", Family: "ansible", RepoID: "repo-ansible",
			ArtifactPath: "roles/dyn_role", ArtifactName: "dyn_role",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{".github/workflows/ops.yml: ansible-playbook playbooks/dyn.yml", "playbooks/dyn.yml: dynamic role reference"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "ansible:repo-ansible:roles/unreached_role", Family: "ansible", RepoID: "repo-ansible",
			ArtifactPath: "roles/unreached_role", ArtifactName: "unreached_role",
			Reachability: ReachabilityUnused, Finding: FindingCandidateDead, Confidence: 0.75,
			Evidence: []string{"roles/unreached_role/tasks/main.yml: role task entrypoint exists"},
		},
		{
			ID: "ansible:repo-ansible:roles/web_tier", Family: "ansible", RepoID: "repo-ansible",
			ArtifactPath: "roles/web_tier", ArtifactName: "web_tier",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{".github/workflows/ops.yml: ansible-playbook ../repo-ansible/playbooks/deploy.yml", "playbooks/deploy.yml: role reference"},
		},
		{
			ID: "compose:repo-compose:services/dead-svc", Family: "compose", RepoID: "repo-compose",
			ArtifactPath: "services/dead-svc", ArtifactName: "dead-svc",
			Reachability: ReachabilityUnused, Finding: FindingCandidateDead, Confidence: 0.75,
			Evidence: []string{"Docker-Compose.YML: compose service exists"},
		},
		{
			ID: "compose:repo-compose:services/dyn-svc", Family: "compose", RepoID: "repo-compose",
			ArtifactPath: "services/dyn-svc", ArtifactName: "dyn-svc",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"ci/Jenkinsfile: compose service reference sh 'docker compose start ${TARGET_SVC}'"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "compose:repo-compose:services/frontend", Family: "compose", RepoID: "repo-compose",
			ArtifactPath: "services/frontend", ArtifactName: "frontend",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"ci/Jenkinsfile: compose service reference sh 'docker compose up -d frontend'"},
		},
		{
			ID: "compose:repo-compose:services/jobs", Family: "compose", RepoID: "repo-compose",
			ArtifactPath: "services/jobs", ArtifactName: "jobs",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"ci/Jenkinsfile: compose service reference sh 'docker-compose run --rm jobs'"},
		},
		{
			ID: "helm:repo-helm:charts/dyn-helm-brace", Family: "helm", RepoID: "repo-helm",
			ArtifactPath: "charts/dyn-helm-brace", ArtifactName: "dyn-helm-brace",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"deploy/apps.yaml: helm chart reference charts/${SVC}", "deploy/apps.yaml: helm chart reference charts/{{svc}}"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "helm:repo-helm:charts/dyn-helm-dollar", Family: "helm", RepoID: "repo-helm",
			ArtifactPath: "charts/dyn-helm-dollar", ArtifactName: "dyn-helm-dollar",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"deploy/apps.yaml: helm chart reference charts/${SVC}", "deploy/apps.yaml: helm chart reference charts/{{svc}}"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "helm:repo-helm:charts/orphan-chart", Family: "helm", RepoID: "repo-helm",
			ArtifactPath: "charts/orphan-chart", ArtifactName: "orphan-chart",
			Reachability: ReachabilityUnused, Finding: FindingCandidateDead, Confidence: 0.75,
			Evidence: []string{"charts/orphan-chart/Chart.yaml: chart metadata exists"},
		},
		{
			ID: "helm:repo-helm:charts/payments", Family: "helm", RepoID: "repo-helm",
			ArtifactPath: "charts/payments", ArtifactName: "payments",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"deploy/apps.yaml: helm chart reference charts/payments"},
		},
		{
			ID: "kustomize:repo-kustomize:base/core", Family: "kustomize", RepoID: "repo-kustomize",
			ArtifactPath: "base/core", ArtifactName: "core",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"overlays/stage/Kustomization.YAML: kustomize path reference ../../base/core"},
		},
		{
			ID: "kustomize:repo-kustomize:base/dyn-kust", Family: "kustomize", RepoID: "repo-kustomize",
			ArtifactPath: "base/dyn-kust", ArtifactName: "dyn-kust",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"argocd/stage.yaml: kustomize path reference base/${ENV_BASE}"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "kustomize:repo-kustomize:base/orphan-kust", Family: "kustomize", RepoID: "repo-kustomize",
			ArtifactPath: "base/orphan-kust", ArtifactName: "orphan-kust",
			Reachability: ReachabilityUnused, Finding: FindingCandidateDead, Confidence: 0.75,
			Evidence: []string{"base/orphan-kust/kustomization.yaml: kustomization entrypoint exists"},
		},
		{
			ID: "kustomize:repo-kustomize:bases/shared", Family: "kustomize", RepoID: "repo-kustomize",
			ArtifactPath: "bases/shared", ArtifactName: "shared",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"overlays/stage/Kustomization.YAML: kustomize path reference ../../bases/shared"},
		},
		{
			ID: "kustomize:repo-kustomize:overlays/stage", Family: "kustomize", RepoID: "repo-kustomize",
			ArtifactPath: "overlays/stage", ArtifactName: "stage",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"argocd/stage.yaml: kustomize path reference overlays/stage"},
		},
		{
			ID: "terraform:repo-tf:modules/dyn-tf", Family: "terraform", RepoID: "repo-tf",
			ArtifactPath: "modules/dyn-tf", ArtifactName: "dyn-tf",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"stacks/prod/main.tf: terraform source ../../modules/${var.target_a}", "stacks/prod/main.tf: terraform source ../../modules/{{ target_b }}"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "terraform:repo-tf:modules/dyn-tf-jinja", Family: "terraform", RepoID: "repo-tf",
			ArtifactPath: "modules/dyn-tf-jinja", ArtifactName: "dyn-tf-jinja",
			Reachability: ReachabilityAmbiguous, Finding: FindingAmbiguousDynamic, Confidence: 0.40,
			Evidence:    []string{"stacks/prod/main.tf: terraform source ../../modules/${var.target_a}", "stacks/prod/main.tf: terraform source ../../modules/{{ target_b }}"},
			Limitations: []string{"dynamic reference requires renderer or runtime evidence before cleanup"},
		},
		{
			ID: "terraform:repo-tf:modules/unused-rds", Family: "terraform", RepoID: "repo-tf",
			ArtifactPath: "modules/unused-rds", ArtifactName: "unused-rds",
			Reachability: ReachabilityUnused, Finding: FindingCandidateDead, Confidence: 0.75,
			Evidence: []string{"modules/unused-rds/main.tf: module directory exists"},
		},
		{
			ID: "terraform:repo-tf:modules/vpc", Family: "terraform", RepoID: "repo-tf",
			ArtifactPath: "modules/vpc", ArtifactName: "vpc",
			Reachability: ReachabilityUsed, Finding: FindingInUse, Confidence: 0.99,
			Evidence: []string{"stacks/prod/main.tf: terraform source ../../modules/vpc"},
		},
	}

	rawAll, err := AnalyzeContext(context.Background(), corpus, Options{IncludeAmbiguous: true})
	if err != nil {
		t.Fatalf("AnalyzeContext(IncludeAmbiguous=true) returned error: %v", err)
	}
	gotAll := normalizeRowEvidence(rawAll)
	if !reflect.DeepEqual(gotAll, normalizeRowEvidence(wantAll)) {
		t.Fatalf("all families (IncludeAmbiguous=true) mismatch:\ngot:  %#v\nwant: %#v", gotAll, wantAll)
	}

	// Verify IncludeAmbiguous=false omits ambiguous rows without reclassifying them as unused.
	var wantNoAmbig []Row
	for _, r := range wantAll {
		if r.Reachability != ReachabilityAmbiguous {
			wantNoAmbig = append(wantNoAmbig, r)
		}
	}
	rawNoAmbig, err := AnalyzeContext(context.Background(), corpus, Options{IncludeAmbiguous: false})
	if err != nil {
		t.Fatalf("AnalyzeContext(IncludeAmbiguous=false) returned error: %v", err)
	}
	gotNoAmbig := normalizeRowEvidence(rawNoAmbig)
	if !reflect.DeepEqual(gotNoAmbig, normalizeRowEvidence(wantNoAmbig)) {
		t.Fatalf("all families (IncludeAmbiguous=false) mismatch:\ngot:  %#v\nwant: %#v", gotNoAmbig, wantNoAmbig)
	}

	// Verify per-family filtering matches the exact subset of wantAll for each family.
	for _, family := range []string{"terraform", "helm", "ansible", "kustomize", "compose"} {
		t.Run("family="+family, func(t *testing.T) {
			t.Parallel()
			var wantFam []Row
			for _, r := range wantAll {
				if r.Family == family {
					wantFam = append(wantFam, r)
				}
			}
			rawFam, err := AnalyzeContext(context.Background(), corpus, Options{
				Families:         map[string]bool{family: true},
				IncludeAmbiguous: true,
			})
			if err != nil {
				t.Fatalf("AnalyzeContext(family=%q) returned error: %v", family, err)
			}
			gotFam := normalizeRowEvidence(rawFam)
			if !reflect.DeepEqual(gotFam, normalizeRowEvidence(wantFam)) {
				t.Fatalf("family %q mismatch:\ngot:  %#v\nwant: %#v", family, gotFam, wantFam)
			}
		})
	}
}
