// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (w *CanonicalNodeWriter) buildRepositoryStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if mat.Repository == nil {
		return nil
	}
	r := mat.Repository
	params := map[string]any{
		"repo_id":       r.RepoID,
		"name":          r.Name,
		"path":          r.Path,
		"local_path":    r.LocalPath,
		"remote_url":    r.RemoteURL,
		"repo_slug":     r.RepoSlug,
		"has_remote":    r.HasRemote,
		"scope_id":      mat.ScopeID,
		"generation_id": mat.GenerationID,
	}
	// normalized_remote_url is the canonical HTTPS form URL bridges match
	// on. nil removes the property when the remote goes away, so a
	// re-projection never leaves a stale value behind.
	params["normalized_remote_url"] = nil
	if normalized := repositoryidentity.NormalizeRemoteURL(r.RemoteURL); normalized != "" {
		params["normalized_remote_url"] = normalized
	}
	return []sourcecypher.Statement{{
		Operation:  sourcecypher.OperationCanonicalUpsert,
		Cypher:     node.RepositoryUpsertCypher,
		Parameters: params,
	}}
}

// buildRepositoryCleanupStatements retires a DIFFERENT-id Repository that
// still holds this repository's path (a re-keyed or moved repository). It
// never deletes the Repository node it is about to re-MERGE: that node carries
// edges owned by other writers (reducer DEFINES, EXPOSES_ENDPOINT,
// DEPLOYMENT_SOURCE, typed repository relationships, codeowners, submodule
// pins, provenance), and a retry of the same generation is not followed by a
// re-run of those writers, so deleting it lost them for good (#7285). The
// upsert that follows is MERGE + SET over the projector-owned properties, and
// stale projector-owned CONTAINS / REPO_CONTAINS targets are removed by the
// retract phase.
func (w *CanonicalNodeWriter) buildRepositoryCleanupStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if mat.Repository == nil {
		return nil
	}
	if mat.FirstGeneration {
		return nil
	}
	if mat.DeltaProjection {
		return nil
	}
	r := mat.Repository
	cleanupCypher := node.RepositoryPathCleanupCypher
	// Each statement carries its own parameter map: executors must be
	// free to annotate one statement's params without touching its
	// siblings.
	params := func(summary string) map[string]any {
		return map[string]any{
			"repo_id":                                r.RepoID,
			"path":                                   r.Path,
			sourcecypher.StatementMetadataSummaryKey: summary,
		}
	}
	const pathConflictSummary = "repository_cleanup lookup=path_conflict"
	// T4 retirement cascade (issue #5385): the owned-label deletes run
	// before the path-conflict retirement deletes the retired Repository
	// (after which its r.id is unrecoverable). The cascade shape is
	// backend-independent, so the bare opt-out changes only the tail.
	return []sourcecypher.Statement{
		{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     node.RepositoryRetirementWorkloadCascadeCypher,
			Parameters: params(pathConflictSummary + " cascade=Workload"),
		},
		{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     node.RepositoryRetirementWorkloadInstanceCascadeCypher,
			Parameters: params(pathConflictSummary + " cascade=WorkloadInstance"),
		},
		{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     node.RepositoryRetirementEndpointCascadeCypher,
			Parameters: params(pathConflictSummary + " cascade=Endpoint"),
		},
		{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     cleanupCypher,
			Parameters: params(pathConflictSummary),
		},
	}
}

// --- Phase C: Directory node + edge Cypher builders ---

// directoryRowParams builds the UNWIND row params for a directory, shared by the
// node and edge statement builders so both phases agree on the key fields.
func directoryRowParams(d canonical.DirectoryRow, mat canonical.CanonicalMaterialization) map[string]any {
	return map[string]any{
		"path":          d.Path,
		"name":          d.Name,
		"parent_path":   d.ParentPath,
		"depth":         d.Depth,
		"repo_id":       d.RepoID,
		"scope_id":      mat.ScopeID,
		"generation_id": mat.GenerationID,
	}
}

// buildDirectoryNodeStatements MERGEs every Directory node by path with no MATCH,
// so the batch carries no cross-row parent-visibility dependency. The parent
// CONTAINS edges are written separately by buildDirectoryEdgeStatements in a
// later phase, after these nodes commit (see canonical_node_cypher.go).
func (w *CanonicalNodeWriter) buildDirectoryNodeStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if len(mat.Directories) == 0 {
		return nil
	}

	rows := make([]map[string]any, len(mat.Directories))
	for i, d := range mat.Directories {
		rows[i] = directoryRowParams(d, mat)
	}
	return sourcecypher.BuildBatchedStatements(node.DirectoryNodeCypher, rows, w.batchSize)
}

// buildDirectoryEdgeStatements wires each Directory to its parent: the
// Repository for depth-0 directories, the parent Directory for depth-N. Both
// endpoints are MATCH'd (not MERGE'd), so this phase MUST run after the
// directory node phase commits. Depth ordering is preserved for stable batching
// but is no longer required for correctness, since every endpoint already exists
// by the time this phase runs.
func (w *CanonicalNodeWriter) buildDirectoryEdgeStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if len(mat.Directories) == 0 {
		return nil
	}

	// Group by depth, sorted ascending, for deterministic batch ordering.
	byDepth := map[int][]canonical.DirectoryRow{}
	for _, d := range mat.Directories {
		byDepth[d.Depth] = append(byDepth[d.Depth], d)
	}

	depths := make([]int, 0, len(byDepth))
	for d := range byDepth {
		depths = append(depths, d)
	}
	sort.Ints(depths)

	var stmts []sourcecypher.Statement
	for _, depth := range depths {
		dirs := byDepth[depth]
		rows := make([]map[string]any, len(dirs))
		for i, d := range dirs {
			rows[i] = directoryRowParams(d, mat)
		}

		cypher := node.DirectoryDepthNEdgeCypher
		if depth == 0 {
			cypher = node.DirectoryDepth0EdgeCypher
		}

		stmts = append(stmts, sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)...)
	}
	return stmts
}

// --- Phase D: Files ---

func (w *CanonicalNodeWriter) buildFileStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	if len(mat.Files) == 0 {
		// Issue #7671: a repository generation writing zero File statements
		// succeeds without a single File node. Terraform/package-only
		// generations legitimately land here, so debug-log every empty files
		// phase for correlation — but warn when the generation carries a
		// repository identity, which is the silent-success shape: file facts
		// present upstream, no File rows downstream, no error anywhere. This
		// adds no Cypher and no statement: statement shape, phase order, and
		// write cardinality are unchanged.
		if mat.Repository != nil {
			slog.Warn("canonical files phase empty for repository generation; no File nodes will be written",
				"scope_id", mat.ScopeID,
				"repo_id", mat.RepoID,
				"generation_id", mat.GenerationID,
				"directory_count", len(mat.Directories),
				"entity_count", len(mat.Entities),
			)
		} else {
			slog.Debug("canonical files phase empty; no File nodes will be written",
				"scope_id", mat.ScopeID,
				"generation_id", mat.GenerationID,
			)
		}
		return nil
	}

	nestedRows := make([]map[string]any, 0, len(mat.Files))
	rootRows := make([]map[string]any, 0)
	for _, f := range mat.Files {
		row := map[string]any{
			"uid":           f.RepoID + ":" + f.RelativePath,
			"path":          f.Path,
			"name":          f.Name,
			"relative_path": f.RelativePath,
			"language":      f.Language,
			"repo_id":       f.RepoID,
			"dir_path":      f.DirPath,
			"scope_id":      mat.ScopeID,
			"generation_id": mat.GenerationID,
		}
		if canonicalNodeFileRowIsRepositoryRoot(f) {
			rootRows = append(rootRows, row)
			continue
		}
		nestedRows = append(nestedRows, row)
	}

	var stmts []sourcecypher.Statement
	batchSize := w.batchSize
	if w.fileBatchSize > 0 {
		batchSize = w.fileBatchSize
	}
	nestedCyphers := []string{
		node.FileUpdateExistingCypher,
		node.FileCreateMissingCypher,
	}
	rootCyphers := []string{
		node.RootFileUpdateExistingCypher,
		node.RootFileCreateMissingCypher,
	}
	if mat.FirstGeneration {
		nestedCyphers = []string{node.FileFirstGenerationMergeCypher}
		rootCyphers = []string{node.RootFileFirstGenerationMergeCypher}
	}
	stmts = append(stmts, w.buildFileStatementsForRows(nestedRows, batchSize, nestedCyphers)...)
	stmts = append(stmts, w.buildFileStatementsForRows(rootRows, batchSize, rootCyphers)...)
	return stmts
}

func canonicalNodeFileRowIsRepositoryRoot(file canonical.FileRow) bool {
	return strings.TrimSpace(file.RelativePath) != "" && !strings.Contains(file.RelativePath, "/")
}

func (w *CanonicalNodeWriter) buildFileStatementsForRows(rows []map[string]any, batchSize int, cyphers []string) []sourcecypher.Statement {
	var stmts []sourcecypher.Statement
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batchRows := rows[start:end]
		summary := fmt.Sprintf(
			"phase=files rows=%d first_path=%v last_path=%v",
			len(batchRows),
			batchRows[0]["path"],
			batchRows[len(batchRows)-1]["path"],
		)
		for _, cypher := range cyphers {
			stmts = append(stmts, sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalUpsert,
				Cypher:    cypher,
				Parameters: map[string]any{
					"rows":                                   batchRows,
					sourcecypher.StatementMetadataPhaseKey:   sourcecypher.CanonicalPhaseFiles,
					sourcecypher.StatementMetadataSummaryKey: summary,
				},
			})
		}
	}
	return stmts
}

// --- Phase G: Structural edges ---

func (w *CanonicalNodeWriter) buildStructuralEdgeStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	var stmts []sourcecypher.Statement

	// Atlantis MANAGES (project -> Terraform Directory) and DEPENDS_ON
	// (project -> project) edges, derived from the AtlantisProject node
	// properties written earlier this phase. No-op for non-Atlantis repos.
	stmts = append(stmts, atlantisEdgeStatements(mat)...)

	// Flux Kustomization RECONCILES_FROM (spec.sourceRef -> resolved
	// GitRepository/OCIRepository/Bucket source CR) edges, derived from the
	// FluxKustomization / FluxGitRepository / FluxOCIRepository / FluxBucket
	// node properties written earlier this phase (issue #5360 PR B). No-op for
	// non-Flux repos.
	stmts = append(stmts, sourcecypher.FluxReconcilesFromEdgeStatements(mat)...)

	// GitLab CI DEFINES_JOB (pipeline -> job) and NEEDS (job -> job) edges,
	// derived from the GitlabPipeline / GitlabJob node properties written
	// earlier this phase. No-op for non-GitLab repos.
	stmts = append(stmts, gitlabEdgeStatements(mat)...)

	// Helm template-value REFERENCES (usage -> values.yaml definition) edges,
	// derived from the HelmTemplateValueUsage / HelmValueDefinition nodes written
	// earlier this phase. No-op for repos with no Helm charts.
	stmts = append(stmts, helmTemplateValueEdgeStatements(mat)...)

	// Static IaC structural edges: ArgoCD DEPLOYS_FROM / DISCOVERS_CONFIG_IN,
	// Helm READS_CONFIG_FROM / DEPENDS_ON, and KustomizeOverlay MANAGES K8sResource.
	stmts = append(stmts, wrapNodeEdgeParts(node.ArgoCDEdgeParts(mat))...)
	stmts = append(stmts, wrapNodeEdgeParts(node.HelmChartEdgeParts(mat))...)
	stmts = append(stmts, wrapNodeEdgeParts(node.KustomizeResourceEdgeParts(mat))...)

	// IMPORTS edges, in the shared Module lock order; see
	// canonicalImportEdgeRows.
	if rows := canonicalImportEdgeRows(mat); len(rows) > 0 {
		stmts = append(stmts, sourcecypher.BuildBatchedStatements(canonicalNodeImportEdgeCypher, rows, w.batchSize)...)
	}

	// HAS_PARAMETER edges
	if len(mat.Parameters) > 0 {
		rows := make([]map[string]any, len(mat.Parameters))
		for i, p := range mat.Parameters {
			rows[i] = map[string]any{
				"func_name":     p.FunctionName,
				"file_path":     p.FilePath,
				"func_line":     p.FunctionLine,
				"param_name":    p.ParamName,
				"generation_id": mat.GenerationID,
			}
		}
		stmts = append(stmts, sourcecypher.BuildBatchedStatements(node.HasParameterEdgeCypher, rows, w.batchSize)...)
	}

	// Class CONTAINS Function edges
	if len(mat.ClassMembers) > 0 {
		rows := make([]map[string]any, len(mat.ClassMembers))
		for i, cm := range mat.ClassMembers {
			rows[i] = map[string]any{
				"class_name":    cm.ClassName,
				"func_name":     cm.FunctionName,
				"file_path":     cm.FilePath,
				"func_line":     cm.FunctionLine,
				"generation_id": mat.GenerationID,
			}
		}
		stmts = append(stmts, sourcecypher.BuildBatchedStatements(node.ClassContainsFuncEdgeCypher, rows, w.batchSize)...)
	}

	// Nested Function CONTAINS edges
	if len(mat.NestedFuncs) > 0 {
		rows := make([]map[string]any, len(mat.NestedFuncs))
		for i, nf := range mat.NestedFuncs {
			rows[i] = map[string]any{
				"outer_name":    nf.OuterName,
				"inner_name":    nf.InnerName,
				"file_path":     nf.FilePath,
				"inner_line":    nf.InnerLine,
				"generation_id": mat.GenerationID,
			}
		}
		stmts = append(stmts, sourcecypher.BuildBatchedStatements(node.NestedFuncEdgeCypher, rows, w.batchSize)...)
	}

	return stmts
}

// --- Batch statement building ---

func buildBatchedRetractStatements(cypher string, rows []map[string]any, batchSize int) []sourcecypher.Statement {
	if len(rows) == 0 {
		return nil
	}
	if batchSize <= 0 {
		batchSize = len(rows)
	}
	stmts := make([]sourcecypher.Statement, 0, (len(rows)+batchSize-1)/batchSize)
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  sourcecypher.OperationCanonicalRetract,
			Cypher:     cypher,
			Parameters: map[string]any{"rows": rows[start:end]},
		})
	}
	return stmts
}

// --- Telemetry helpers ---

// logFirstGenerationRetractSkip notes that no retract phase runs for a
// first generation. Extracted from Write to keep that function under the
// funlen cap; the log line is unchanged.
func logFirstGenerationRetractSkip(mat canonical.CanonicalMaterialization) {
	slog.Info(
		"canonical retract skipped for first generation",
		"scope_id", mat.ScopeID,
		"repo_id", mat.RepoID,
		"generation_id", mat.GenerationID,
	)
}

func (w *CanonicalNodeWriter) recordAtomicWrite(ctx context.Context, mode string, seconds float64, _ canonical.CanonicalMaterialization) {
	if w.instruments == nil {
		return
	}
	attrs := metric.WithAttributes(telemetry.AttrWritePhase(mode))
	if w.instruments.CanonicalAtomicWrites != nil {
		w.instruments.CanonicalAtomicWrites.Add(ctx, 1, attrs)
	}
	if w.instruments.CanonicalWriteDuration != nil {
		w.instruments.CanonicalWriteDuration.Record(ctx, seconds, attrs)
	}
}

func (w *CanonicalNodeWriter) recordAtomicFallback(ctx context.Context) {
	if w.instruments == nil || w.instruments.CanonicalAtomicFallbacks == nil {
		return
	}
	w.instruments.CanonicalAtomicFallbacks.Add(ctx, 1)
}

// dropOversizedIndexKeys removes rows whose indexed key exceeds
// canonical.MaxIndexedKeyBytes, and reports each skipped node with one WARN
// line and one eshu_dp_graph_oversized_index_keys_skipped_total increment.
// It returns the reduced materialization and the number of skipped nodes.
func (w *CanonicalNodeWriter) dropOversizedIndexKeys(
	ctx context.Context,
	mat canonical.CanonicalMaterialization,
) (canonical.CanonicalMaterialization, int) {
	mat, dropped := canonical.DropOversizedIndexKeys(mat)
	for _, d := range dropped {
		slog.WarnContext(
			ctx, "canonical row skipped: indexed value exceeds key size limit",
			"scope_id", mat.ScopeID,
			"repo_id", mat.RepoID,
			"generation_id", mat.GenerationID,
			"node_label", d.Label,
			"property", d.Property,
			"key_bytes", d.KeyBytes,
			"limit_bytes", canonical.MaxIndexedKeyBytes,
			"entity_id", d.EntityID,
			"file_path", d.FilePath,
			"value_prefix", d.ValuePrefix,
		)
		if w.instruments != nil && w.instruments.GraphOversizedIndexKeysSkipped != nil {
			w.instruments.GraphOversizedIndexKeysSkipped.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrNodeLabel(d.Label),
				telemetry.AttrProperty(d.Property),
			))
		}
	}
	return mat, len(dropped)
}
