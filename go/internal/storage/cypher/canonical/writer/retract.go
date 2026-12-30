// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

func annotateReconciliationDriftWritePhases(phases []canonicalWritePhase) []canonicalWritePhase {
	for phaseIndex := range phases {
		phase := &phases[phaseIndex]
		if phase.name != "retract" && phase.name != "entity_retract" {
			continue
		}
		for statementIndex := range phase.statements {
			statement := &phase.statements[statementIndex]
			if statement.Operation != sourcecypher.OperationCanonicalRetract {
				continue
			}
			if statement.Parameters == nil {
				statement.Parameters = make(map[string]any)
			}
			statement.Parameters[sourcecypher.StatementMetadataReconciliationDriftKey] = true
		}
	}
	return phases
}

// BuildFullRefreshRetractStatements builds the full-refresh retract and entity
// retract statements CanonicalNodeWriter emits for mat (used by repository
// retirement to stay lockstep with every retractable entity label).
func BuildFullRefreshRetractStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	w := &CanonicalNodeWriter{}
	stmts := w.buildRetractStatements(mat)
	stmts = append(stmts, w.buildEntityRetractStatements(mat)...)
	return stmts
}

func (w *CanonicalNodeWriter) buildRetractStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if mat.FirstGeneration {
		return nil
	}
	if !hasRepositoryScopedRetract(mat) {
		return nil
	}
	if mat.DeltaProjection {
		return w.buildDeltaRetractStatements(mat)
	}

	retractParams := map[string]any{
		"repo_id":       mat.RepoID,
		"generation_id": mat.GenerationID,
	}

	filePaths := make([]string, 0, len(mat.Files))
	for _, f := range mat.Files {
		filePaths = append(filePaths, f.Path)
	}
	filePaths = dedupeStringValues(filePaths)
	directoryPaths := make([]string, 0, len(mat.Directories))
	for _, directory := range mat.Directories {
		directoryPaths = append(directoryPaths, directory.Path)
	}
	directoryPaths = dedupeStringValues(directoryPaths)

	stmts := make([]sourcecypher.Statement, 0, 3)
	fileRetractCypher := node.RetractFilesCypher
	fileRetractParams := retractParams
	// usesUnboundedFileRetract is the single predicate for this selection:
	// len(filePaths) > 0 is its exact negation here (the FirstGeneration,
	// scope, and delta exits above already returned), and the file-less
	// wipe guard reads the same predicate so it can never drift from the
	// shape it protects.
	if !usesUnboundedFileRetract(mat) {
		fileRetractCypher = node.RetractRemovedFilesCypher
		fileRetractParams = map[string]any{
			"repo_id":       mat.RepoID,
			"generation_id": mat.GenerationID,
			"file_paths":    filePaths,
		}
	}
	// Retract stale File nodes from prior generations (or removed files on delta).
	stmts = append(stmts, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     fileRetractCypher,
		Parameters: fileRetractParams,
	})

	if len(filePaths) > 0 {
		for _, cypher := range []string{
			node.RefreshCurrentFileImportEdgesCypher,
			node.RefreshCurrentDirectoryFileEdgesCypher,
		} {
			stmts = append(stmts, buildStringSliceRetractStatements(
				cypher,
				"file_paths",
				filePaths,
				node.RefreshFilePathBatchSize,
			)...)
		}
	}
	stmts = append(stmts, buildEntityContainmentRefreshStatements(mat.Entities, mat.ClassMembers, mat.NestedFuncs)...)
	if directoryParentEdgeRefreshRows := currentDirectoryParentEdgeRefreshRows(mat.Directories); len(directoryParentEdgeRefreshRows) > 0 {
		stmts = append(stmts, buildDirectoryParentEdgeRefreshStatements(
			node.RefreshCurrentDirectoryParentEdgesCypher,
			mat.RepoID,
			directoryParentEdgeRefreshRows,
			node.RefreshFilePathBatchSize,
		)...)
	}

	// unbounded full-refresh directory DETACH DELETE (issue #4232).
	stmts = append(stmts, sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    node.RetractDirectoriesCypher,
		Parameters: map[string]any{
			"repo_id":         mat.RepoID,
			"generation_id":   mat.GenerationID,
			"directory_paths": directoryPaths,
		},
	})

	// Parameter retraction uses file_paths
	if len(filePaths) > 0 {
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    node.RetractParametersCypher,
			Parameters: map[string]any{
				"file_paths":    filePaths,
				"generation_id": mat.GenerationID,
			},
		})
	}

	return stmts
}

func (w *CanonicalNodeWriter) buildEntityRetractStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if mat.FirstGeneration {
		return nil
	}
	if !hasRepositoryScopedRetract(mat) {
		return nil
	}
	if mat.DeltaProjection {
		return buildDeltaEntityRetractStatements(mat)
	}
	labels := node.RetractEntityLabels()
	stmts := make([]sourcecypher.Statement, 0, len(labels))
	for _, label := range labels {
		// Full-refresh entity DETACH DELETE per label (issue #4232).
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    fmt.Sprintf(node.RetractEntityTemplate, label),
			Parameters: map[string]any{
				"repo_id":       mat.RepoID,
				"generation_id": mat.GenerationID,
			},
		})
	}
	return stmts
}

func hasRepositoryScopedRetract(mat canonical.CanonicalMaterialization) bool {
	return strings.TrimSpace(mat.RepoID) != ""
}

// dedupeStringValues preserves first-seen order so retract chunking stays
// deterministic while positive UNWIND cleanups avoid duplicate deletes.
func dedupeStringValues(values []string) []string {
	if len(values) == 0 {
		return values
	}
	seen := make(map[string]struct{}, len(values))
	deduped := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		deduped = append(deduped, value)
	}
	return deduped
}

func buildStringSliceRetractStatements(cypher string, paramName string, values []string, batchSize int) []sourcecypher.Statement {
	if len(values) == 0 {
		return nil
	}
	if batchSize <= 0 {
		batchSize = len(values)
	}
	stmts := make([]sourcecypher.Statement, 0, (len(values)+batchSize-1)/batchSize)
	for start := 0; start < len(values); start += batchSize {
		end := start + batchSize
		if end > len(values) {
			end = len(values)
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    cypher,
			Parameters: map[string]any{
				paramName: append([]string(nil), values[start:end]...),
			},
		})
	}
	return stmts
}

func buildEntityContainmentRefreshStatements(
	entities []canonical.EntityRow,
	classMembers []canonical.ClassMemberRow,
	nestedFuncs []canonical.NestedFunctionRow,
) []sourcecypher.Statement {
	parentChildIDs := make(map[string]map[string]struct{})
	parentLabels := make(map[string]string)
	classIDsByFileName := make(map[string][]string)
	functionIDsByFileName := make(map[string][]string)
	functionIDsByFileNameLine := make(map[string][]string)

	for _, entity := range entities {
		if entity.EntityID == "" {
			continue
		}
		switch entity.Label {
		case "Class":
			parentChildIDs[entity.EntityID] = make(map[string]struct{})
			parentLabels[entity.EntityID] = entity.Label
			classIDsByFileName[fileNameKey(entity.FilePath, entity.EntityName)] = append(
				classIDsByFileName[fileNameKey(entity.FilePath, entity.EntityName)],
				entity.EntityID,
			)
		case "Function":
			parentChildIDs[entity.EntityID] = make(map[string]struct{})
			parentLabels[entity.EntityID] = entity.Label
			functionIDsByFileName[fileNameKey(entity.FilePath, entity.EntityName)] = append(
				functionIDsByFileName[fileNameKey(entity.FilePath, entity.EntityName)],
				entity.EntityID,
			)
			functionIDsByFileNameLine[fileNameLineKey(entity.FilePath, entity.EntityName, entity.StartLine)] = append(
				functionIDsByFileNameLine[fileNameLineKey(entity.FilePath, entity.EntityName, entity.StartLine)],
				entity.EntityID,
			)
		}
	}

	for _, classMember := range classMembers {
		childIDs := functionIDsByFileNameLine[fileNameLineKey(classMember.FilePath, classMember.FunctionName, classMember.FunctionLine)]
		if len(childIDs) == 0 {
			continue
		}
		for _, parentID := range classIDsByFileName[fileNameKey(classMember.FilePath, classMember.ClassName)] {
			for _, childID := range childIDs {
				parentChildIDs[parentID][childID] = struct{}{}
			}
		}
	}

	for _, nestedFunc := range nestedFuncs {
		childIDs := functionIDsByFileNameLine[fileNameLineKey(nestedFunc.FilePath, nestedFunc.InnerName, nestedFunc.InnerLine)]
		if len(childIDs) == 0 {
			continue
		}
		for _, parentID := range functionIDsByFileName[fileNameKey(nestedFunc.FilePath, nestedFunc.OuterName)] {
			for _, childID := range childIDs {
				parentChildIDs[parentID][childID] = struct{}{}
			}
		}
	}

	if len(parentChildIDs) == 0 {
		return nil
	}
	parentIDs := make([]string, 0, len(parentChildIDs))
	for parentID := range parentChildIDs {
		parentIDs = append(parentIDs, parentID)
	}
	sort.Strings(parentIDs)

	rowsByLabel := make(map[string][]map[string]any, 2)
	for _, parentID := range parentIDs {
		childIDs := make([]string, 0, len(parentChildIDs[parentID]))
		for childID := range parentChildIDs[parentID] {
			childIDs = append(childIDs, childID)
		}
		sort.Strings(childIDs)
		label := parentLabels[parentID]
		rowsByLabel[label] = append(rowsByLabel[label], map[string]any{
			"parent_entity_id": parentID,
			"child_entity_ids": childIDs,
		})
	}

	labels := make([]string, 0, len(rowsByLabel))
	for label := range rowsByLabel {
		if label != "" {
			labels = append(labels, label)
		}
	}
	sort.Strings(labels)

	stmts := make([]sourcecypher.Statement, 0, len(parentIDs))
	for _, label := range labels {
		stmts = append(
			stmts,
			buildBatchedRetractStatements(
				fmt.Sprintf(node.RefreshCurrentEntityContainmentEdgesTemplate, label),
				rowsByLabel[label],
				node.RefreshEntityContainmentBatchSize,
			)...,
		)
	}
	return stmts
}

func fileNameKey(filePath, name string) string {
	return filePath + "\x00" + name
}

func fileNameLineKey(filePath, name string, line int) string {
	return fmt.Sprintf("%s\x00%s\x00%d", filePath, name, line)
}

// --- Phase B: Repository ---

// isRepositoryPathCleanupEntry reports whether a write-count entry belongs to
// the path-conflict retirement statement, in either its attributed or its
// bare shape (the bare shape is what the graph backend-targeted writers emit, #8173).
// It matches on the Cypher text, which no executor rewrites; the summary
// metadata key is stripped before the Bolt seam on the phase-group path
// (phase/group SanitizeStatement).
func isRepositoryPathCleanupEntry(entry sourcecypher.WriteCountEntry) bool {
	return entry.Cypher == node.RepositoryPathCleanupCypher ||
		entry.Cypher == node.RepositoryPathCleanupBareCypher
}

// captureRepositoryRetirement stashes a filtered write-count collector for
// the statements about to execute when they include the path-conflict
// retirement, and returns ctx unchanged (and a nil collector) otherwise, so
// first-generation and delta writes pay nothing. The collector forwards
// every entry to any collector the caller already stashed.
func captureRepositoryRetirement(ctx context.Context, statements []sourcecypher.Statement) (context.Context, *sourcecypher.WriteCountsCollector) {
	for _, stmt := range statements {
		if stmt.Cypher != node.RepositoryPathCleanupCypher &&
			stmt.Cypher != node.RepositoryPathCleanupBareCypher {
			continue
		}
		collector := sourcecypher.NewFilteredWriteCountsCollector(sourcecypher.WriteCountsCollectorFromContext(ctx), isRepositoryPathCleanupEntry)
		return sourcecypher.WithWriteCountsCollector(ctx, collector), collector
	}
	return ctx, nil
}
