// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"encoding/json"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	tfcatalogreducer "github.com/eshu-hq/eshu/go/internal/reducer/terraform/catalog"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

type resolvedModuleIndex struct {
	byRepoAndNormSource map[string]string
	byRepoAndRawSource  map[string]string
	byRepoAndModuleFile map[string]string
	byNormSourceUnique  map[string]string
	byNormSourceAmbig   map[string]bool
}

func buildResolvedModuleIndex(
	edges []terraformcatalog.ModuleRelationshipEdge,
	access querycontract.RepositoryAccessFilter,
) resolvedModuleIndex {
	idx := resolvedModuleIndex{
		byRepoAndNormSource: make(map[string]string),
		byRepoAndRawSource:  make(map[string]string),
		byRepoAndModuleFile: make(map[string]string),
		byNormSourceUnique:  make(map[string]string),
		byNormSourceAmbig:   make(map[string]bool),
	}
	for _, edge := range edges {
		sourceRepo := strings.TrimSpace(edge.SourceRepoID)
		targetRepo := strings.TrimSpace(edge.TargetRepoID)
		if sourceRepo == "" || targetRepo == "" {
			continue
		}
		// Strict tenant grant enforcement: never surface an ungranted internal
		// target repository ID to a scoped caller.
		if access.Scoped() && !access.AllowsRepositoryID(targetRepo) {
			continue
		}
		refs := extractEdgeModuleRefs(edge.DetailsJSON)
		for _, ref := range refs {
			if ref.rawSource != "" {
				setFirst(idx.byRepoAndRawSource, sourceRepo+"\x00"+ref.rawSource, targetRepo)
			}
			if ref.normSource != "" {
				setFirst(idx.byRepoAndNormSource, sourceRepo+"\x00"+ref.normSource, targetRepo)
				recordUnique(idx.byNormSourceUnique, idx.byNormSourceAmbig, ref.normSource, targetRepo)
			}
			if ref.moduleName != "" && ref.filePath != "" {
				setFirst(idx.byRepoAndModuleFile, sourceRepo+"\x00"+ref.filePath+"\x00"+ref.moduleName, targetRepo)
			}
		}
	}
	return idx
}

func (idx resolvedModuleIndex) resolveRow(row terraformcatalog.ModuleDeclarationRow) string {
	if target := idx.byRepoAndNormSource[row.RepoID+"\x00"+row.NormalizedSource]; target != "" {
		return target
	}
	if target := idx.byRepoAndRawSource[row.RepoID+"\x00"+row.Source]; target != "" {
		return target
	}
	if target := idx.byRepoAndModuleFile[row.RepoID+"\x00"+row.RelativePath+"\x00"+row.ModuleName]; target != "" {
		return target
	}
	return ""
}

func (idx resolvedModuleIndex) resolveGroup(repoID, normalizedSource string) string {
	if repoID != "" {
		if target := idx.byRepoAndNormSource[repoID+"\x00"+normalizedSource]; target != "" {
			return target
		}
	}
	if idx.byNormSourceAmbig[normalizedSource] {
		return ""
	}
	return idx.byNormSourceUnique[normalizedSource]
}

type edgeModuleRef struct {
	rawSource  string
	normSource string
	moduleName string
	filePath   string
}

func extractEdgeModuleRefs(detailsJSON []byte) []edgeModuleRef {
	if len(detailsJSON) == 0 {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(detailsJSON, &root); err != nil {
		return nil
	}
	var out []edgeModuleRef
	appendFromDetailsMap(&out, root)
	if previews, ok := root["evidence_preview"].([]any); ok {
		for _, rawPreview := range previews {
			preview, ok := rawPreview.(map[string]any)
			if !ok {
				continue
			}
			if nested, ok := preview["details"].(map[string]any); ok {
				appendFromDetailsMap(&out, nested)
			}
		}
	}
	return out
}

func appendFromDetailsMap(out *[]edgeModuleRef, m map[string]any) {
	if m == nil {
		return
	}
	sourceRef := stringMapVal(m, "source_ref")
	firstPartyRef := stringMapVal(m, "first_party_ref")
	moduleName := stringMapVal(m, "module_name")
	filePath := stringMapVal(m, "file_path")

	if sourceRef == "" && firstPartyRef == "" && moduleName == "" {
		return
	}
	norm := ""
	if sourceRef != "" {
		norm, _, _ = tfcatalogreducer.ClassifyModuleSource(sourceRef)
	}
	if norm == "" && firstPartyRef != "" {
		norm, _, _ = tfcatalogreducer.ClassifyModuleSource(firstPartyRef)
	}
	*out = append(*out, edgeModuleRef{
		rawSource:  sourceRef,
		normSource: norm,
		moduleName: moduleName,
		filePath:   filePath,
	})
	if firstPartyRef != "" && firstPartyRef != norm {
		*out = append(*out, edgeModuleRef{
			rawSource:  firstPartyRef,
			normSource: strings.ToLower(strings.TrimSpace(firstPartyRef)),
			moduleName: moduleName,
			filePath:   filePath,
		})
	}
}

func stringMapVal(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func setFirst(m map[string]string, key, value string) {
	if _, exists := m[key]; !exists {
		m[key] = value
	}
}

func recordUnique(unique map[string]string, ambig map[string]bool, key, value string) {
	if ambig[key] {
		return
	}
	if prev, exists := unique[key]; exists && prev != value {
		delete(unique, key)
		ambig[key] = true
		return
	}
	unique[key] = value
}
