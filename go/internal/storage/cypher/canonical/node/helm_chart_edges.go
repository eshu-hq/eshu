// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

const canonicalNodeHelmChartReadsValuesDirectCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (v:HelmValues {uid: row.target_uid})
MERGE (c)-[r:READS_CONFIG_FROM]->(v)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm'`

const canonicalNodeHelmChartReadsValuesByDirCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (d:Directory {path: row.chart_dir})
MATCH (d)-[:CONTAINS]->(f:File)
MATCH (f)-[:CONTAINS]->(v:HelmValues)
MERGE (c)-[r:READS_CONFIG_FROM]->(v)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm'`

const canonicalNodeHelmChartReadsValuesRootFileCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (f:File {path: row.values_file_path})
MATCH (f)-[:CONTAINS]->(v:HelmValues)
MERGE (c)-[r:READS_CONFIG_FROM]->(v)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm'`

// Repo-root files attach to Repository through REPO_CONTAINS (see
// templates.go RootFile*Cypher), and every File in the repo carries that
// edge, so the relative_path guard keeps the match to repo-root files.
const canonicalNodeHelmChartReadsValuesRootRepoCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (r:Repository {id: row.repo_id})
MATCH (r)-[:REPO_CONTAINS]->(f:File)
WHERE f.relative_path IS NOT NULL AND NOT f.relative_path CONTAINS '/'
MATCH (f)-[:CONTAINS]->(v:HelmValues)
MERGE (c)-[rel:READS_CONFIG_FROM]->(v)
SET rel.evidence_source = 'projector/canonical',
    rel.generation_id = row.generation_id,
    rel.source_tool = 'helm'`

const canonicalNodeHelmValuesReadByChartDirCypher = `UNWIND $rows AS row
MATCH (v:HelmValues {uid: row.target_uid})
MATCH (d:Directory {path: row.chart_dir})
MATCH (d)-[:CONTAINS]->(f:File)
MATCH (f)-[:CONTAINS]->(c:HelmChart)
MERGE (c)-[r:READS_CONFIG_FROM]->(v)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm'`

const canonicalNodeHelmValuesReadByRootChartFileCypher = `UNWIND $rows AS row
MATCH (v:HelmValues {uid: row.target_uid})
MATCH (f:File {path: row.chart_file_path})
MATCH (f)-[:CONTAINS]->(c:HelmChart)
MERGE (c)-[r:READS_CONFIG_FROM]->(v)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm'`

const canonicalNodeHelmChartDependsOnDirectCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (t:HelmChart {uid: row.target_uid})
MERGE (c)-[r:DEPENDS_ON]->(t)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm',
    r.dependency_name = row.dependency_name,
    r.dependency_repository = row.dependency_repository,
    r.resolution_mode = row.resolution_mode`

const canonicalNodeHelmChartDependsOnFileCypher = `UNWIND $rows AS row
MATCH (c:HelmChart {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(t:HelmChart)
WHERE t.uid <> c.uid
MERGE (c)-[r:DEPENDS_ON]->(t)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'helm',
    r.dependency_name = row.dependency_name,
    r.dependency_repository = row.dependency_repository,
    r.resolution_mode = row.resolution_mode`

const retractHelmChartReadsConfigFromEdgesCypher = `UNWIND $source_uids AS uid
MATCH (c:HelmChart {uid: uid})-[r:READS_CONFIG_FROM]->(:HelmValues)
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

const retractHelmChartDependsOnEdgesCypher = `UNWIND $source_uids AS uid
MATCH (c:HelmChart {uid: uid})-[r:DEPENDS_ON]->(:HelmChart)
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

type helmChartEntity struct {
	uid      string
	name     string
	filePath string
	dir      string
	deps     []string
	depRepos []string
}

type helmValuesEntity struct {
	uid      string
	filePath string
	dir      string
}

// HelmChartEdgeParts builds Phase G structural edge parts for HelmChart and
// HelmValues entities: READS_CONFIG_FROM (chart -> values) and DEPENDS_ON
// (chart -> subchart/local dependency), or nil when neither exists.
func HelmChartEdgeParts(mat canonical.CanonicalMaterialization) []Part {
	charts, values := collectHelmChartAndValuesEntities(mat.Entities)
	if len(charts) == 0 && len(values) == 0 {
		return nil
	}

	repoRoot := materializationRepoRoot(mat)
	chartByDir := make(map[string]helmChartEntity, len(charts))
	chartsByLowerName := make(map[string][]helmChartEntity, len(charts))
	valuesByDir := make(map[string][]helmValuesEntity, len(values))

	sort.Slice(charts, func(i, j int) bool { return charts[i].uid < charts[j].uid })
	sort.Slice(values, func(i, j int) bool { return values[i].uid < values[j].uid })

	chartUIDs := make([]string, 0, len(charts))
	for _, c := range charts {
		chartUIDs = append(chartUIDs, c.uid)
		if _, exists := chartByDir[c.dir]; !exists {
			chartByDir[c.dir] = c
		}
		if lower := strings.ToLower(c.name); lower != "" {
			chartsByLowerName[lower] = append(chartsByLowerName[lower], c)
		}
	}
	chartUIDs = sortAndDedupeStrings(chartUIDs)

	for _, v := range values {
		valuesByDir[v.dir] = append(valuesByDir[v.dir], v)
	}

	var (
		directReads       []map[string]any
		chartDirReads     []map[string]any
		chartRootReads    []map[string]any
		chartRootRepoRows []map[string]any
		valuesDirReads    []map[string]any
		valuesRootReads   []map[string]any
		directDependsRows []map[string]any
		fileDependsRows   []map[string]any
	)

	for _, c := range charts {
		inBatchValues := valuesByDir[c.dir]
		for _, v := range inBatchValues {
			directReads = append(directReads, map[string]any{
				"source_uid":    c.uid,
				"target_uid":    v.uid,
				"generation_id": mat.GenerationID,
			})
		}
		if c.dir != "" && c.dir != "." && c.dir != repoRoot && (mat.DeltaProjection || len(inBatchValues) == 0) {
			chartDirReads = append(chartDirReads, map[string]any{
				"source_uid":    c.uid,
				"chart_dir":     c.dir,
				"generation_id": mat.GenerationID,
			})
		} else if repoRoot != "" && c.dir == repoRoot && (len(inBatchValues) == 0 || mat.DeltaProjection) {
			for _, name := range []string{"values.yaml", "values.yml"} {
				chartRootReads = append(chartRootReads, map[string]any{
					"source_uid":       c.uid,
					"values_file_path": repoRoot + "/" + name,
					"generation_id":    mat.GenerationID,
				})
			}
			if mat.DeltaProjection && mat.RepoID != "" {
				chartRootRepoRows = append(chartRootRepoRows, map[string]any{
					"source_uid":    c.uid,
					"repo_id":       mat.RepoID,
					"generation_id": mat.GenerationID,
				})
			}
		}

		collectHelmDependencyRows(
			c, mat.GenerationID, repoRoot, mat.DeltaProjection,
			chartByDir, chartsByLowerName, &directDependsRows, &fileDependsRows,
		)
	}

	for _, v := range values {
		_, hasChartInBatch := chartByDir[v.dir]
		if hasChartInBatch && !mat.DeltaProjection {
			continue
		}
		if v.dir != "" && v.dir != "." && v.dir != repoRoot {
			valuesDirReads = append(valuesDirReads, map[string]any{
				"target_uid":    v.uid,
				"chart_dir":     v.dir,
				"generation_id": mat.GenerationID,
			})
		} else if repoRoot != "" && v.dir == repoRoot {
			for _, name := range []string{"Chart.yaml", "Chart.yml"} {
				valuesRootReads = append(valuesRootReads, map[string]any{
					"target_uid":      v.uid,
					"chart_file_path": repoRoot + "/" + name,
					"generation_id":   mat.GenerationID,
				})
			}
		}
	}

	var parts []Part
	if !mat.FirstGeneration && len(chartUIDs) > 0 {
		for _, cypher := range []string{
			retractHelmChartReadsConfigFromEdgesCypher,
			retractHelmChartDependsOnEdgesCypher,
		} {
			parts = append(parts, Part{
				Cypher: cypher,
				Parameters: map[string]any{
					"source_uids":   chartUIDs,
					"generation_id": mat.GenerationID,
				},
				IsRetract: true,
				Drain:     true,
			})
		}
	}

	appendPart := func(cypher string, rows []map[string]any, keyFields ...string) {
		deduped := sortAndDedupeRows(rows, keyFields...)
		if len(deduped) > 0 {
			parts = append(parts, Part{
				Cypher:     cypher,
				Parameters: map[string]any{"rows": deduped},
			})
		}
	}

	appendPart(canonicalNodeHelmChartReadsValuesDirectCypher, directReads, "source_uid", "target_uid")
	appendPart(canonicalNodeHelmChartReadsValuesByDirCypher, chartDirReads, "source_uid", "chart_dir")
	appendPart(canonicalNodeHelmChartReadsValuesRootFileCypher, chartRootReads, "source_uid", "values_file_path")
	appendPart(canonicalNodeHelmChartReadsValuesRootRepoCypher, chartRootRepoRows, "source_uid", "repo_id")
	appendPart(canonicalNodeHelmValuesReadByChartDirCypher, valuesDirReads, "target_uid", "chart_dir")
	appendPart(canonicalNodeHelmValuesReadByRootChartFileCypher, valuesRootReads, "target_uid", "chart_file_path")
	appendPart(canonicalNodeHelmChartDependsOnDirectCypher, directDependsRows, "source_uid", "target_uid", "dependency_name")
	appendPart(canonicalNodeHelmChartDependsOnFileCypher, fileDependsRows, "source_uid", "target_file_path", "dependency_name")

	return parts
}

func collectHelmChartAndValuesEntities(entities []canonical.EntityRow) ([]helmChartEntity, []helmValuesEntity) {
	var charts []helmChartEntity
	var values []helmValuesEntity
	for _, entity := range entities {
		switch entity.Label {
		case "HelmChart":
			if entity.EntityID == "" {
				continue
			}
			charts = append(charts, helmChartEntity{
				uid:      entity.EntityID,
				name:     strings.TrimSpace(entity.EntityName),
				filePath: entity.FilePath,
				dir:      strings.TrimRight(path.Dir(entity.FilePath), "/"),
				deps:     positionalMetadataStrings(entity.Metadata, "dependencies"),
				depRepos: positionalMetadataStrings(entity.Metadata, "dependency_repositories"),
			})
		case "HelmValues":
			if entity.EntityID == "" {
				continue
			}
			values = append(values, helmValuesEntity{
				uid:      entity.EntityID,
				filePath: entity.FilePath,
				dir:      strings.TrimRight(path.Dir(entity.FilePath), "/"),
			})
		}
	}
	return charts, values
}

func collectHelmDependencyRows(
	chart helmChartEntity,
	generationID, repoRoot string,
	deltaProjection bool,
	chartByDir map[string]helmChartEntity,
	chartsByLowerName map[string][]helmChartEntity,
	directRows, fileRows *[]map[string]any,
) {
	for i, depName := range chart.deps {
		depName = strings.TrimSpace(depName)
		if depName == "" {
			continue
		}
		depRepo := strings.TrimSpace(sliceItemAt(chart.depRepos, i))
		lowerRepo := strings.ToLower(depRepo)

		// T1: explicit file:// local path dependency.
		if strings.HasPrefix(lowerRepo, "file://") {
			relPath := strings.TrimSpace(depRepo[len("file://"):])
			if relPath != "" {
				resolvedDir, ok := resolveHelmFileDependencyDir(chart.dir, repoRoot, relPath)
				if !ok {
					continue // escaped repo root
				}
				if target, found := chartByDir[resolvedDir]; found {
					if target.uid != chart.uid {
						*directRows = append(*directRows, helmDepDirectRow(chart.uid, target.uid, generationID, depName, depRepo, "file_path"))
					}
					continue
				}
				if resolvedDir != chart.dir {
					for _, chartFile := range []string{"Chart.yaml", "Chart.yml"} {
						*fileRows = append(*fileRows, helmDepFileRow(chart.uid, path.Join(resolvedDir, chartFile), generationID, depName, depRepo, "file_path"))
					}
				}
				continue
			}
		}

		// T2: vendored subchart under <chartDir>/charts/<depName>/Chart.{yaml,yml}.
		vendoredDir, hasVendoredDir := helmVendoredSubchartDir(chart.dir, depName)
		if hasVendoredDir {
			if target, found := chartByDir[vendoredDir]; found {
				if target.uid != chart.uid {
					*directRows = append(*directRows, helmDepDirectRow(chart.uid, target.uid, generationID, depName, depRepo, "vendored_subchart"))
				}
				continue
			}
		}

		// T3: unique repo-wide chart name ONLY on full projections when
		// depRepo is empty or file:// (NEVER on deltas, where a second
		// same-named chart may be absent from the batch, and NEVER when
		// https://, http://, or oci://).
		allowUniqueName := !deltaProjection && (depRepo == "" || strings.HasPrefix(lowerRepo, "file://"))
		if allowUniqueName {
			if target, ok := uniqueHelmChartByName(chartsByLowerName, depName, chart.uid); ok {
				*directRows = append(*directRows, helmDepDirectRow(chart.uid, target.uid, generationID, depName, depRepo, "unique_name"))
				continue
			}
		}

		// Delta fallback for T2 vendored subchart not present in mat.Entities.
		if deltaProjection && hasVendoredDir {
			for _, chartFile := range []string{"Chart.yaml", "Chart.yml"} {
				*fileRows = append(*fileRows, helmDepFileRow(chart.uid, path.Join(vendoredDir, chartFile), generationID, depName, depRepo, "vendored_subchart"))
			}
		}
	}
}

func resolveHelmFileDependencyDir(chartDir, repoRoot, rel string) (string, bool) {
	if strings.HasPrefix(rel, "/") {
		return "", false
	}
	chartRelDir := ""
	switch {
	case repoRoot == "":
		chartRelDir = chartDir
	case chartDir == repoRoot:
		chartRelDir = ""
	case strings.HasPrefix(chartDir, repoRoot+"/"):
		chartRelDir = strings.TrimPrefix(chartDir, repoRoot+"/")
	default:
		return "", false
	}
	cleaned := path.Clean(path.Join(chartRelDir, rel))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if cleaned == "." || cleaned == "" {
		return repoRoot, repoRoot != ""
	}
	if repoRoot != "" {
		return repoRoot + "/" + cleaned, true
	}
	return cleaned, true
}

func helmVendoredSubchartDir(chartDir, depName string) (string, bool) {
	cleaned := path.Clean(depName)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/") {
		return "", false
	}
	if chartDir == "" || chartDir == "." {
		return path.Join("charts", cleaned), true
	}
	return chartDir + "/charts/" + cleaned, true
}

func uniqueHelmChartByName(byLowerName map[string][]helmChartEntity, depName, selfUID string) (helmChartEntity, bool) {
	matches := byLowerName[strings.ToLower(depName)]
	if len(matches) != 1 || matches[0].uid == selfUID {
		return helmChartEntity{}, false
	}
	return matches[0], true
}

func helmDepDirectRow(sourceUID, targetUID, generationID, depName, depRepo, mode string) map[string]any {
	return map[string]any{
		"source_uid":            sourceUID,
		"target_uid":            targetUID,
		"generation_id":         generationID,
		"dependency_name":       depName,
		"dependency_repository": depRepo,
		"resolution_mode":       mode,
	}
}

func helmDepFileRow(sourceUID, targetFilePath, generationID, depName, depRepo, mode string) map[string]any {
	return map[string]any{
		"source_uid":            sourceUID,
		"target_file_path":      targetFilePath,
		"generation_id":         generationID,
		"dependency_name":       depName,
		"dependency_repository": depRepo,
		"resolution_mode":       mode,
	}
}
