// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
)

const canonicalNodeArgoCDAppDeploysFromRepoCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplication {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS target
MERGE (a)-[r:DEPLOYS_FROM]->(target)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetDiscoversConfigCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS target
MERGE (a)-[r:DISCOVERS_CONFIG_IN]->(target)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetDeploysFromRepoCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS target
MERGE (a)-[r:DEPLOYS_FROM]->(target)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSameRepoKustomizeCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplication {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(t:KustomizeOverlay)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSameRepoHelmCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplication {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(t:HelmChart)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppCrossRepoKustomizeCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplication {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS repo, candidates[0].path + '/' + row.target_rel_path AS target_path
MATCH (f:File {path: target_path})
MATCH (f)-[:CONTAINS]->(t:KustomizeOverlay)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppCrossRepoHelmCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplication {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS repo, candidates[0].path + '/' + row.target_rel_path AS target_path
MATCH (f:File {path: target_path})
MATCH (f)-[:CONTAINS]->(t:HelmChart)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetSameRepoKustomizeCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(t:KustomizeOverlay)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetSameRepoHelmCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(t:HelmChart)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetCrossRepoKustomizeCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS repo, candidates[0].path + '/' + row.target_rel_path AS target_path
MATCH (f:File {path: target_path})
MATCH (f)-[:CONTAINS]->(t:KustomizeOverlay)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const canonicalNodeArgoCDAppSetCrossRepoHelmCypher = `UNWIND $rows AS row
MATCH (a:ArgoCDApplicationSet {uid: row.source_uid})
MATCH (candidate:Repository {normalized_remote_url: row.target_normalized_url})
WITH a, row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH a, row, candidates[0] AS repo, candidates[0].path + '/' + row.target_rel_path AS target_path
MATCH (f:File {path: target_path})
MATCH (f)-[:CONTAINS]->(t:HelmChart)
MERGE (a)-[r:DEPLOYS_FROM]->(t)
SET r.evidence_source = 'projector/canonical', r.generation_id = row.generation_id, r.source_tool = 'argocd', r.source_repo = row.source_repo, r.source_path = row.source_path`

const retractArgoCDAppDeploysFromEdgesCypher = `UNWIND $source_uids AS uid
MATCH (a:ArgoCDApplication {uid: uid})-[r:DEPLOYS_FROM]->()
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

const retractArgoCDAppSetDiscoversConfigEdgesCypher = `UNWIND $source_uids AS uid
MATCH (a:ArgoCDApplicationSet {uid: uid})-[r:DISCOVERS_CONFIG_IN]->()
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

const retractArgoCDAppSetDeploysFromEdgesCypher = `UNWIND $source_uids AS uid
MATCH (a:ArgoCDApplicationSet {uid: uid})-[r:DEPLOYS_FROM]->()
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

type argoCDRowBuckets struct {
	appRepo              []map[string]any
	appSameKustomize     []map[string]any
	appSameHelm          []map[string]any
	appCrossKustomize    []map[string]any
	appCrossHelm         []map[string]any
	appSetDiscovers      []map[string]any
	appSetRepo           []map[string]any
	appSetSameKustomize  []map[string]any
	appSetSameHelm       []map[string]any
	appSetCrossKustomize []map[string]any
	appSetCrossHelm      []map[string]any
}

// ArgoCDEdgeParts builds the Phase G structural edge parts for ArgoCDApplication
// and ArgoCDApplicationSet entities (DEPLOYS_FROM -> Repository/KustomizeOverlay/HelmChart
// and DISCOVERS_CONFIG_IN -> Repository), or nil when no ArgoCD entities exist.
func ArgoCDEdgeParts(mat canonical.CanonicalMaterialization) []Part {
	var appUIDs []string
	var appSetUIDs []string
	var buckets argoCDRowBuckets

	repoRoot := materializationRepoRoot(mat)
	currentRepoNorm := ""
	if mat.Repository != nil && strings.TrimSpace(mat.Repository.RemoteURL) != "" {
		currentRepoNorm = repositoryidentity.NormalizeRemoteURL(mat.Repository.RemoteURL)
	}

	for _, entity := range mat.Entities {
		switch entity.Label {
		case "ArgoCDApplication":
			if entity.EntityID == "" {
				continue
			}
			appUIDs = append(appUIDs, entity.EntityID)
			collectArgoCDAppRows(entity, mat.GenerationID, repoRoot, currentRepoNorm, &buckets)
		case "ArgoCDApplicationSet":
			if entity.EntityID == "" {
				continue
			}
			appSetUIDs = append(appSetUIDs, entity.EntityID)
			collectArgoCDAppSetRows(entity, mat.GenerationID, repoRoot, currentRepoNorm, &buckets)
		}
	}

	appUIDs = sortAndDedupeStrings(appUIDs)
	appSetUIDs = sortAndDedupeStrings(appSetUIDs)
	if len(appUIDs) == 0 && len(appSetUIDs) == 0 {
		return nil
	}

	var parts []Part
	if !mat.FirstGeneration {
		if len(appUIDs) > 0 {
			parts = append(parts, Part{
				Cypher: retractArgoCDAppDeploysFromEdgesCypher,
				Parameters: map[string]any{
					"source_uids":   appUIDs,
					"generation_id": mat.GenerationID,
				},
				IsRetract: true,
				Drain:     true,
			})
		}
		if len(appSetUIDs) > 0 {
			for _, cypher := range []string{
				retractArgoCDAppSetDiscoversConfigEdgesCypher,
				retractArgoCDAppSetDeploysFromEdgesCypher,
			} {
				parts = append(parts, Part{
					Cypher: cypher,
					Parameters: map[string]any{
						"source_uids":   appSetUIDs,
						"generation_id": mat.GenerationID,
					},
					IsRetract: true,
					Drain:     true,
				})
			}
		}
	}

	appendSortedPart := func(cypher string, rows []map[string]any, keyFields ...string) {
		deduped := sortAndDedupeRows(rows, keyFields...)
		if len(deduped) > 0 {
			parts = append(parts, Part{
				Cypher:     cypher,
				Parameters: map[string]any{"rows": deduped},
			})
		}
	}

	appendSortedPart(canonicalNodeArgoCDAppDeploysFromRepoCypher, buckets.appRepo, "source_uid", "target_normalized_url", "source_path")
	appendSortedPart(canonicalNodeArgoCDAppSameRepoKustomizeCypher, buckets.appSameKustomize, "source_uid", "target_file_path")
	appendSortedPart(canonicalNodeArgoCDAppSameRepoHelmCypher, buckets.appSameHelm, "source_uid", "target_file_path")
	appendSortedPart(canonicalNodeArgoCDAppCrossRepoKustomizeCypher, buckets.appCrossKustomize, "source_uid", "target_normalized_url", "target_rel_path")
	appendSortedPart(canonicalNodeArgoCDAppCrossRepoHelmCypher, buckets.appCrossHelm, "source_uid", "target_normalized_url", "target_rel_path")
	appendSortedPart(canonicalNodeArgoCDAppSetDiscoversConfigCypher, buckets.appSetDiscovers, "source_uid", "target_normalized_url", "source_path")
	appendSortedPart(canonicalNodeArgoCDAppSetDeploysFromRepoCypher, buckets.appSetRepo, "source_uid", "target_normalized_url", "source_path")
	appendSortedPart(canonicalNodeArgoCDAppSetSameRepoKustomizeCypher, buckets.appSetSameKustomize, "source_uid", "target_file_path")
	appendSortedPart(canonicalNodeArgoCDAppSetSameRepoHelmCypher, buckets.appSetSameHelm, "source_uid", "target_file_path")
	appendSortedPart(canonicalNodeArgoCDAppSetCrossRepoKustomizeCypher, buckets.appSetCrossKustomize, "source_uid", "target_normalized_url", "target_rel_path")
	appendSortedPart(canonicalNodeArgoCDAppSetCrossRepoHelmCypher, buckets.appSetCrossHelm, "source_uid", "target_normalized_url", "target_rel_path")

	return parts
}

func collectArgoCDAppRows(
	entity canonical.EntityRow,
	generationID, repoRoot, currentRepoNorm string,
	buckets *argoCDRowBuckets,
) {
	repos := positionalMetadataStrings(entity.Metadata, "source_repos")
	if !hasNonEmptyString(repos) {
		repos = positionalMetadataStrings(entity.Metadata, "source_repo")
	}
	paths := positionalMetadataStrings(entity.Metadata, "source_paths")
	if !hasNonEmptyString(paths) {
		paths = positionalMetadataStrings(entity.Metadata, "source_path")
	}
	collectArgoCDDeployRows(
		entity.EntityID, generationID, repoRoot, currentRepoNorm, repos, paths,
		&buckets.appRepo, &buckets.appSameKustomize, &buckets.appSameHelm,
		&buckets.appCrossKustomize, &buckets.appCrossHelm,
	)
}

func collectArgoCDAppSetRows(
	entity canonical.EntityRow,
	generationID, repoRoot, currentRepoNorm string,
	buckets *argoCDRowBuckets,
) {
	genRepos := positionalMetadataStrings(entity.Metadata, "generator_source_repos")
	genPaths := positionalMetadataStrings(entity.Metadata, "generator_source_paths")
	tmplRepos := positionalMetadataStrings(entity.Metadata, "template_source_repos")
	tmplPaths := positionalMetadataStrings(entity.Metadata, "template_source_paths")

	if !hasNonEmptyString(genRepos) && !hasNonEmptyString(tmplRepos) {
		tmplRepos = positionalMetadataStrings(entity.Metadata, "source_repos")
		if !hasNonEmptyString(tmplPaths) {
			tmplPaths = positionalMetadataStrings(entity.Metadata, "source_paths")
		}
	}

	for i, rawRepo := range genRepos {
		if rawRepo == "" || hasArgoTemplateSyntax(rawRepo) {
			continue
		}
		norm := repositoryidentity.NormalizeRemoteURL(rawRepo)
		if norm == "" {
			continue
		}
		buckets.appSetDiscovers = append(buckets.appSetDiscovers, map[string]any{
			"source_uid":            entity.EntityID,
			"target_normalized_url": norm,
			"generation_id":         generationID,
			"source_repo":           rawRepo,
			"source_path":           sliceItemAt(genPaths, i),
		})
	}

	collectArgoCDDeployRows(
		entity.EntityID, generationID, repoRoot, currentRepoNorm, tmplRepos, tmplPaths,
		&buckets.appSetRepo, &buckets.appSetSameKustomize, &buckets.appSetSameHelm,
		&buckets.appSetCrossKustomize, &buckets.appSetCrossHelm,
	)
}

func collectArgoCDDeployRows(
	sourceUID, generationID, repoRoot, currentRepoNorm string,
	repos, paths []string,
	repoRows, sameKustRows, sameHelmRows, crossKustRows, crossHelmRows *[]map[string]any,
) {
	count := max(len(repos), len(paths))
	for i := 0; i < count; i++ {
		rawRepo := sliceItemAt(repos, i)
		rawPath := sliceItemAt(paths, i)

		var normRepo string
		if rawRepo != "" && !hasArgoTemplateSyntax(rawRepo) {
			normRepo = repositoryidentity.NormalizeRemoteURL(rawRepo)
			if normRepo != "" {
				*repoRows = append(*repoRows, map[string]any{
					"source_uid":            sourceUID,
					"target_normalized_url": normRepo,
					"generation_id":         generationID,
					"source_repo":           rawRepo,
					"source_path":           rawPath,
				})
			}
		}

		relDir, ok := cleanArgoLiteralPath(rawPath)
		if !ok {
			continue
		}
		if rawRepo != "" && hasArgoTemplateSyntax(rawRepo) {
			continue
		}

		sameRepo := rawRepo == "" || (currentRepoNorm != "" && normRepo == currentRepoNorm)
		kustRelPaths := argoManifestRelPaths(relDir, "kustomization.yaml", "kustomization.yml")
		helmRelPaths := argoManifestRelPaths(relDir, "Chart.yaml", "Chart.yml")

		if sameRepo {
			if repoRoot == "" {
				continue
			}
			for _, rel := range kustRelPaths {
				*sameKustRows = append(*sameKustRows, map[string]any{
					"source_uid":       sourceUID,
					"target_file_path": repoRoot + "/" + rel,
					"generation_id":    generationID,
					"source_repo":      rawRepo,
					"source_path":      rawPath,
				})
			}
			for _, rel := range helmRelPaths {
				*sameHelmRows = append(*sameHelmRows, map[string]any{
					"source_uid":       sourceUID,
					"target_file_path": repoRoot + "/" + rel,
					"generation_id":    generationID,
					"source_repo":      rawRepo,
					"source_path":      rawPath,
				})
			}
			continue
		}

		if normRepo == "" {
			continue
		}
		for _, rel := range kustRelPaths {
			*crossKustRows = append(*crossKustRows, map[string]any{
				"source_uid":            sourceUID,
				"target_normalized_url": normRepo,
				"target_rel_path":       rel,
				"generation_id":         generationID,
				"source_repo":           rawRepo,
				"source_path":           rawPath,
			})
		}
		for _, rel := range helmRelPaths {
			*crossHelmRows = append(*crossHelmRows, map[string]any{
				"source_uid":            sourceUID,
				"target_normalized_url": normRepo,
				"target_rel_path":       rel,
				"generation_id":         generationID,
				"source_repo":           rawRepo,
				"source_path":           rawPath,
			})
		}
	}
}

func argoManifestRelPaths(relDir, primary, secondary string) []string {
	if relDir == "" {
		return []string{primary, secondary}
	}
	return []string{relDir + "/" + primary, relDir + "/" + secondary}
}

func hasArgoTemplateSyntax(value string) bool {
	return strings.Contains(value, "{{") || strings.Contains(value, "}}") || strings.Contains(value, "${")
}

func cleanArgoLiteralPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "<nil>" || hasArgoTemplateSyntax(trimmed) || strings.Contains(trimmed, "*") {
		return "", false
	}
	cleaned := path.Clean(strings.TrimPrefix(trimmed, "/"))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if cleaned == "." {
		return "", true
	}
	return cleaned, true
}
