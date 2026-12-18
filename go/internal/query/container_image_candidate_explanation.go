// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/service"
)

// containerImageCandidateExplanationState carries the OCI collector target
// state behind a deployment image candidate explanation. The implementation
// moved to service for #6060; this alias keeps root callers unchanged.
type containerImageCandidateExplanationState = service.StoryContainerImageCandidateState

// ExplainContainerImageCandidate explains why a deployment image candidate has
// no canonical container image identity without fabricating digest or SBOM
// evidence.
func (s PostgresContainerImageIdentityStore) ExplainContainerImageCandidate(
	ctx context.Context,
	imageRef string,
) (map[string]any, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("container image identity database is required")
	}
	parts, ok := service.StoryParseImageCandidate(imageRef)
	if !ok {
		return service.StoryGenericImageCandidateMissingDetail(imageRef, "container_image_identity_missing"), nil
	}
	if parts.Tag == "" && parts.Digest == "" {
		detail, _ := service.StoryRepoOnlyImageCandidateDetail(imageRef)
		return detail, nil
	}

	queryer := s.reader
	if queryer == nil {
		queryer = sqlRowsQueryer{inner: s.DB}
	}
	rows, err := queryer.QueryContext(ctx, explainContainerImageCandidateQuery, parts.RepositoryID)
	if err != nil {
		return nil, fmt.Errorf("explain container image candidate: %w", err)
	}
	defer func() { _ = rows.Close() }()

	state := containerImageCandidateExplanationState{}
	if rows.Next() {
		if err := rows.Scan(
			&state.ScopeID,
			&state.ScopeStatus,
			&state.GenerationID,
			&state.GenerationStatus,
			&state.WorkStatus,
			&state.FailureClass,
			&state.WarningCode,
			&state.WarningDigest,
		); err != nil {
			return nil, fmt.Errorf("explain container image candidate: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("explain container image candidate: %w", err)
	}
	return serviceStoryContainerImageCandidateExplanation(parts, state), nil
}

const explainContainerImageCandidateQuery = `
WITH scope_match AS (
    SELECT
        scope.scope_id,
        scope.status AS scope_status,
        generation.generation_id,
        generation.status AS generation_status
    FROM ingestion_scopes AS scope
    LEFT JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.scope_id = $1
      AND scope.collector_kind = 'oci_registry'
      AND scope.scope_kind = 'container_registry_repository'
    ORDER BY scope.observed_at DESC
    LIMIT 1
),
work_match AS (
    SELECT work.status, work.last_failure_class
    FROM workflow_work_items AS work
    WHERE work.collector_kind = 'oci_registry'
      AND work.scope_id = $1
    ORDER BY work.updated_at DESC
    LIMIT 1
),
warning_match AS (
    SELECT
        fact.payload->>'warning_code' AS warning_code,
        fact.payload->>'digest' AS warning_digest
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'oci_registry.warning'
      AND fact.domain_family = 'kubernetes_runtime'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND fact.payload->>'repository_id' = $1
    ORDER BY fact.observed_at DESC, fact.fact_id DESC
    LIMIT 1
)
SELECT
    COALESCE((SELECT scope_id FROM scope_match), ''),
    COALESCE((SELECT scope_status FROM scope_match), ''),
    COALESCE((SELECT generation_id FROM scope_match), ''),
    COALESCE((SELECT generation_status FROM scope_match), ''),
    COALESCE((SELECT status FROM work_match), ''),
    COALESCE((SELECT last_failure_class FROM work_match), ''),
    COALESCE((SELECT warning_code FROM warning_match), ''),
    COALESCE((SELECT warning_digest FROM warning_match), '')
`

func serviceStoryContainerImageCandidateExplanation(
	parts serviceStoryImageCandidateParts,
	state containerImageCandidateExplanationState,
) map[string]any {
	reason, collectorScope, action := serviceStoryContainerImageCandidateReason(parts.RepositoryID, state)
	detail := service.StoryBaseImageCandidateDetail(parts, reason, map[string]any{
		"collector_scope": collectorScope,
		"operator_action": action,
	})
	addNonEmptyString(detail, "oci_scope_id", state.ScopeID)
	addNonEmptyString(detail, "oci_scope_status", state.ScopeStatus)
	addNonEmptyString(detail, "oci_generation_id", state.GenerationID)
	addNonEmptyString(detail, "oci_generation_status", state.GenerationStatus)
	addNonEmptyString(detail, "workflow_status", state.WorkStatus)
	addNonEmptyString(detail, "failure_class", state.FailureClass)
	addNonEmptyString(detail, "collector_warning_code", state.WarningCode)
	addNonEmptyString(detail, "collector_warning_digest", state.WarningDigest)
	return detail
}

// serviceStoryContainerImageCandidateReason explains why a deployment image
// candidate has no canonical container image identity. The implementation
// moved to service for #6060; this wrapper keeps root callers unchanged.
func serviceStoryContainerImageCandidateReason(
	repositoryID string,
	state containerImageCandidateExplanationState,
) (string, string, string) {
	return service.StoryContainerImageCandidateReason(repositoryID, state)
}

func addNonEmptyString(row map[string]any, key string, value string) {
	if value = strings.TrimSpace(value); value != "" {
		row[key] = value
	}
}
