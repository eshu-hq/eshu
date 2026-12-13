// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

func queryRepoDeployableUnitRelationshipOverview(
	ctx context.Context,
	reader querycontract.GraphQuery,
	params map[string]any,
) ([]map[string]any, bool, bool) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return make([]map[string]any, 0), false, false
	}
	outgoing, outgoingDegraded, outgoingTruncated := queryRepoRelationshipOverviewDirection(ctx, reader, params, `
		MATCH (r:Repository {id: $repo_id})-[rel:CORRELATES_DEPLOYABLE_UNIT]->(target:Repository)
		`+access.GraphWhereClause("target")+`
		RETURN 'outgoing' AS direction,
		       type(rel) AS type,
		       r.name AS source_name,
		       r.id AS source_id,
		       target.name AS target_name,
		       target.id AS target_id,
		       rel.evidence_type AS evidence_type,
		       rel.resolved_id AS resolved_id,
		       rel.generation_id AS generation_id,
		       rel.confidence AS confidence,
		       rel.evidence_count AS evidence_count,
		       rel.evidence_kinds AS evidence_kinds,
		       rel.resolution_source AS resolution_source,
		       rel.rationale AS rationale
		ORDER BY target_name, target_id, resolved_id
		LIMIT $limit
	`)
	incoming, incomingDegraded, incomingTruncated := queryRepoRelationshipOverviewDirection(ctx, reader, params, `
		MATCH (r:Repository {id: $repo_id})<-[rel:CORRELATES_DEPLOYABLE_UNIT]-(source:Repository)
		`+access.GraphWhereClause("source")+`
		RETURN 'incoming' AS direction,
		       type(rel) AS type,
		       source.name AS source_name,
		       source.id AS source_id,
		       r.name AS target_name,
		       r.id AS target_id,
		       rel.evidence_type AS evidence_type,
		       rel.resolved_id AS resolved_id,
		       rel.generation_id AS generation_id,
		       rel.confidence AS confidence,
		       rel.evidence_count AS evidence_count,
		       rel.evidence_kinds AS evidence_kinds,
		       rel.resolution_source AS resolution_source,
		       rel.rationale AS rationale
		ORDER BY source_name, source_id, resolved_id
		LIMIT $limit
	`)
	degraded := outgoingDegraded || incomingDegraded
	truncated := outgoingTruncated || incomingTruncated
	if len(outgoing) == 0 {
		return incoming, degraded, truncated
	}
	return append(outgoing, incoming...), degraded, truncated
}

func mergeRepositoryDeployableUnitRelationships(
	readModel *repository.RepositoryRelationshipReadModel,
	supplemental []map[string]any,
) *repository.RepositoryRelationshipReadModel {
	if readModel == nil || len(supplemental) == 0 {
		return readModel
	}
	relationships := mergeRepositoryRelationshipRows(readModel.Relationships, supplemental)
	return &repository.RepositoryRelationshipReadModel{
		Available:     readModel.Available,
		Relationships: relationships,
		Consumers:     repositoryConsumersFromRelationships(relationships),
	}
}

func mergeRepositoryRelationshipRows(
	base []map[string]any,
	supplemental []map[string]any,
) []map[string]any {
	rows := make([]map[string]any, 0, len(base)+len(supplemental))
	seen := make(map[string]struct{}, len(base)+len(supplemental))
	for _, row := range append(base, supplemental...) {
		key := repositoryRelationshipRowKey(row)
		if key == "" {
			rows = append(rows, row)
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		rows = append(rows, row)
	}
	return rows
}

func repositoryRelationshipRowKey(row map[string]any) string {
	parts := []string{
		querycontract.StringVal(row, "direction"),
		querycontract.StringVal(row, "type"),
		querycontract.StringVal(row, "source_id"),
		querycontract.StringVal(row, "target_id"),
		querycontract.StringVal(row, "resolved_id"),
		querycontract.StringVal(row, "generation_id"),
	}
	if strings.Join(parts, "") == "" {
		return ""
	}
	return strings.Join(parts, "\x00")
}

func repositoryConsumersFromRelationships(relationships []map[string]any) []map[string]any {
	consumers := make([]map[string]any, 0)
	seen := make(map[string]struct{})
	for _, row := range relationships {
		if querycontract.StringVal(row, "direction") != "incoming" {
			continue
		}
		sourceID := querycontract.StringVal(row, "source_id")
		sourceName := querycontract.StringVal(row, "source_name")
		if sourceID == "" && sourceName == "" {
			continue
		}
		key := sourceID + "\x00" + sourceName
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		consumers = append(consumers, map[string]any{
			"id":   sourceID,
			"name": sourceName,
		})
	}
	return consumers
}

// filterRepositoryRelationshipReadModelForAccess binds every related-repository
// endpoint carried by the read-model relationship rows and consumers to the
// caller's grant (#5167 W3 P0, fourth vector).
func filterRepositoryRelationshipReadModelForAccess(
	readModel *repository.RepositoryRelationshipReadModel,
	anchorRepoID string,
	access querycontract.RepositoryAccessFilter,
) *repository.RepositoryRelationshipReadModel {
	if readModel == nil || !access.Scoped() {
		return readModel
	}
	return &repository.RepositoryRelationshipReadModel{
		Available:     readModel.Available,
		Relationships: filterRepoRelationshipOverviewRowsForAccess(readModel.Relationships, anchorRepoID, access),
		Consumers:     filterRepoRelationshipTargetRowsForAccess(readModel.Consumers, "id", access),
	}
}

// repositoryReadModelDependencies returns outgoing rows in the legacy
// repository dependency shape.
func repositoryReadModelDependencies(readModel *repository.RepositoryRelationshipReadModel) []map[string]any {
	if readModel == nil {
		return nil
	}
	dependencies := make([]map[string]any, 0, len(readModel.Relationships))
	for _, row := range readModel.Relationships {
		if querycontract.StringVal(row, "direction") != "outgoing" {
			continue
		}
		dependency := map[string]any{
			"type":        querycontract.StringVal(row, "type"),
			"target_name": querycontract.StringVal(row, "target_name"),
			"target_id":   querycontract.StringVal(row, "target_id"),
		}
		if evidenceType := querycontract.StringVal(row, "evidence_type"); evidenceType != "" {
			dependency["evidence_type"] = evidenceType
		}
		copyRelationshipEvidenceMetadata(dependency, row)
		dependencies = append(dependencies, dependency)
	}
	return dependencies
}

// relationshipReadModelCaps reports which read-model relationship sets the
// per-set caps truncated, so the context route can disclose them with the same
// partial_reasons the graph path uses.
type relationshipReadModelCaps struct {
	// outgoingTruncated marks outgoing rows past repoDependenciesLimit, the
	// bound on the relationships list and the overview's outgoing half.
	outgoingTruncated bool
	// incomingTruncated marks incoming rows past
	// repoRelationshipOverviewDirectionLimit.
	incomingTruncated bool
	// consumersTruncated marks consumers past repoConsumersLimit.
	consumersTruncated bool
}

// capRepositoryRelationshipReadModel bounds the Postgres read-model path of the
// repository context route to the same per-set limits the graph path enforces:
// repoDependenciesLimit outgoing rows (also the relationship_overview outgoing
// half), repoRelationshipOverviewDirectionLimit incoming rows, and
// repoConsumersLimit consumers. A set at or under its cap is returned in its
// original order. A set over its cap is sorted by the graph ORDER BY
// (type, related name, related id, resolved id) before it is cut, so the kept
// rows are stable across reads. The input read model is never mutated.
func capRepositoryRelationshipReadModel(
	readModel *repository.RepositoryRelationshipReadModel,
) (*repository.RepositoryRelationshipReadModel, relationshipReadModelCaps) {
	if readModel == nil {
		return nil, relationshipReadModelCaps{}
	}
	var outgoing, incoming []map[string]any
	for _, row := range readModel.Relationships {
		if querycontract.StringVal(row, "direction") == "incoming" {
			incoming = append(incoming, row)
		} else {
			outgoing = append(outgoing, row)
		}
	}
	var caps relationshipReadModelCaps
	if len(outgoing) > repoDependenciesLimit {
		outgoing = capSortedRows(outgoing, repoDependenciesLimit, "target_name", "target_id")
		caps.outgoingTruncated = true
	}
	if len(incoming) > repoRelationshipOverviewDirectionLimit {
		incoming = capSortedRows(incoming, repoRelationshipOverviewDirectionLimit, "source_name", "source_id")
		caps.incomingTruncated = true
	}
	relationships := readModel.Relationships
	if caps.outgoingTruncated || caps.incomingTruncated {
		relationships = append(append(make([]map[string]any, 0, len(outgoing)+len(incoming)), outgoing...), incoming...)
	}
	consumers := readModel.Consumers
	if len(consumers) > repoConsumersLimit {
		consumers = capSortedRows(consumers, repoConsumersLimit, "name", "id")
		caps.consumersTruncated = true
	}
	return &repository.RepositoryRelationshipReadModel{
		Available:     readModel.Available,
		Relationships: relationships,
		Consumers:     consumers,
	}, caps
}

// capSortedRows returns the first limit rows of a copy of rows ordered by
// type, nameKey, idKey, resolved_id. The copy keeps the caller's slice intact.
func capSortedRows(rows []map[string]any, limit int, nameKey, idKey string) []map[string]any {
	sorted := append(make([]map[string]any, 0, len(rows)), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		for _, key := range [...]string{"type", nameKey, idKey, "resolved_id"} {
			left, right := querycontract.StringVal(sorted[i], key), querycontract.StringVal(sorted[j], key)
			if left != right {
				return left < right
			}
		}
		return false
	})
	return sorted[:limit]
}
