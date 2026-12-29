// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"reflect"
	"testing"
)

func TestKustomizePathKeyedIdentityAndRepoScoping(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repository:r_control": {
			{
				RepoID:       "repository:r_control",
				RelativePath: "argocd/apps.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: app-a-prod
spec:
  source:
    repoURL: https://github.com/org/apps.git
    path: apps/a/overlays/prod
---
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: unmatched-remote
spec:
  source:
    repoURL: https://github.com/other/nonexistent.git
    path: apps/b/overlays/prod
`,
			},
			{
				RepoID:       "repository:r_control",
				RelativePath: "argocd/multi.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: multi-source
spec:
  sources:
    - repoURL: https://github.com/org/values.git
      ref: values
    - repoURL: git@github.com:org/apps.git
      path: clusters/eks-prod/addons/ingress
`,
			},
		},
		"repository:r_apps": {
			{RepoID: "repository:r_apps", RelativePath: "apps/a/overlays/prod/kustomization.yaml", Content: "bases:\n  - ../../base\n"},
			{RepoID: "repository:r_apps", RelativePath: "apps/a/base/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "repository:r_apps", RelativePath: "apps/b/overlays/prod/kustomization.yaml", Content: "resources:\n  - ../../base\n"},
			{RepoID: "repository:r_apps", RelativePath: "apps/b/base/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "repository:r_apps", RelativePath: "clusters/eks-prod/addons/ingress/kustomization.yaml", Content: "components:\n  - ../shared-component\n"},
			{RepoID: "repository:r_apps", RelativePath: "clusters/eks-prod/addons/shared-component/kustomization.yaml", Content: "resources:\n  - cm.yaml\n"},
			{RepoID: "repository:r_apps", RelativePath: "flux/sync.yaml", Content: "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\nmetadata:\n  name: flux-app\nspec:\n  path: ./deploy/flux-only\n"},
			{RepoID: "repository:r_apps", RelativePath: "deploy/flux-only/kustomization.yaml", Content: "resources:\n  - svc.yaml\n"},
		},
	}

	opts := Options{
		Families:         map[string]bool{"kustomize": true},
		IncludeAmbiguous: true,
		Repos: map[string]RepoMetadata{
			"repository:r_control": {Name: "control", RepoSlug: "org/control", RemoteURL: "https://github.com/org/control.git"},
			"repository:r_apps":    {Name: "apps", RepoSlug: "org/apps", RemoteURL: "https://github.com/org/apps.git"},
		},
	}

	rows, err := AnalyzeContext(context.Background(), filesByRepo, opts)
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}

	got := map[string]Reachability{}
	for _, r := range rows {
		got[r.ID] = r.Reachability
	}
	want := map[string]Reachability{
		"kustomize:repository:r_apps:apps/a/base":                               ReachabilityUsed,
		"kustomize:repository:r_apps:apps/a/overlays/prod":                      ReachabilityUsed,
		"kustomize:repository:r_apps:apps/b/base":                               ReachabilityUnused,
		"kustomize:repository:r_apps:apps/b/overlays/prod":                      ReachabilityUnused,
		"kustomize:repository:r_apps:clusters/eks-prod/addons/ingress":          ReachabilityUsed,
		"kustomize:repository:r_apps:clusters/eks-prod/addons/shared-component": ReachabilityUsed,
		"kustomize:repository:r_apps:deploy/flux-only":                          ReachabilityUsed,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reachability = %#v, want %#v", got, want)
	}

	// Verify StreamAnalyzer matches in both forward and reverse order.
	for _, rev := range []bool{false, true} {
		streamRows, err := runStreamAnalyzer(context.Background(), filesByRepo, opts, rev)
		if err != nil {
			t.Fatalf("runStreamAnalyzer(reverse=%v) error = %v", rev, err)
		}
		if !reflect.DeepEqual(normalizeRowEvidence(streamRows), normalizeRowEvidence(rows)) {
			t.Fatalf("stream(reverse=%v) mismatch:\ngot:  %#v\nwant: %#v", rev, streamRows, rows)
		}
	}
}

func TestKustomizeApplicationSetGeneratorsAndDynamicWildcards(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repository:r_control": {
			{
				RepoID:       "repository:r_control",
				RelativePath: "appsets/git-dirs.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: git-dirs
spec:
  generators:
    - git:
        repoURL: https://github.com/org/addons.git
        directories:
          - path: envs/*
          - path: envs/deprecated
            exclude: true
  template:
    spec:
      source:
        repoURL: https://github.com/org/addons.git
        path: '{{path}}'
`,
			},
			{
				RepoID:       "repository:r_control",
				RelativePath: "appsets/list-and-matrix.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: matrix-apps
spec:
  generators:
    - matrix:
        generators:
          - list:
              elements:
                - region: us-east
          - git:
              repoURL: https://github.com/org/addons.git
              files:
                - path: config/*/app.yaml
  template:
    spec:
      source:
        repoURL: https://github.com/org/addons.git
        path: 'services/{{region}}/{{service}}'
`,
			},
			{
				RepoID:       "repository:r_control",
				RelativePath: "appsets/merge.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: merge-apps
spec:
  generators:
    - merge:
        mergeKeys:
          - env
        generators:
          - list:
              elements:
                - env: stage
                  tier: base
          - list:
              elements:
                - env: stage
                  tier: canary
  template:
    spec:
      source:
        repoURL: https://github.com/org/addons.git
        path: 'merged/{{env}}/{{tier}}'
`,
			},
			{
				RepoID:       "repository:r_control",
				RelativePath: "appsets/clusters-dynamic.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: dynamic-clusters
spec:
  generators:
    - clusters: {}
  template:
    spec:
      source:
        repoURL: https://github.com/org/addons.git
        path: 'clusters/{{name}}/addons/ingress'
`,
			},
		},
		"repository:r_addons": {
			{RepoID: "repository:r_addons", RelativePath: "envs/prod/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "envs/deprecated/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "config/payments/app.yaml", Content: "service: payments\n"},
			{RepoID: "repository:r_addons", RelativePath: "services/us-east/payments/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "merged/stage/canary/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "merged/stage/base/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "clusters/east-1/addons/ingress/kustomization.yaml", Content: "resources:\n  - ../ingress-base\n"},
			{RepoID: "repository:r_addons", RelativePath: "clusters/east-1/addons/ingress-base/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "clusters/east-1/addons/unused-addon/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
		},
	}

	opts := Options{
		Families:         map[string]bool{"kustomize": true},
		IncludeAmbiguous: true,
		Repos: map[string]RepoMetadata{
			"repository:r_control": {Name: "control", RepoSlug: "org/control", RemoteURL: "https://github.com/org/control.git"},
			"repository:r_addons":  {Name: "addons", RepoSlug: "org/addons", RemoteURL: "https://github.com/org/addons.git"},
		},
	}

	rows, err := AnalyzeContext(context.Background(), filesByRepo, opts)
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}

	got := map[string]Reachability{}
	for _, r := range rows {
		got[r.ArtifactPath] = r.Reachability
	}
	want := map[string]Reachability{
		"envs/prod":                           ReachabilityUsed,
		"envs/deprecated":                     ReachabilityUnused,
		"services/us-east/payments":           ReachabilityUsed,
		"merged/stage/canary":                 ReachabilityUsed,
		"merged/stage/base":                   ReachabilityUnused,
		"clusters/east-1/addons/ingress":      ReachabilityAmbiguous,
		"clusters/east-1/addons/ingress-base": ReachabilityAmbiguous,
		"clusters/east-1/addons/unused-addon": ReachabilityUnused,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reachability = %#v, want %#v", got, want)
	}

	for _, rev := range []bool{false, true} {
		streamRows, err := runStreamAnalyzer(context.Background(), filesByRepo, opts, rev)
		if err != nil {
			t.Fatalf("runStreamAnalyzer(reverse=%v) error = %v", rev, err)
		}
		if !reflect.DeepEqual(normalizeRowEvidence(streamRows), normalizeRowEvidence(rows)) {
			t.Fatalf("stream(reverse=%v) mismatch:\ngot:  %#v\nwant: %#v", rev, streamRows, rows)
		}
	}
}

func TestKustomizeCycleSafeBFSAndCrossRepoRefs(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repo-app": {
			{RepoID: "repo-app", RelativePath: "argo/app.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: app\nspec:\n  source:\n    repoURL: https://github.com/org/repo-app.git\n    path: overlays/a\n"},
			{RepoID: "repo-app", RelativePath: "overlays/a/kustomization.yaml", Content: "resources:\n  - ../b\n  - github.com/org/shared//bases/common?ref=v1\n"},
			{RepoID: "repo-app", RelativePath: "overlays/b/kustomization.yaml", Content: "resources:\n  - ../a\n"},
		},
		"repo-shared": {
			{RepoID: "repo-shared", RelativePath: "bases/common/kustomization.yaml", Content: "resources:\n  - cm.yaml\n"},
		},
	}

	opts := Options{
		Families:         map[string]bool{"kustomize": true},
		IncludeAmbiguous: true,
		Repos: map[string]RepoMetadata{
			"repo-app":    {Name: "repo-app", RepoSlug: "org/repo-app", RemoteURL: "https://github.com/org/repo-app.git"},
			"repo-shared": {Name: "shared", RepoSlug: "org/shared", RemoteURL: "https://github.com/org/shared.git"},
		},
	}

	rows, err := AnalyzeContext(context.Background(), filesByRepo, opts)
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}
	for _, r := range rows {
		if r.Reachability != ReachabilityUsed {
			t.Fatalf("artifact %s reachability = %q, want used", r.ID, r.Reachability)
		}
	}
}

func TestNeedsRepoMetadata(t *testing.T) {
	t.Parallel()

	if NeedsRepoMetadata(map[string][]File{
		"tf": {{RepoID: "tf", RelativePath: "main.tf", Content: `resource "aws_s3_bucket" "x" {}`}},
	}) {
		t.Fatal("NeedsRepoMetadata(terraform-only) = true, want false")
	}

	if NeedsRepoMetadata(map[string][]File{
		"yaml": {{RepoID: "yaml", RelativePath: "deploy.yaml", Content: "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"}},
	}) {
		t.Fatal("NeedsRepoMetadata(non-ArgoCD yaml) = true, want false")
	}

	if !NeedsRepoMetadata(map[string][]File{
		"argo": {{RepoID: "argo", RelativePath: "app.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: Application\nspec:\n  source:\n    repoURL: https://github.com/org/app.git\n    path: overlays/prod\n"}},
	}) {
		t.Fatal("NeedsRepoMetadata(ArgoCD Application with repoURL) = false, want true")
	}

	if !NeedsRepoMetadata(map[string][]File{
		"argo": {{RepoID: "argo", RelativePath: "appset.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/org/cfg.git\n"}},
	}) {
		t.Fatal("NeedsRepoMetadata(ArgoCD ApplicationSet with generator repoURL) = false, want true")
	}
}
