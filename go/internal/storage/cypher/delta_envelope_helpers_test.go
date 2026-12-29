// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

// Test-only envelope builders for Cypher delta-overlay storage regressions.
// Narrowed scope: these helpers construct minimal facts.Envelope fixtures for
// canonical relative paths and do not replicate the retired in-tree collector's
// full FileFactEnvelope normalization (fingerprint wall-clock collapse,
// PayloadString language fallback, symlink canonicalization, isDependency, or
// optional content/entity metadata fields). Full collector envelope behavior is
// owned and tested by eshu-hq/eshu-collector-git.

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func testDeltaFactEnvelope(
	factKind, scopeID, generationID string,
	observedAt time.Time,
	factKey string,
	payload map[string]any,
	sourceURI string,
) facts.Envelope {
	return facts.Envelope{
		FactID: facts.StableID(
			"GoGitCollectorFact",
			map[string]any{
				"fact_key":      factKey,
				"fact_kind":     factKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
			},
		),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    factKey,
		CollectorKind:    "git",
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem:   "git",
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        factKey,
			SourceURI:      sourceURI,
			SourceRecordID: factKey,
		},
	}
}

func testDeltaRepositoryFactEnvelope(
	repoPath string,
	repo repositoryidentity.Metadata,
	sourceRunID, scopeID, generationID string,
	observedAt time.Time,
	parsedFileCount int,
	defaultBranch string,
	delta bool,
	deltaRelativePaths, deltaDeletedRelativePaths []string,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":          repo.ID,
		"graph_kind":        "repository",
		"name":              repo.Name,
		"repo_id":           repo.ID,
		"parsed_file_count": fmt.Sprintf("%d", parsedFileCount),
		"is_dependency":     false,
	}
	if repo.RepoSlug != "" {
		payload["repo_slug"] = repo.RepoSlug
	}
	if repo.RemoteURL != "" {
		payload["remote_url"] = repo.RemoteURL
	}
	if repo.LocalPath != "" {
		payload["local_path"] = repo.LocalPath
	}
	if defaultBranch != "" {
		payload["default_branch"] = defaultBranch
	}
	if delta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = append([]string(nil), deltaRelativePaths...)
		payload["delta_deleted_relative_paths"] = append([]string(nil), deltaDeletedRelativePaths...)
	}
	if strings.TrimSpace(sourceRunID) != "" {
		payload["source_run_id"] = sourceRunID
	}
	return testDeltaFactEnvelope("repository", scopeID, generationID, observedAt, "repository:"+repo.ID, payload, repoPath)
}

func testDeltaFileFacts(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	rel, body, entity string,
) []facts.Envelope {
	filePath := repoPath + "/" + rel
	entityID := "fn-" + generationID + "-" + entity
	return []facts.Envelope{
		testDeltaFactEnvelope("file", scopeID, generationID, observedAt, "file:"+repoID+":"+rel, map[string]any{
			"graph_id":         repoID + ":" + rel,
			"graph_kind":       "file",
			"repo_id":          repoID,
			"relative_path":    rel,
			"language":         "go",
			"parsed_file_data": map[string]any{"path": filePath, "language": "go"},
			"is_dependency":    false,
		}, filePath),
		testDeltaFactEnvelope("content", scopeID, generationID, observedAt, "content:"+repoID+":"+rel, map[string]any{
			"content_path":   rel,
			"content_body":   body,
			"content_digest": "d-" + generationID + "-" + rel,
			"repo_id":        repoID,
			"language":       "go",
		}, filepath.Join(repoPath, filepath.FromSlash(rel))),
		testDeltaFactEnvelope("content_entity", scopeID, generationID, observedAt, "content_entity:"+entityID, map[string]any{
			"graph_id":      entityID,
			"graph_kind":    "content_entity",
			"entity_id":     entityID,
			"repo_id":       repoID,
			"relative_path": rel,
			"entity_type":   "Function",
			"entity_name":   entity,
			"start_line":    2,
			"end_line":      2,
			"language":      "go",
			"source_cache":  "",
			"indexed_at":    observedAt.UTC().Format(time.RFC3339Nano),
		}, filepath.Join(repoPath, filepath.FromSlash(rel))),
	}
}
