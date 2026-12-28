// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestArgoCDEdgePartsApplicationAndApplicationSet(t *testing.T) {
	t.Parallel()

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-10",
		RepoPath:        "/repos/gitops",
		FirstGeneration: false,
		Repository: &canonical.RepositoryRow{
			RepoID:    "repository:r_gitops",
			Path:      "/repos/gitops",
			RemoteURL: "https://github.com/acme/gitops.git",
		},
		Entities: []canonical.EntityRow{
			{
				EntityID: "app-2",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/gitops/apps/multi.yaml",
				Metadata: map[string]any{
					"source_repos": "https://github.com/acme/values.git,git@github.com:acme/gitops.git",
					"source_paths": ",envs/prod",
				},
			},
			{
				EntityID: "app-1",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/gitops/apps/remote.yaml",
				Metadata: map[string]any{
					"source_repo": "https://github.com/acme/addons.git",
					"source_path": "./charts/ingress",
				},
			},
			{
				EntityID: "app-root",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/gitops/apps/root.yaml",
				Metadata: map[string]any{
					"source_path": ".",
				},
			},
			{
				EntityID: "app-skip",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/gitops/apps/skip.yaml",
				Metadata: map[string]any{
					"source_repos": []string{"https://github.com/acme/{{repo}}.git", "https://github.com/acme/addons.git"},
					"source_paths": []string{"clusters/{{name}}/app", "../escape"},
				},
			},
			{
				EntityID: "appset-1",
				Label:    "ArgoCDApplicationSet",
				FilePath: "/repos/gitops/appsets/cluster.yaml",
				Metadata: map[string]any{
					"generator_source_repos": "https://github.com/acme/config.git",
					"generator_source_paths": "clusters/*",
					"template_source_repos":  "https://github.com/acme/addons.git",
					"template_source_paths":  "overlays/prod",
					"source_repos":           "https://github.com/acme/legacy-should-not-fire.git",
					"source_paths":           "legacy/path",
				},
			},
			{
				EntityID: "appset-legacy",
				Label:    "ArgoCDApplicationSet",
				FilePath: "/repos/gitops/appsets/legacy.yaml",
				Metadata: map[string]any{
					"source_repos": "https://github.com/acme/legacy.git",
					"source_paths": "deploy/base",
				},
			},
		},
	}

	parts := ArgoCDEdgeParts(mat)
	if len(parts) == 0 {
		t.Fatal("ArgoCDEdgeParts() returned no parts")
	}

	// Retract statements must precede upserts, be Drain-marked, and cover ALL
	// Application and ApplicationSet UIDs sorted deterministically.
	var retractCount int
	seenUpsert := false
	for _, p := range parts {
		if p.IsRetract {
			if seenUpsert {
				t.Fatalf("retract part appeared after upsert: %s", p.Cypher)
			}
			if !p.Drain {
				t.Fatalf("retract part missing Drain=true: %s", p.Cypher)
			}
			retractCount++
		} else {
			seenUpsert = true
			if strings.Contains(p.Cypher, "MERGE (") && !strings.Contains(p.Cypher, "MERGE (a)-[r:") {
				t.Fatalf("unexpected non-relationship MERGE in Cypher: %s", p.Cypher)
			}
			if strings.Contains(p.Cypher, "normalized_remote_url") && !strings.Contains(p.Cypher, "WHERE size(candidates) = 1") {
				t.Fatalf("repository lookup missing size(candidates) = 1 uniqueness guard: %s", p.Cypher)
			}
		}
	}
	if retractCount != 3 {
		t.Fatalf("retractCount = %d, want 3 (app DEPLOYS_FROM, appset DISCOVERS_CONFIG_IN, appset DEPLOYS_FROM)", retractCount)
	}

	wantAppUIDs := []string{"app-1", "app-2", "app-root", "app-skip"}
	if got := parts[0].Parameters["source_uids"].([]string); !slices.Equal(got, wantAppUIDs) {
		t.Fatalf("app retract source_uids = %v, want %v", got, wantAppUIDs)
	}
	wantAppSetUIDs := []string{"appset-1", "appset-legacy"}
	if got := parts[1].Parameters["source_uids"].([]string); !slices.Equal(got, wantAppSetUIDs) {
		t.Fatalf("appset retract source_uids = %v, want %v", got, wantAppSetUIDs)
	}

	// Application -> Repository edges: app-1 -> addons, app-2 -> gitops & values, app-skip -> addons (templated repo skipped).
	appRepoRows := mergeRows(t, parts, "(a:ArgoCDApplication {uid: row.source_uid})\nMATCH (candidate:Repository")
	if len(appRepoRows) != 4 {
		t.Fatalf("app -> Repository rows = %d, want 4: %#v", len(appRepoRows), appRepoRows)
	}

	// Same-repo KustomizeOverlay rows: app-2 -> /repos/gitops/envs/prod/kustomization.{yaml,yml}, app-root -> /repos/gitops/kustomization.{yaml,yml}.
	sameRepoKust := mergeRows(t, parts, "(a:ArgoCDApplication {uid: row.source_uid})\nMATCH (f:File {path: row.target_file_path})\nMATCH (f)-[:CONTAINS]->(t:KustomizeOverlay)")
	var gotSameRepoPaths []string
	for _, r := range sameRepoKust {
		gotSameRepoPaths = append(gotSameRepoPaths, r["source_uid"].(string)+":"+r["target_file_path"].(string))
	}
	wantSameRepoPaths := []string{
		"app-2:/repos/gitops/envs/prod/kustomization.yaml",
		"app-2:/repos/gitops/envs/prod/kustomization.yml",
		"app-root:/repos/gitops/kustomization.yaml",
		"app-root:/repos/gitops/kustomization.yml",
	}
	if !slices.Equal(gotSameRepoPaths, wantSameRepoPaths) {
		t.Fatalf("same-repo app->KustomizeOverlay paths = %v, want %v", gotSameRepoPaths, wantSameRepoPaths)
	}

	// Cross-repo HelmChart rows: app-1 -> charts/ingress/Chart.{yaml,yml} (escaped ../escape and templated skipped).
	crossHelmRows := mergeRows(t, parts, "(a:ArgoCDApplication {uid: row.source_uid})\nMATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})\nWITH a, row, collect(candidate) AS candidates\nWHERE size(candidates) = 1\nWITH a, row, candidates[0] AS repo, candidates[0].path + '/' + row.target_rel_path AS target_path\nMATCH (f:File {path: target_path})\nMATCH (f)-[:CONTAINS]->(t:HelmChart)")
	var gotCrossHelm []string
	for _, r := range crossHelmRows {
		gotCrossHelm = append(gotCrossHelm, r["source_uid"].(string)+":"+r["target_normalized_url"].(string)+":"+r["target_rel_path"].(string))
	}
	wantCrossHelm := []string{
		"app-1:https://github.com/acme/addons:charts/ingress/Chart.yaml",
		"app-1:https://github.com/acme/addons:charts/ingress/Chart.yml",
	}
	if !slices.Equal(gotCrossHelm, wantCrossHelm) {
		t.Fatalf("cross-repo app->HelmChart = %v, want %v", gotCrossHelm, wantCrossHelm)
	}

	// ApplicationSet DISCOVERS_CONFIG_IN: only appset-1 -> config.
	discovers := mergeRows(t, parts, "DISCOVERS_CONFIG_IN")
	if len(discovers) != 1 || discovers[0]["source_uid"] != "appset-1" || discovers[0]["target_normalized_url"] != "https://github.com/acme/config" {
		t.Fatalf("DISCOVERS_CONFIG_IN rows = %#v, want appset-1 -> https://github.com/acme/config", discovers)
	}

	// ApplicationSet DEPLOYS_FROM -> Repository: appset-1 -> addons (NOT legacy-should-not-fire), appset-legacy -> legacy.
	appSetRepos := mergeRows(t, parts, "(a:ArgoCDApplicationSet {uid: row.source_uid})\nMATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})\nWITH a, row, collect(candidate) AS candidates\nWHERE size(candidates) = 1\nWITH a, row, candidates[0] AS target\nMERGE (a)-[r:DEPLOYS_FROM]->(target)")
	var gotAppSetRepos []string
	for _, r := range appSetRepos {
		gotAppSetRepos = append(gotAppSetRepos, r["source_uid"].(string)+":"+r["target_normalized_url"].(string))
	}
	wantAppSetRepos := []string{
		"appset-1:https://github.com/acme/addons",
		"appset-legacy:https://github.com/acme/legacy",
	}
	if !slices.Equal(gotAppSetRepos, wantAppSetRepos) {
		t.Fatalf("appset -> Repository = %v, want %v", gotAppSetRepos, wantAppSetRepos)
	}
}

func TestArgoCDEdgePartsFirstGenerationAndEmpty(t *testing.T) {
	t.Parallel()

	if parts := ArgoCDEdgeParts(canonical.CanonicalMaterialization{}); parts != nil {
		t.Fatalf("parts = %v, want nil for empty materialization", parts)
	}

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-1",
		RepoPath:        "/repos/gitops",
		FirstGeneration: true,
		Entities: []canonical.EntityRow{
			{
				EntityID: "app-1",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/gitops/app.yaml",
				Metadata: map[string]any{
					"source_repo": "https://github.com/acme/app.git",
					"source_path": "overlays/prod",
				},
			},
		},
	}
	parts := ArgoCDEdgeParts(mat)
	if got := countPartsByFlag(parts, true); got != 0 {
		t.Fatalf("retract parts on FirstGeneration = %d, want 0", got)
	}
	if len(parts) == 0 {
		t.Fatal("expected upsert parts on FirstGeneration")
	}
}
