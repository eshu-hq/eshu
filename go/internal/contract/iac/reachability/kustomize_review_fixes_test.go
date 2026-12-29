// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"reflect"
	"testing"
)

// TestKustomizeLegacyRefsIgnoreK8sAndActionsPaths pins P1-1: K8s Ingress and
// probe path lines and GitHub Actions path expressions must never mark
// unrelated Kustomize overlays used or ambiguous.
func TestKustomizeLegacyRefsIgnoreK8sAndActionsPaths(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repo-config": {
			{RepoID: "repo-config", RelativePath: "api/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "repo-config", RelativePath: "health/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "repo-config", RelativePath: "app/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
		},
		"repo-noise": {
			{RepoID: "repo-noise", RelativePath: "k8s/ingress.yaml", Content: "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: web\nspec:\n  rules:\n    - http:\n        paths:\n          - path: /api\n            pathType: Prefix\n"},
			{RepoID: "repo-noise", RelativePath: "k8s/deployment.yaml", Content: "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          livenessProbe:\n            httpGet:\n              path: /health\n              port: 8080\n"},
			{RepoID: "repo-noise", RelativePath: ".github/workflows/ci.yaml", Content: "name: app\non: [push]\njobs:\n  build:\n    steps:\n      - uses: actions/upload-artifact@v4\n        with:\n          name: app\n          path: ${{ inputs.dir }}\n"},
		},
	}
	opts := Options{Families: map[string]bool{"kustomize": true}, IncludeAmbiguous: true}

	rows, err := AnalyzeContext(context.Background(), filesByRepo, opts)
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %#v, want 3 kustomize artifacts", rows)
	}
	for _, r := range rows {
		if r.Reachability != ReachabilityUnused || r.Finding != FindingCandidateDead {
			t.Fatalf("artifact %s = %q/%q, want unused/candidate_dead_iac", r.ID, r.Reachability, r.Finding)
		}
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

// TestKustomizeAppSetEmptyExpansionDynamicVsStatic pins P1-2: a dynamic
// generator (clusters) with a literal path marks the overlay used, while a
// static git.directories generator that expands to nothing deploys nothing.
func TestKustomizeAppSetEmptyExpansionDynamicVsStatic(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repository:r_control": {
			{RepoID: "repository:r_control", RelativePath: "appsets/clusters-literal.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata:\n  name: clusters-literal\nspec:\n  generators:\n    - clusters: {}\n  template:\n    spec:\n      source:\n        repoURL: https://github.com/org/addons.git\n        path: addons/cert-manager\n"},
			{RepoID: "repository:r_control", RelativePath: "appsets/git-dirs-all-excluded.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata:\n  name: git-dirs-all-excluded\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/org/addons.git\n        directories:\n          - path: envs/*\n          - path: envs/prod\n            exclude: true\n          - path: envs/stage\n            exclude: true\n  template:\n    spec:\n      source:\n        repoURL: https://github.com/org/addons.git\n        path: '{{path}}'\n"},
		},
		"repository:r_addons": {
			{RepoID: "repository:r_addons", RelativePath: "addons/cert-manager/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "envs/prod/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "envs/stage/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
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
		"addons/cert-manager": ReachabilityUsed,
		"envs/prod":           ReachabilityUnused,
		"envs/stage":          ReachabilityUnused,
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

// TestParseCrossRepoKustomizeRefRejectsLocalDoubleSlash pins P2-2.
func TestParseCrossRepoKustomizeRefRejectsLocalDoubleSlash(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"../base//common", "./overlays//prod", "/local/base//common", "org/shared//bases/common"} {
		if _, _, ok := parseCrossRepoKustomizeRef(raw); ok {
			t.Fatalf("parseCrossRepoKustomizeRef(%q) ok = true, want false (local path)", raw)
		}
	}
	for _, raw := range []string{
		"github.com/org/shared//bases/common?ref=v1",
		"https://github.com/org/repo//overlays/prod",
		"git::https://github.com/org/repo//base/common",
		"git@github.com:org/repo//base/common",
	} {
		if _, _, ok := parseCrossRepoKustomizeRef(raw); !ok {
			t.Fatalf("parseCrossRepoKustomizeRef(%q) ok = false, want true (cross-repo)", raw)
		}
	}
}

// TestNeedsRepoMetadataCrossRepoKustomize pins P2-3.
func TestNeedsRepoMetadataCrossRepoKustomize(t *testing.T) {
	t.Parallel()

	if !NeedsRepoMetadata(map[string][]File{
		"k": {{RepoID: "k", RelativePath: "overlays/a/kustomization.yaml", Content: "resources:\n  - github.com/org/shared//bases/common?ref=v1\n"}},
	}) {
		t.Fatal("NeedsRepoMetadata(cross-repo kustomization ref) = false, want true")
	}
	if NeedsRepoMetadata(map[string][]File{
		"k": {{RepoID: "k", RelativePath: "overlays/a/kustomization.yaml", Content: "resources:\n  - ../../base/common\n  - ../base//common\n"}},
	}) {
		t.Fatal("NeedsRepoMetadata(local-only kustomization) = true, want false")
	}
}

// TestKustomizeAppSetGitFilesExclude pins P2-4.
func TestKustomizeAppSetGitFilesExclude(t *testing.T) {
	t.Parallel()

	filesByRepo := map[string][]File{
		"repository:r_control": {
			{RepoID: "repository:r_control", RelativePath: "appsets/git-files.yaml", Content: "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata:\n  name: git-files\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/org/addons.git\n        files:\n          - path: config/*/app.yaml\n          - path: config/secret/app.yaml\n            exclude: true\n  template:\n    spec:\n      source:\n        repoURL: https://github.com/org/addons.git\n        path: 'services/{{service}}'\n"},
		},
		"repository:r_addons": {
			{RepoID: "repository:r_addons", RelativePath: "config/payments/app.yaml", Content: "service: payments\n"},
			{RepoID: "repository:r_addons", RelativePath: "config/secret/app.yaml", Content: "service: secret-svc\n"},
			{RepoID: "repository:r_addons", RelativePath: "services/payments/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "repository:r_addons", RelativePath: "services/secret-svc/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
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
		"services/payments":   ReachabilityUsed,
		"services/secret-svc": ReachabilityUnused,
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

// TestGitFilesExpansionSortsByRelativePath pins P2-1 determinism.
func TestGitFilesExpansionSortsByRelativePath(t *testing.T) {
	t.Parallel()

	collector := newKustomizeCollector()
	collector.yamlFileParams["repo"] = []yamlConfigFileParams{
		{relativePath: "config/b/app.yaml", params: map[string]string{"service": "b"}},
		{relativePath: "config/a/app.yaml", params: map[string]string{"service": "a"}},
	}
	gens := parseArgoGenerators([]any{
		map[string]any{"git": map[string]any{
			"repoURL": "",
			"files":   []any{map[string]any{"path": "config/*/app.yaml"}},
		}},
	})
	if len(gens) != 1 {
		t.Fatalf("generators = %#v, want 1 git_files generator", gens)
	}
	out, dyn := evalArgoGenerator(gens[0], "repo", []string{"repo"}, collector, nil)
	if dyn {
		t.Fatal("git_files expansion dynamic = true, want false")
	}
	if len(out) != 2 || out[0]["path"] != "config/a" || out[1]["path"] != "config/b" {
		t.Fatalf("git_files expansion = %#v, want sorted config/a then config/b", out)
	}
}

// TestDynamicAppSetTemplatedRepoURLWithLiteralPathMarksAmbiguous pins P2-A:
// scmProvider/pullRequest ApplicationSets with templated repoURL and literal
// path classify matching overlays as ambiguous rather than candidate_dead_iac.
func TestDynamicAppSetTemplatedRepoURLWithLiteralPathMarksAmbiguous(t *testing.T) {
	t.Parallel()

	files := map[string][]File{
		"control-repo": {
			{
				RepoID:       "control-repo",
				RelativePath: "argocd/scm-appset.yaml",
				Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: org-services
spec:
  generators:
    - scmProvider:
        github:
          organization: example
  template:
    spec:
      source:
        repoURL: "{{url}}"
        path: overlays/prod
`,
			},
		},
		"service-repo": {
			{RepoID: "service-repo", RelativePath: "overlays/prod/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "service-repo", RelativePath: "overlays/orphan/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
		},
	}

	opts := Options{Families: map[string]bool{"kustomize": true}, IncludeAmbiguous: true}
	rows, err := AnalyzeContext(context.Background(), files, opts)
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}
	byID := map[string]Row{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if got := byID["kustomize:service-repo:overlays/prod"].Reachability; got != ReachabilityAmbiguous {
		t.Fatalf("overlays/prod reachability = %q, want ambiguous", got)
	}
	if got := byID["kustomize:service-repo:overlays/orphan"].Reachability; got != ReachabilityUnused {
		t.Fatalf("overlays/orphan reachability = %q, want unused", got)
	}
	for _, rev := range []bool{false, true} {
		streamRows, err := runStreamAnalyzer(context.Background(), files, opts, rev)
		if err != nil {
			t.Fatalf("runStreamAnalyzer(reverse=%v) error = %v", rev, err)
		}
		if !reflect.DeepEqual(streamRows, rows) {
			t.Fatalf("stream(reverse=%v) mismatch:\ngot:  %#v\nwant: %#v", rev, streamRows, rows)
		}
	}
}

// TestMatrixAndMergeEmptyStaticChildDeploysNothing pins P2-B: an empty static
// matrix child or empty static merge base yields (nil, false) regardless of
// dynamic sibling order.
func TestMatrixAndMergeEmptyStaticChildDeploysNothing(t *testing.T) {
	t.Parallel()

	collector := newKustomizeCollector()
	collector.repoDirs["repo"] = map[string]struct{}{"apps/a": {}}

	emptyGit := map[string]any{"git": map[string]any{
		"repoURL":     "",
		"directories": []any{map[string]any{"path": "apps/*"}, map[string]any{"path": "apps/*", "exclude": true}},
	}}
	clusters := map[string]any{"clusters": map[string]any{}}

	for name, gens := range map[string][]any{
		"matrix_dynamic_then_empty_static": {map[string]any{"matrix": map[string]any{"generators": []any{clusters, emptyGit}}}},
		"matrix_empty_static_then_dynamic": {map[string]any{"matrix": map[string]any{"generators": []any{emptyGit, clusters}}}},
		"merge_empty_static_base_dynamic":  {map[string]any{"merge": map[string]any{"mergeKeys": []any{"name"}, "generators": []any{emptyGit, clusters}}}},
	} {
		parsed := parseArgoGenerators(gens)
		if len(parsed) != 1 {
			t.Fatalf("%s: parsed = %#v, want 1", name, parsed)
		}
		out, dyn := evalArgoGenerator(parsed[0], "repo", []string{"repo"}, collector, nil)
		if len(out) != 0 || dyn {
			t.Fatalf("%s: evalArgoGenerator() = (%#v, %v), want (nil, false)", name, out, dyn)
		}
	}
}
