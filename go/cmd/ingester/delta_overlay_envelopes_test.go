// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

// Test-only envelope builders for projector delta-overlay regressions.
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

type overlayContentFile struct {
	relativePath string
	body         string
	digest       string
	language     string
	commitSHA    string
}

type overlayContentEntity struct {
	entityID     string
	relativePath string
	entityType   string
	entityName   string
	startLine    int
	endLine      int
	language     string
	indexedAt    time.Time
}

func overlayFactEnvelope(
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

func overlayRepositoryFactEnvelope(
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
	return overlayFactEnvelope("repository", scopeID, generationID, observedAt, "repository:"+repo.ID, payload, repoPath)
}

func overlayFileFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	fileData map[string]any,
) facts.Envelope {
	filePath, _ := fileData["path"].(string)
	relativePath := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(filePath, repoPath)), "/")
	payload := map[string]any{
		"graph_id":         repoID + ":" + relativePath,
		"graph_kind":       "file",
		"repo_id":          repoID,
		"relative_path":    relativePath,
		"parsed_file_data": fileData,
		"is_dependency":    false,
	}
	if lang, _ := fileData["language"].(string); lang != "" {
		payload["language"] = lang
	}
	return overlayFactEnvelope("file", scopeID, generationID, observedAt, "file:"+repoID+":"+relativePath, payload, filePath)
}

func overlayContentFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap overlayContentFile,
) facts.Envelope {
	payload := map[string]any{
		"content_path":   snap.relativePath,
		"content_body":   snap.body,
		"content_digest": snap.digest,
		"repo_id":        repoID,
	}
	if snap.language != "" {
		payload["language"] = snap.language
	}
	if snap.commitSHA != "" {
		payload["commit_sha"] = snap.commitSHA
	}
	return overlayFactEnvelope(
		"content",
		scopeID,
		generationID,
		observedAt,
		"content:"+repoID+":"+snap.relativePath,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}

func overlayContentEntityFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap overlayContentEntity,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":      snap.entityID,
		"graph_kind":    "content_entity",
		"entity_id":     snap.entityID,
		"repo_id":       repoID,
		"relative_path": snap.relativePath,
		"entity_type":   snap.entityType,
		"entity_name":   snap.entityName,
		"start_line":    snap.startLine,
		"end_line":      snap.endLine,
		"language":      snap.language,
		"source_cache":  "",
		"indexed_at":    snap.indexedAt.UTC().Format(time.RFC3339Nano),
	}
	return overlayFactEnvelope(
		"content_entity",
		scopeID,
		generationID,
		observedAt,
		"content_entity:"+snap.entityID,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}
