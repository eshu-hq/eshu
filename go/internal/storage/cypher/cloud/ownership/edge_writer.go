// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"sort"
	"strings"

	reducerownership "github.com/eshu-hq/eshu/go/internal/contract/model/ownership"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// EvidenceSource stamps derived cloud-resource ownership edges written by
	// DomainCloudResourceOwnershipCorrelation (#12462).
	EvidenceSource = "reducer/cloud-resource-ownership"

	// SourceConfidenceDerived marks DERIVED_OWNED_BY edges so exact-only
	// readers can fence derived provenance explicitly.
	SourceConfidenceDerived = "derived"

	// ProvenanceTierDerivedOwnership marks the provenance tier on
	// DERIVED_OWNED_BY relationships.
	ProvenanceTierDerivedOwnership = "derived_ownership"

	// SourceLabelCloudResource selects the :CloudResource -> :Repository upsert.
	SourceLabelCloudResource = "CloudResource"

	// SourceLabelOCIRegistryRepository selects the :OciRegistryRepository ->
	// :Repository mirror upsert.
	SourceLabelOCIRegistryRepository = "OciRegistryRepository"

	canonicalPhaseDerivedOwnership = "cloud_resource_derived_ownership"
)

var validSourceLabels = map[string]struct{}{
	SourceLabelCloudResource:         {},
	SourceLabelOCIRegistryRepository: {},
}

var validMatchBases = map[string]struct{}{
	"workflow_ecr_build_push_target": {},
	"oci_repo_exact_built_from":      {},
	"lambda_image_exact_built_from":  {},
	"lambda_ecr_image_repo_owner":    {},
	"workflow_lambda_deploy_target":  {},
	"iac_resource_declaration_exact": {},
	"gitops_workload_image_bridge":   {},
}

// EdgeWriter persists and retracts derived DERIVED_OWNED_BY relationships for
// CloudResource and OciRegistryRepository endpoints.
type EdgeWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
}

// NewDerivedOwnershipEdgeWriter constructs an EdgeWriter backed by executor
// and an optional graph reader for pre-write endpoint checks and retract
// counts.
func NewDerivedOwnershipEdgeWriter(
	executor sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
) *EdgeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &EdgeWriter{
		executor:  executor,
		reader:    reader,
		batchSize: batchSize,
	}
}

// WriteDerivedOwnershipEdges validates, deduplicates, filters against existing
// endpoints (when a reader is wired), and upserts DERIVED_OWNED_BY edges.
// Missing endpoints are counted per (resource_type, match_basis) in
// DerivedOwnershipWriteResult.MissingByKey and never counted as admitted.
func (w *EdgeWriter) WriteDerivedOwnershipEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) (reducerownership.DerivedOwnershipWriteResult, error) {
	if len(rows) == 0 {
		return reducerownership.DerivedOwnershipWriteResult{}, nil
	}
	if w.executor == nil {
		return reducerownership.DerivedOwnershipWriteResult{}, fmt.Errorf("cloud resource ownership edge writer executor is required")
	}
	if strings.TrimSpace(evidenceSource) == "" {
		evidenceSource = EvidenceSource
	}

	normalized, err := normalizeAndDedupeRows(rows, scopeID, generationID, evidenceSource)
	if err != nil {
		return reducerownership.DerivedOwnershipWriteResult{}, err
	}

	cloudRows := make([]map[string]any, 0, len(normalized))
	ociRows := make([]map[string]any, 0, len(normalized))
	for _, row := range normalized {
		if row["source_label"] == SourceLabelOCIRegistryRepository {
			ociRows = append(ociRows, row)
			continue
		}
		cloudRows = append(cloudRows, row)
	}

	var missingRows []map[string]any
	if w.reader != nil {
		cloudRows, ociRows, missingRows, err = w.filterExistingEndpoints(ctx, cloudRows, ociRows)
		if err != nil {
			return reducerownership.DerivedOwnershipWriteResult{}, err
		}
	}
	result := reducerownership.DerivedOwnershipWriteResult{
		EndpointMissing: len(missingRows),
		MissingByKey:    tallyRowsByMetricKey(missingRows),
	}

	var stmts []sourcecypher.Statement
	edgeLabel := string(edgetype.DerivedOwnedBy)
	if len(cloudRows) > 0 {
		stmts = append(stmts, tagStatements(
			sourcecypher.BuildBatchedStatements(UpsertDerivedOwnedByCloudResourceCypher, cloudRows, w.batchSize),
			edgeLabel, "source=CloudResource",
		)...)
	}
	if len(ociRows) > 0 {
		stmts = append(stmts, tagStatements(
			sourcecypher.BuildBatchedStatements(UpsertDerivedOwnedByOCIRepositoryCypher, ociRows, w.batchSize),
			edgeLabel, "source=OciRegistryRepository",
		)...)
	}
	if len(stmts) == 0 {
		return result, nil
	}
	if err := w.dispatchWrite(ctx, stmts); err != nil {
		return result, err
	}
	result.Admitted = len(cloudRows) + len(ociRows)
	result.AdmittedByKey = tallyRowsByMetricKey(append(cloudRows[:len(cloudRows):len(cloudRows)], ociRows...))
	return result, nil
}

// RetractDerivedOwnershipEdges deletes all DERIVED_OWNED_BY edges owned by
// scopeIDs and evidenceSource across both CloudResource and
// OciRegistryRepository endpoints. Statements always execute sequentially via
// autocommit executor.Execute (never ExecuteGroup).
func (w *EdgeWriter) RetractDerivedOwnershipEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) (int, error) {
	cleanedScopes := uniqueSortedNonEmpty(scopeIDs)
	if len(cleanedScopes) == 0 {
		return 0, nil
	}
	if w.executor == nil {
		return 0, fmt.Errorf("cloud resource ownership edge writer executor is required")
	}
	if strings.TrimSpace(evidenceSource) == "" {
		evidenceSource = EvidenceSource
	}

	deletedCount := 0
	if w.reader != nil {
		cloudCount, err := w.countRetractEdges(ctx, countRetractCloudResourceEdgesCypher, cleanedScopes, evidenceSource)
		if err != nil {
			return 0, err
		}
		ociCount, err := w.countRetractEdges(ctx, countRetractOCIRepositoryEdgesCypher, cleanedScopes, evidenceSource)
		if err != nil {
			return 0, err
		}
		deletedCount = cloudCount + ociCount
	}

	edgeLabel := string(edgetype.DerivedOwnedBy)
	stmts := []sourcecypher.Statement{
		{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    RetractDerivedOwnedByCloudResourceCypher,
			Parameters: map[string]any{
				"scope_ids":                                  cleanedScopes,
				"evidence_source":                            evidenceSource,
				sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseDerivedOwnership,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s retract source=CloudResource scopes=%d generation=%s",
					edgeLabel, len(cleanedScopes), generationID,
				),
			},
		},
		{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    RetractDerivedOwnedByOCIRepositoryCypher,
			Parameters: map[string]any{
				"scope_ids":                                  cleanedScopes,
				"evidence_source":                            evidenceSource,
				sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseDerivedOwnership,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s retract source=OciRegistryRepository scopes=%d generation=%s",
					edgeLabel, len(cleanedScopes), generationID,
				),
			},
		},
	}

	if err := w.dispatchRetract(ctx, stmts); err != nil {
		return 0, err
	}
	return deletedCount, nil
}

func normalizeAndDedupeRows(
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) ([]map[string]any, error) {
	seen := make(map[string]struct{}, len(rows))
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		sourceLabel, _ := row["source_label"].(string)
		sourceLabel = strings.TrimSpace(sourceLabel)
		if sourceLabel == "" {
			sourceLabel = SourceLabelCloudResource
		}
		if _, ok := validSourceLabels[sourceLabel]; !ok {
			return nil, fmt.Errorf("unsupported derived ownership source_label %q", sourceLabel)
		}
		matchBasis, err := sourcecypher.ValidateStaticGraphToken(
			row, "match_basis", validMatchBases, "cloud resource ownership match_basis",
		)
		if err != nil {
			return nil, err
		}
		sourceUID, _ := row["source_uid"].(string)
		sourceUID = strings.TrimSpace(sourceUID)
		if sourceUID == "" {
			return nil, fmt.Errorf("cloud resource ownership row missing source_uid")
		}
		repoID, _ := row["repository_id"].(string)
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			return nil, fmt.Errorf("cloud resource ownership row missing repository_id")
		}

		dedupeKey := sourceLabel + "\x00" + sourceUID + "\x00" + repoID
		if _, dup := seen[dedupeKey]; dup {
			continue
		}
		seen[dedupeKey] = struct{}{}

		cloned := sourcecypher.CloneRowWith(row, map[string]any{
			"source_label":      sourceLabel,
			"source_uid":        sourceUID,
			"repository_id":     repoID,
			"match_basis":       matchBasis,
			"scope_id":          scopeID,
			"generation_id":     generationID,
			"evidence_source":   evidenceSource,
			"source_confidence": SourceConfidenceDerived,
			"provenance_tier":   ProvenanceTierDerivedOwnership,
		})
		if _, hasKinds := cloned["evidence_kinds"]; !hasKinds {
			cloned["evidence_kinds"] = []string{matchBasis}
		}
		out = append(out, cloned)
	}
	sort.Slice(out, func(i, j int) bool {
		li, _ := out[i]["source_label"].(string)
		lj, _ := out[j]["source_label"].(string)
		if li != lj {
			return li < lj
		}
		si, _ := out[i]["source_uid"].(string)
		sj, _ := out[j]["source_uid"].(string)
		if si != sj {
			return si < sj
		}
		ri, _ := out[i]["repository_id"].(string)
		rj, _ := out[j]["repository_id"].(string)
		return ri < rj
	})
	return out, nil
}

func (w *EdgeWriter) filterExistingEndpoints(
	ctx context.Context,
	cloudRows []map[string]any,
	ociRows []map[string]any,
) ([]map[string]any, []map[string]any, []map[string]any, error) {
	cloudUIDs := collectFieldValues(cloudRows, "source_uid")
	ociUIDs := collectFieldValues(ociRows, "source_uid")
	repoIDs := uniqueSortedNonEmpty(append(
		collectFieldValues(cloudRows, "repository_id"),
		collectFieldValues(ociRows, "repository_id")...,
	))

	existingCloud, err := w.lookupExistingIDs(ctx, checkExistingCloudResourceUIDsCypher, "uids", cloudUIDs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("check cloud resource endpoints: %w", err)
	}
	existingOCI, err := w.lookupExistingIDs(ctx, checkExistingOCIRepoUIDsCypher, "uids", ociUIDs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("check oci registry repository endpoints: %w", err)
	}
	existingRepos, err := w.lookupExistingIDs(ctx, checkExistingRepositoryIDsCypher, "ids", repoIDs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("check repository endpoints: %w", err)
	}

	filteredCloud, missing := splitRowsByExistingEndpoints(cloudRows, existingCloud, existingRepos, nil)
	filteredOCI, missing := splitRowsByExistingEndpoints(ociRows, existingOCI, existingRepos, missing)
	return filteredCloud, filteredOCI, missing, nil
}

func splitRowsByExistingEndpoints(
	rows []map[string]any,
	existingSources map[string]struct{},
	existingRepos map[string]struct{},
	missing []map[string]any,
) ([]map[string]any, []map[string]any) {
	kept := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		src, _ := row["source_uid"].(string)
		repo, _ := row["repository_id"].(string)
		if _, srcOK := existingSources[src]; !srcOK {
			missing = append(missing, row)
			continue
		}
		if _, repoOK := existingRepos[repo]; !repoOK {
			missing = append(missing, row)
			continue
		}
		kept = append(kept, row)
	}
	return kept, missing
}

func tallyRowsByMetricKey(rows []map[string]any) map[reducerownership.EdgeMetricKey]int {
	if len(rows) == 0 {
		return nil
	}
	out := make(map[reducerownership.EdgeMetricKey]int, len(rows))
	for _, row := range rows {
		resourceType, _ := row["resource_type"].(string)
		resourceType = strings.TrimSpace(resourceType)
		if resourceType == "" {
			resourceType = "unknown"
		}
		matchBasis, _ := row["match_basis"].(string)
		matchBasis = strings.TrimSpace(matchBasis)
		if matchBasis == "" {
			matchBasis = "none"
		}
		out[reducerownership.EdgeMetricKey{
			ResourceType: resourceType,
			MatchBasis:   matchBasis,
		}]++
	}
	return out
}

func (w *EdgeWriter) lookupExistingIDs(
	ctx context.Context,
	cypher string,
	paramName string,
	values []string,
) (map[string]struct{}, error) {
	found := make(map[string]struct{}, len(values))
	if len(values) == 0 {
		return found, nil
	}
	for _, chunk := range sourcecypher.ChunkStrings(values, w.batchSize) {
		rows, err := w.reader.Run(ctx, cypher, map[string]any{paramName: chunk})
		if err != nil {
			return nil, sourcecypher.WrapRetryableNeo4jError(err)
		}
		for _, rec := range rows {
			if id, ok := rec["existing_id"].(string); ok && strings.TrimSpace(id) != "" {
				found[strings.TrimSpace(id)] = struct{}{}
			}
		}
	}
	return found, nil
}

func (w *EdgeWriter) countRetractEdges(
	ctx context.Context,
	cypher string,
	scopeIDs []string,
	evidenceSource string,
) (int, error) {
	rows, err := w.reader.Run(ctx, cypher, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	})
	if err != nil {
		return 0, sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("count derived ownership edges for retract: %w", err))
	}
	if len(rows) == 0 {
		return 0, nil
	}
	switch v := rows[0]["edge_count"].(type) {
	case int64:
		return int(v), nil
	case int:
		return v, nil
	case float64:
		return int(v), nil
	default:
		return 0, nil
	}
}

func (w *EdgeWriter) dispatchWrite(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if ge, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
		return nil
	}
	return w.dispatchSequential(ctx, stmts)
}

func (w *EdgeWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	return w.dispatchSequential(ctx, stmts)
}

func (w *EdgeWriter) dispatchSequential(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

func tagStatements(stmts []sourcecypher.Statement, label, summarySuffix string) []sourcecypher.Statement {
	for i := range stmts {
		rows, _ := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseDerivedOwnership
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = label
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s %s rows=%d", label, summarySuffix, len(rows),
		)
	}
	return stmts
}

func collectFieldValues(rows []map[string]any, key string) []string {
	raw := make([]string, 0, len(rows))
	for _, row := range rows {
		if v, ok := row[key].(string); ok && strings.TrimSpace(v) != "" {
			raw = append(raw, strings.TrimSpace(v))
		}
	}
	return uniqueSortedNonEmpty(raw)
}

func uniqueSortedNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
