// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultMaxWorkflowImageRows caps how many active workflow-image evidence
// rows one lookup returns before setting truncated = true.
const DefaultMaxWorkflowImageRows = 10_000

// WorkflowImageRecord is one bounded active ci.workflow_image_evidence row
// describing a workflow build/push/tag target against a private ECR registry.
type WorkflowImageRecord struct {
	FactID        string
	ScopeID       string
	RepositoryID  string
	ImageRef      string
	CommandKind   string
	EvidenceClass string
	WorkflowPath  string
}

// listActiveWorkflowImageEvidenceSQL joins active Git repository scopes with
// their active generation's non-tombstone ci.workflow_image_evidence facts
// using ingestion_scopes_source_idx and fact_records_collector_status_active_idx.
// When target ECR repository keys ($2) are provided, it narrows directly to
// those canonical "<registry_host>/<repository_path>" keys so high-volume
// accounts never trip the row cap on unrelated repositories.
const listActiveWorkflowImageEvidenceSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    COALESCE(BTRIM(fact.payload->>'repository_id'), '') AS repository_id,
    COALESCE(BTRIM(fact.payload->>'image_ref'), '') AS image_ref,
    COALESCE(BTRIM(fact.payload->>'command_kind'), '') AS command_kind,
    COALESCE(BTRIM(fact.payload->>'evidence_class'), '') AS evidence_class,
    COALESCE(BTRIM(fact.payload->>'workflow_path'), '') AS workflow_path
FROM ingestion_scopes AS scope
JOIN fact_records AS fact
  ON fact.scope_id = scope.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = fact.generation_id
CROSS JOIN LATERAL (
    SELECT REGEXP_REPLACE(
        BTRIM(COALESCE(fact.payload->>'image_ref', '')),
        '^(oci-registry|oci-descriptor|https?)://',
        '',
        'i'
    ) AS cleaned_ref
) AS norm
WHERE scope.scope_kind IN ('repository', 'repository_ref')
  AND scope.source_system = 'git'
  AND scope.collector_kind = 'git'
  AND scope.status = 'active'
  AND generation.status = 'active'
  AND fact.fact_kind = 'ci.workflow_image_evidence'
  AND fact.source_system = 'git'
  AND fact.collector_kind = 'git'
  AND fact.is_tombstone = FALSE
  AND BTRIM(COALESCE(fact.payload->>'evidence_class', '')) = 'workflow_image_ref'
  AND BTRIM(COALESCE(fact.payload->>'command_kind', '')) IN ('docker_build', 'docker_buildx', 'docker_push', 'docker_tag')
  AND BTRIM(COALESCE(fact.payload->>'repository_id', '')) <> ''
  AND norm.cleaned_ref <> ''
  AND LOWER(SPLIT_PART(norm.cleaned_ref, '/', 1)) = ANY($1::text[])
  AND (
      cardinality($2::text[]) = 0
      OR (
          POSITION('/' IN norm.cleaned_ref) > 0
          AND (
              LOWER(SPLIT_PART(norm.cleaned_ref, '/', 1))
              || '/' ||
              BTRIM(
                  SPLIT_PART(
                      SPLIT_PART(SUBSTRING(norm.cleaned_ref FROM POSITION('/' IN norm.cleaned_ref) + 1), '@', 1),
                      ':',
                      1
                  ),
                  '/'
              )
          ) = ANY($2::text[])
      )
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// WorkflowImageStore reads bounded active ci.workflow_image_evidence rows from
// PostgreSQL for private ECR registry hosts and target ECR repository keys.
type WorkflowImageStore struct {
	db      db.Queryer
	maxRows int
}

// NewWorkflowImageStore constructs a WorkflowImageStore with an optional row
// cap (<= 0 defaults to DefaultMaxWorkflowImageRows).
func NewWorkflowImageStore(queryer db.Queryer, maxRows int) *WorkflowImageStore {
	if maxRows <= 0 {
		maxRows = DefaultMaxWorkflowImageRows
	}
	return &WorkflowImageStore{
		db:      queryer,
		maxRows: maxRows,
	}
}

// ListActiveWorkflowImageEvidence loads active build/push/tag workflow-image
// evidence rows whose image registry host matches one of registryHosts and,
// when ecrRepoKeys is non-empty, whose canonical "<host>/<repository_path>"
// matches one of ecrRepoKeys. Returns truncated = true when more than maxRows
// rows exist.
func (s *WorkflowImageStore) ListActiveWorkflowImageEvidence(
	ctx context.Context,
	registryHosts []string,
	ecrRepoKeys []string,
) ([]WorkflowImageRecord, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, fmt.Errorf("workflow image store database is required")
	}
	normalizedHosts := normalizeHosts(registryHosts)
	if len(normalizedHosts) == 0 {
		return nil, false, nil
	}
	normalizedKeys := normalizeECRRepoKeys(ecrRepoKeys)
	limit := s.maxRows
	if limit <= 0 {
		limit = DefaultMaxWorkflowImageRows
	}

	rows, err := s.db.QueryContext(
		ctx,
		listActiveWorkflowImageEvidenceSQL,
		array.Of(normalizedHosts),
		array.Of(normalizedKeys),
		limit+1,
	)
	if err != nil {
		return nil, false, fmt.Errorf("list active workflow image evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]WorkflowImageRecord, 0, min(limit, 128))
	truncated := false
	for rows.Next() {
		var rec WorkflowImageRecord
		if err := rows.Scan(
			&rec.FactID,
			&rec.ScopeID,
			&rec.RepositoryID,
			&rec.ImageRef,
			&rec.CommandKind,
			&rec.EvidenceClass,
			&rec.WorkflowPath,
		); err != nil {
			return nil, false, fmt.Errorf("scan active workflow image evidence: %w", err)
		}
		if len(records) >= limit {
			truncated = true
			continue
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate active workflow image evidence: %w", err)
	}
	return records, truncated, nil
}

func normalizeHosts(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func normalizeECRRepoKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, raw := range keys {
		trimmed := strings.TrimSpace(raw)
		slashIdx := strings.Index(trimmed, "/")
		if slashIdx <= 0 {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(trimmed[:slashIdx]))
		repoPath := strings.Trim(strings.TrimSpace(trimmed[slashIdx+1:]), "/")
		if host == "" || repoPath == "" {
			continue
		}
		norm := host + "/" + repoPath
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}
