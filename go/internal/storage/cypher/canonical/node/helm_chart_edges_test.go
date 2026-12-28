// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestHelmChartEdgePartsValuesAndDependencyTiers(t *testing.T) {
	t.Parallel()

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-12",
		RepoPath:        "/repos/platform",
		FirstGeneration: false,
		Entities: []canonical.EntityRow{
			{
				EntityID:   "chart-app",
				Label:      "HelmChart",
				EntityName: "app",
				FilePath:   "/repos/platform/charts/app/Chart.yaml",
				Metadata: map[string]any{
					"dependencies":            "common,redis,unique-lib,dup-lib,remote-lib,escape-lib,app",
					"dependency_repositories": "file://../common,,file://,file://,https://charts.example.com,file://../../../outside,",
				},
			},
			{
				EntityID:   "values-app",
				Label:      "HelmValues",
				EntityName: "values",
				FilePath:   "/repos/platform/charts/app/values.yaml",
			},
			{
				EntityID:   "chart-common",
				Label:      "HelmChart",
				EntityName: "common",
				FilePath:   "/repos/platform/charts/common/Chart.yaml",
			},
			{
				EntityID:   "chart-redis",
				Label:      "HelmChart",
				EntityName: "redis",
				FilePath:   "/repos/platform/charts/app/charts/redis/Chart.yaml",
			},
			{
				EntityID:   "chart-unique",
				Label:      "HelmChart",
				EntityName: "Unique-Lib",
				FilePath:   "/repos/platform/libs/unique-lib/Chart.yaml",
			},
			{
				EntityID:   "chart-dup-1",
				Label:      "HelmChart",
				EntityName: "dup-lib",
				FilePath:   "/repos/platform/libs/dup1/Chart.yaml",
			},
			{
				EntityID:   "chart-dup-2",
				Label:      "HelmChart",
				EntityName: "dup-lib",
				FilePath:   "/repos/platform/libs/dup2/Chart.yaml",
			},
			{
				EntityID:   "chart-remote-same-name",
				Label:      "HelmChart",
				EntityName: "remote-lib",
				FilePath:   "/repos/platform/libs/remote-lib/Chart.yaml",
			},
		},
	}

	parts := HelmChartEdgeParts(mat)
	if len(parts) == 0 {
		t.Fatal("HelmChartEdgeParts() returned no parts")
	}

	if got := countPartsByFlag(parts, true); got != 2 {
		t.Fatalf("retract parts = %d, want 2 (READS_CONFIG_FROM and DEPENDS_ON)", got)
	}
	for _, p := range parts {
		if p.IsRetract && !p.Drain {
			t.Fatalf("retract missing Drain=true: %s", p.Cypher)
		}
		if !p.IsRetract && strings.Contains(p.Cypher, "MERGE (") && !strings.Contains(p.Cypher, "MERGE (c)-[r:") {
			t.Fatalf("unexpected non-relationship MERGE: %s", p.Cypher)
		}
	}

	// Direct READS_CONFIG_FROM uid-to-uid: chart-app -> values-app.
	directReads := mergeRows(t, parts, "MATCH (v:HelmValues {uid: row.target_uid})")
	if len(directReads) != 1 || directReads[0]["source_uid"] != "chart-app" || directReads[0]["target_uid"] != "values-app" {
		t.Fatalf("direct READS_CONFIG_FROM rows = %#v, want chart-app -> values-app", directReads)
	}

	// Direct DEPENDS_ON uid-to-uid:
	// - common (T1 file_path)
	// - redis (T2 vendored_subchart)
	// - unique-lib (T3 unique_name, case-insensitive)
	// Excluded: dup-lib (2+ matches), remote-lib (https:// forbids T3), escape-lib (.. escape), app (self-loop).
	directDeps := mergeRows(t, parts, "MATCH (t:HelmChart {uid: row.target_uid})")
	var gotDeps []string
	for _, r := range directDeps {
		gotDeps = append(gotDeps, r["source_uid"].(string)+"->"+r["target_uid"].(string)+":"+r["resolution_mode"].(string))
	}
	wantDeps := []string{
		"chart-app->chart-common:file_path",
		"chart-app->chart-redis:vendored_subchart",
		"chart-app->chart-unique:unique_name",
	}
	if !slices.Equal(gotDeps, wantDeps) {
		t.Fatalf("direct DEPENDS_ON = %v, want %v", gotDeps, wantDeps)
	}
}

func TestHelmChartEdgePartsDeltaResilienceAndRootChart(t *testing.T) {
	t.Parallel()

	// Delta touching only HelmValues (one in nested chart dir, one at repo root)
	// plus one HelmChart with an untouched file:// dependency.
	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-13",
		RepoPath:        "/repos/mychart",
		DeltaProjection: true,
		FirstGeneration: false,
		Entities: []canonical.EntityRow{
			{
				EntityID:   "values-root",
				Label:      "HelmValues",
				EntityName: "values",
				FilePath:   "/repos/mychart/values.yaml",
			},
			{
				EntityID:   "values-nested",
				Label:      "HelmValues",
				EntityName: "values-prod",
				FilePath:   "/repos/mychart/charts/web/values-prod.yaml",
			},
			{
				EntityID:   "chart-api",
				Label:      "HelmChart",
				EntityName: "api",
				FilePath:   "/repos/mychart/charts/api/Chart.yaml",
				Metadata: map[string]any{
					"dependencies":            "shared",
					"dependency_repositories": "file://../shared",
				},
			},
		},
	}

	parts := HelmChartEdgeParts(mat)
	// Root HelmValues anchors on /repos/mychart/Chart.yaml and Chart.yml.
	rootAnchor := mergeRows(t, parts, "MATCH (v:HelmValues {uid: row.target_uid})\nMATCH (f:File {path: row.chart_file_path})")
	var gotRootFiles []string
	for _, r := range rootAnchor {
		gotRootFiles = append(gotRootFiles, r["target_uid"].(string)+":"+r["chart_file_path"].(string))
	}
	wantRootFiles := []string{
		"values-root:/repos/mychart/Chart.yaml",
		"values-root:/repos/mychart/Chart.yml",
	}
	if !slices.Equal(gotRootFiles, wantRootFiles) {
		t.Fatalf("root values anchor files = %v, want %v", gotRootFiles, wantRootFiles)
	}

	// Nested HelmValues anchors on Directory {path: /repos/mychart/charts/web}.
	nestedDirAnchor := mergeRows(t, parts, "MATCH (v:HelmValues {uid: row.target_uid})\nMATCH (d:Directory {path: row.chart_dir})")
	if len(nestedDirAnchor) != 1 || nestedDirAnchor[0]["chart_dir"] != "/repos/mychart/charts/web" {
		t.Fatalf("nested values directory anchor = %#v", nestedDirAnchor)
	}

	// Untouched file:// dependency resolves via File {path: /repos/mychart/charts/shared/Chart.{yaml,yml}}.
	depFiles := mergeRows(t, parts, "MATCH (f)-[:CONTAINS]->(t:HelmChart)")
	var gotDepFiles []string
	for _, r := range depFiles {
		gotDepFiles = append(gotDepFiles, r["target_file_path"].(string))
	}
	wantDepFiles := []string{
		"/repos/mychart/charts/shared/Chart.yaml",
		"/repos/mychart/charts/shared/Chart.yml",
	}
	if !slices.Equal(gotDepFiles, wantDepFiles) {
		t.Fatalf("delta DEPENDS_ON file paths = %v, want %v", gotDepFiles, wantDepFiles)
	}
}

func TestHelmChartEdgePartsEmptyAndFirstGeneration(t *testing.T) {
	t.Parallel()

	if parts := HelmChartEdgeParts(canonical.CanonicalMaterialization{}); parts != nil {
		t.Fatalf("parts = %v, want nil", parts)
	}

	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-1",
		RepoPath:        "/repos/app",
		FirstGeneration: true,
		Entities: []canonical.EntityRow{
			{EntityID: "c1", Label: "HelmChart", EntityName: "app", FilePath: "/repos/app/charts/app/Chart.yaml"},
			{EntityID: "v1", Label: "HelmValues", EntityName: "values", FilePath: "/repos/app/charts/app/values.yaml"},
		},
	}
	parts := HelmChartEdgeParts(mat)
	if got := countPartsByFlag(parts, true); got != 0 {
		t.Fatalf("retract parts on FirstGeneration = %d, want 0", got)
	}
}

// mergeRowsOrNil returns the rows of the first non-retract part whose
// cypher contains fragment, or nil when no such part exists.
func mergeRowsOrNil(parts []Part, fragment string) []map[string]any {
	for _, part := range parts {
		if part.IsRetract || !strings.Contains(part.Cypher, fragment) {
			continue
		}
		rows, _ := part.Parameters["rows"].([]map[string]any)
		return rows
	}
	return nil
}

// TestHelmChartEdgePartsDeltaSkipsUniqueNameAndFullSkipsRemoteFileRows pins
// P1-3: T3 unique-name resolution must not fire on delta projections, and
// full projections emit no vendored file rows for remote dependencies.
func TestHelmChartEdgePartsDeltaSkipsUniqueNameAndFullSkipsRemoteFileRows(t *testing.T) {
	t.Parallel()

	deltaMat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-delta",
		RepoPath:        "/repos/platform",
		DeltaProjection: true,
		Entities: []canonical.EntityRow{
			{
				EntityID: "chart-app", Label: "HelmChart", EntityName: "app",
				FilePath: "/repos/platform/charts/app/Chart.yaml",
				Metadata: map[string]any{"dependencies": "unique-lib", "dependency_repositories": ""},
			},
			{
				EntityID: "chart-unique", Label: "HelmChart", EntityName: "unique-lib",
				FilePath: "/repos/platform/libs/unique-lib/Chart.yaml",
			},
		},
	}
	if deps := mergeRowsOrNil(HelmChartEdgeParts(deltaMat), "MATCH (t:HelmChart {uid: row.target_uid})"); len(deps) != 0 {
		t.Fatalf("delta T3 DEPENDS_ON rows = %#v, want none", deps)
	}

	fullMat := canonical.CanonicalMaterialization{
		GenerationID: "gen-full",
		RepoPath:     "/repos/platform",
		Entities: []canonical.EntityRow{
			{
				EntityID: "chart-app", Label: "HelmChart", EntityName: "app",
				FilePath: "/repos/platform/charts/app/Chart.yaml",
				Metadata: map[string]any{"dependencies": "remote-lib", "dependency_repositories": "https://charts.example.com"},
			},
		},
	}
	if rows := mergeRowsOrNil(HelmChartEdgeParts(fullMat), "MATCH (f)-[:CONTAINS]->(t:HelmChart)"); len(rows) != 0 {
		t.Fatalf("full remote fileDependsRows = %#v, want none", rows)
	}
}

// TestHelmChartEdgePartsFullSkipsChartDirReadsAndDeltaRootChart pins P2-5:
// full projections do not duplicate READS_CONFIG_FROM via the chart-dir
// scan when values are already in batch, and a repo-root delta chart
// anchors root values through Repository REPO_CONTAINS (templates.go).
func TestHelmChartEdgePartsFullSkipsChartDirReadsAndDeltaRootChart(t *testing.T) {
	t.Parallel()

	fullMat := canonical.CanonicalMaterialization{
		GenerationID: "gen-full-reads",
		RepoPath:     "/repos/platform",
		Entities: []canonical.EntityRow{
			{EntityID: "chart-app", Label: "HelmChart", EntityName: "app", FilePath: "/repos/platform/charts/app/Chart.yaml"},
			{EntityID: "values-app", Label: "HelmValues", EntityName: "values", FilePath: "/repos/platform/charts/app/values.yaml"},
		},
	}
	byDirFrag := "MATCH (d:Directory {path: row.chart_dir})\nMATCH (d)-[:CONTAINS]->(f:File)\nMATCH (f)-[:CONTAINS]->(v:HelmValues)"
	if rows := mergeRowsOrNil(HelmChartEdgeParts(fullMat), byDirFrag); len(rows) != 0 {
		t.Fatalf("full chartDirReads = %#v, want none when values already in batch", rows)
	}

	deltaRootMat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-delta-root",
		RepoID:          "repository:r-root",
		RepoPath:        "/repos/rootchart",
		DeltaProjection: true,
		Entities: []canonical.EntityRow{
			{EntityID: "chart-root", Label: "HelmChart", EntityName: "rootchart", FilePath: "/repos/rootchart/Chart.yaml"},
		},
	}
	rootRows := mergeRows(t, HelmChartEdgeParts(deltaRootMat), "REPO_CONTAINS")
	if len(rootRows) != 1 || rootRows[0]["repo_id"] != "repository:r-root" || rootRows[0]["source_uid"] != "chart-root" {
		t.Fatalf("delta root READS_CONFIG_FROM rows = %#v, want one repo-anchored row", rootRows)
	}
	for _, p := range HelmChartEdgeParts(deltaRootMat) {
		if strings.Contains(p.Cypher, "REPO_CONTAINS") && !strings.Contains(p.Cypher, "MATCH (r:Repository {id: row.repo_id})") {
			t.Fatalf("root cypher missing single-hop Repository MATCH: %s", p.Cypher)
		}
	}
}
