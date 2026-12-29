// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const BatchCanonicalShellExecUpsertCypher = `UNWIND $rows AS row
MATCH (source:Function {uid: row.source_entity_id})
MERGE (target:ShellCommand {uid: row.target_entity_id})
ON CREATE SET target.evidence_source = row.evidence_source
SET target.type = 'shell_command',
    target.name = row.name,
    target.repo_id = row.repo_id,
    target.path = row.source_path,
    target.line_number = row.line_number,
    target.api = row.api,
    target.language = row.language
MERGE (source)-[rel:EXECUTES_SHELL]->(target)
SET rel.confidence = 0.95,
    rel.reason = 'Parser command-call evidence resolved a shell execution edge',
    rel.evidence_source = row.evidence_source`

const RetractShellExecEdgesCypher = `UNWIND $repo_ids AS repo_id
MATCH (target:ShellCommand {repo_id: repo_id})
MATCH ()-[rel:EXECUTES_SHELL]->(target)
WHERE rel.evidence_source = $evidence_source
DELETE rel`

const retractShellExecEdgesByFileCypher = `UNWIND $file_paths AS file_path
MATCH (target:ShellCommand {path: file_path})
MATCH ()-[rel:EXECUTES_SHELL]->(target)
WHERE rel.evidence_source = $evidence_source
DELETE rel`

// cleanupOrphanShellCommandsByRepoCypher deletes in-scope ShellCommand nodes
// that have no remaining relationships after the EXECUTES_SHELL edge retract.
// Anchored on the shell_command_repo_id index; plain DELETE (never DETACH
// DELETE) guards against deleting a node that concurrently gained an edge.
const cleanupOrphanShellCommandsByRepoCypher = `UNWIND $repo_ids AS repo_id
MATCH (target:ShellCommand {repo_id: repo_id})
WHERE target.evidence_source = $evidence_source
  AND NOT EXISTS { MATCH (target)-[]-() }
DELETE target`

// cleanupOrphanShellCommandsByFileCypher is the delta-projection counterpart,
// anchored on the shell_command_path index.
const cleanupOrphanShellCommandsByFileCypher = `UNWIND $file_paths AS file_path
MATCH (target:ShellCommand {path: file_path})
WHERE target.evidence_source = $evidence_source
  AND NOT EXISTS { MATCH (target)-[]-() }
DELETE target`

func buildShellExecRowMap(
	payload map[string]any,
	evidenceSource string,
) (string, map[string]any, bool) {
	sourceEntityID := sourcecypher.PayloadString(payload, "source_entity_id")
	targetEntityID := sourcecypher.PayloadString(payload, "target_entity_id")
	repoID := sourcecypher.PayloadString(payload, "repo_id")
	sourcePath := sourcecypher.PayloadString(payload, "source_path")
	if sourceEntityID == "" || targetEntityID == "" || repoID == "" || sourcePath == "" {
		return "", nil, false
	}
	return BatchCanonicalShellExecUpsertCypher, map[string]any{
		"source_entity_id":  sourceEntityID,
		"target_entity_id":  targetEntityID,
		"repo_id":           repoID,
		"source_path":       sourcePath,
		"name":              "command execution",
		"line_number":       sourcecypher.PayloadInt(payload, "line_number"),
		"api":               sourcecypher.PayloadString(payload, "api"),
		"language":          sourcecypher.PayloadString(payload, "language"),
		"relationship_type": sourcecypher.PayloadString(payload, "relationship_type"),
		"evidence_source":   evidenceSource,
	}, true
}

// BuildRetractShellExecEdges builds shell execution edge retraction for repos.
func BuildRetractShellExecEdges(repoIDs []string, evidenceSource string) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractShellExecEdgesCypher,
		Parameters: map[string]any{
			"repo_ids":        repoIDs,
			"evidence_source": evidenceSource,
		},
	}
}

// BuildRetractShellExecEdgesByFilePath builds shell execution edge retraction
// for repo-qualified source file paths.
func BuildRetractShellExecEdgesByFilePath(filePaths []string, evidenceSource string) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    retractShellExecEdgesByFileCypher,
		Parameters: map[string]any{
			"file_paths":      filePaths,
			"evidence_source": evidenceSource,
		},
	}
}

// retractShellExecEdges deletes shell-exec edges for repoIDs, then deletes any
// now-disconnected ShellCommand nodes owned by evidenceSource in those repos.
func (w *EdgeWriter) retractShellExecEdges(ctx context.Context, repoIDs []string, evidenceSource string) error {
	if err := w.executor.Execute(ctx, BuildRetractShellExecEdges(repoIDs, evidenceSource)); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    cleanupOrphanShellCommandsByRepoCypher,
		Parameters: map[string]any{
			"repo_ids":        repoIDs,
			"evidence_source": evidenceSource,
		},
	}
	if err := w.executor.Execute(ctx, stmt); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}

// retractShellExecEdgesByFilePath deletes shell-exec edges for filePaths,
// then deletes any now-disconnected ShellCommand nodes owned by evidenceSource
// on those paths.
func (w *EdgeWriter) retractShellExecEdgesByFilePath(ctx context.Context, filePaths []string, evidenceSource string) error {
	if err := w.executor.Execute(ctx, BuildRetractShellExecEdgesByFilePath(filePaths, evidenceSource)); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    cleanupOrphanShellCommandsByFileCypher,
		Parameters: map[string]any{
			"file_paths":      filePaths,
			"evidence_source": evidenceSource,
		},
	}
	if err := w.executor.Execute(ctx, stmt); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}
