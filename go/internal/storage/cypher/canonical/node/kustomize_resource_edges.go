// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

const canonicalNodeKustomizeOverlayManagesK8sResourceCypher = `UNWIND $rows AS row
MATCH (o:KustomizeOverlay {uid: row.source_uid})
MATCH (f:File {path: row.target_file_path})
MATCH (f)-[:CONTAINS]->(k:K8sResource)
MERGE (o)-[r:MANAGES]->(k)
SET r.evidence_source = 'projector/canonical',
    r.generation_id = row.generation_id,
    r.source_tool = 'kustomize',
    r.resource_ref = row.resource_ref`

const retractKustomizeOverlayManagesEdgesCypher = `UNWIND $source_uids AS uid
MATCH (o:KustomizeOverlay {uid: uid})-[r:MANAGES]->(:K8sResource)
WHERE r.evidence_source = 'projector/canonical' AND r.generation_id <> $generation_id
DELETE r`

// KustomizeResourceEdgeParts builds Phase G structural edge parts linking each
// KustomizeOverlay to the K8sResource nodes contained in the local YAML manifest
// files explicitly named in its resources / resource_refs metadata.
func KustomizeResourceEdgeParts(mat canonical.CanonicalMaterialization) []Part {
	repoRoot := materializationRepoRoot(mat)
	var overlayUIDs []string
	var rows []map[string]any

	for _, entity := range mat.Entities {
		if entity.Label != "KustomizeOverlay" || entity.EntityID == "" {
			continue
		}
		overlayUIDs = append(overlayUIDs, entity.EntityID)

		refs := collectKustomizeManifestRefs(entity.Metadata)
		if len(refs) == 0 {
			continue
		}
		overlayRelDir, ok := kustomizeOverlayRelDir(entity, repoRoot)
		if !ok {
			continue
		}
		for _, ref := range refs {
			targetPath, ok := resolveKustomizeManifestFilePath(overlayRelDir, repoRoot, ref)
			if !ok {
				continue
			}
			rows = append(rows, map[string]any{
				"source_uid":       entity.EntityID,
				"target_file_path": targetPath,
				"resource_ref":     ref,
				"generation_id":    mat.GenerationID,
			})
		}
	}

	overlayUIDs = sortAndDedupeStrings(overlayUIDs)
	if len(overlayUIDs) == 0 {
		return nil
	}

	var parts []Part
	if !mat.FirstGeneration {
		parts = append(parts, Part{
			Cypher: retractKustomizeOverlayManagesEdgesCypher,
			Parameters: map[string]any{
				"source_uids":   overlayUIDs,
				"generation_id": mat.GenerationID,
			},
			IsRetract: true,
			Drain:     true,
		})
	}

	deduped := sortAndDedupeRows(rows, "source_uid", "target_file_path")
	if len(deduped) > 0 {
		parts = append(parts, Part{
			Cypher:     canonicalNodeKustomizeOverlayManagesK8sResourceCypher,
			Parameters: map[string]any{"rows": deduped},
		})
	}
	return parts
}

func collectKustomizeManifestRefs(metadata map[string]any) []string {
	if metadata == nil {
		return nil
	}
	var raw []string
	raw = append(raw, positionalMetadataStrings(metadata, "resources")...)
	raw = append(raw, positionalMetadataStrings(metadata, "resource_refs")...)
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, ref := range raw {
		if !isLocalKustomizeManifestRef(ref) {
			continue
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		out = append(out, ref)
	}
	return out
}

func isLocalKustomizeManifestRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "/") {
		return false
	}
	lower := strings.ToLower(ref)
	if strings.Contains(ref, "://") ||
		strings.HasPrefix(lower, "git::") ||
		strings.Contains(lower, "?ref=") ||
		strings.Contains(ref, "?") {
		return false
	}
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

func kustomizeOverlayRelDir(entity canonical.EntityRow, repoRoot string) (string, bool) {
	if rel := strings.TrimSpace(entity.RelativePath); rel != "" {
		dir := path.Dir(strings.TrimPrefix(rel, "/"))
		if dir == "." {
			return "", true
		}
		return dir, true
	}
	filePath := strings.TrimSpace(entity.FilePath)
	if filePath == "" {
		return "", false
	}
	if repoRoot != "" {
		if strings.HasPrefix(filePath, repoRoot+"/") {
			dir := path.Dir(strings.TrimPrefix(filePath, repoRoot+"/"))
			if dir == "." {
				return "", true
			}
			return dir, true
		}
		return "", false
	}
	dir := path.Dir(filePath)
	if dir == "." {
		return "", true
	}
	return dir, true
}

func resolveKustomizeManifestFilePath(overlayRelDir, repoRoot, ref string) (string, bool) {
	cleaned := path.Clean(path.Join(overlayRelDir, ref))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	if repoRoot != "" {
		return repoRoot + "/" + cleaned, true
	}
	return cleaned, true
}

func positionalMetadataStrings(metadata map[string]any, key string) []string {
	if metadata == nil {
		return nil
	}
	raw, ok := metadata[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case string:
		if strings.TrimSpace(typed) == "" || strings.TrimSpace(typed) == "<nil>" {
			return nil
		}
		parts := strings.Split(typed, ",")
		out := make([]string, len(parts))
		for i, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "<nil>" {
				trimmed = ""
			}
			out[i] = trimmed
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			trimmed := strings.TrimSpace(item)
			if trimmed == "<nil>" {
				trimmed = ""
			}
			out[i] = trimmed
		}
		return out
	case []any:
		out := make([]string, len(typed))
		for i, item := range typed {
			if s, ok := item.(string); ok {
				trimmed := strings.TrimSpace(s)
				if trimmed == "<nil>" {
					trimmed = ""
				}
				out[i] = trimmed
			}
		}
		return out
	default:
		return nil
	}
}

func hasNonEmptyString(values []string) bool {
	for _, v := range values {
		if v != "" {
			return true
		}
	}
	return false
}

func sliceItemAt(values []string, index int) string {
	if index < 0 || index >= len(values) {
		return ""
	}
	return values[index]
}

func materializationRepoRoot(mat canonical.CanonicalMaterialization) string {
	if root := strings.TrimRight(strings.TrimSpace(mat.RepoPath), "/"); root != "" {
		return root
	}
	if mat.Repository != nil {
		return strings.TrimRight(strings.TrimSpace(mat.Repository.Path), "/")
	}
	return ""
}

func sortAndDedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	sort.Strings(values)
	out := values[:0]
	for _, v := range values {
		if v == "" {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == v {
			continue
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sortAndDedupeRows(rows []map[string]any, keyFields ...string) []map[string]any {
	if len(rows) == 0 {
		return nil
	}
	rowKey := func(row map[string]any) string {
		parts := make([]string, len(keyFields))
		for i, field := range keyFields {
			if s, ok := row[field].(string); ok {
				parts[i] = s
			}
		}
		return strings.Join(parts, "\x00")
	}
	sort.Slice(rows, func(i, j int) bool {
		return rowKey(rows[i]) < rowKey(rows[j])
	})
	out := make([]map[string]any, 0, len(rows))
	var prev string
	for i, row := range rows {
		k := rowKey(row)
		if i > 0 && k == prev {
			continue
		}
		prev = k
		out = append(out, row)
	}
	return out
}
