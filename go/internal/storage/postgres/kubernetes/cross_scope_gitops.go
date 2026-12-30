// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// activeGitOpsApplicationsByNameSQL loads active, non-tombstoned
// kubernetes_live.gitops_application facts whose payload name is in $1. It
// walks active Kubernetes runtime scope generations through the
// kubernetes_runtime leaf index
// fact_records_kubernetes_runti_scope_id_generation_id_fact_k_idx
// (scope_id, generation_id, fact_kind, observed_at DESC — all three join
// predicates are Index Conds, verified unforced on PG 18.7 by
// TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan) with
// domain_family = 'kubernetes_runtime' partition pruning, adding zero new
// indexes on fact_records.
const activeGitOpsApplicationsByNameSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM ingestion_scopes AS s
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records AS fact
    ON fact.domain_family = 'kubernetes_runtime'
   AND fact.scope_id = s.scope_id
   AND fact.generation_id = s.active_generation_id
   AND fact.fact_kind = 'kubernetes_live.gitops_application'
   AND fact.is_tombstone = FALSE
WHERE s.status = 'active'
  AND COALESCE(fact.payload->>'name', '') = ANY($1::text[])
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// activeGitOpsApplicationsByDestinationServerSQL loads active, non-tombstoned
// kubernetes_live.gitops_application facts carrying an explicit destination
// cluster identity for the normalized external destination_server URLs in $1.
// It uses the same kubernetes_runtime leaf index as
// activeGitOpsApplicationsByNameSQL so external-server-to-cluster affinity
// does not depend on which application names appear in the spoke snapshot.
const activeGitOpsApplicationsByDestinationServerSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM ingestion_scopes AS s
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records AS fact
    ON fact.domain_family = 'kubernetes_runtime'
   AND fact.scope_id = s.scope_id
   AND fact.generation_id = s.active_generation_id
   AND fact.fact_kind = 'kubernetes_live.gitops_application'
   AND fact.is_tombstone = FALSE
WHERE s.status = 'active'
  AND rtrim(lower(btrim(COALESCE(fact.payload->>'destination_server', ''))), '/') = ANY($1::text[])
  AND (
      btrim(COALESCE(fact.payload->>'destination_cluster_id', '')) <> ''
      OR btrim(COALESCE(fact.payload->>'destination_name', '')) <> ''
  )
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// LookupGitOpsApplications returns every active, non-tombstoned
// kubernetes_live.gitops_application fact whose payload name equals one of
// names. It returns nothing without a query when names is empty.
func (s *CrossScopeStore) LookupGitOpsApplications(ctx context.Context, names []string) ([]facts.Envelope, error) {
	names = cleanKeys(names)
	if len(names) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	return s.queryGitOpsApplications(ctx, activeGitOpsApplicationsByNameSQL, names)
}

// LookupGitOpsApplicationsByDestinationServers returns active, non-tombstoned
// kubernetes_live.gitops_application facts carrying an explicit destination
// cluster identity for one of the normalized external destination_server URLs.
func (s *CrossScopeStore) LookupGitOpsApplicationsByDestinationServers(ctx context.Context, servers []string) ([]facts.Envelope, error) {
	normalized := cleanServerURLs(servers)
	if len(normalized) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	return s.queryGitOpsApplications(ctx, activeGitOpsApplicationsByDestinationServerSQL, normalized)
}

func (s *CrossScopeStore) queryGitOpsApplications(ctx context.Context, query string, keys []string) ([]facts.Envelope, error) {
	rows, err := s.DB.QueryContext(ctx, query, array.StringArray(keys))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge gitops applications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan kubernetes bridge gitops application: %w", scanErr)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge gitops applications: %w", err)
	}
	return out, nil
}

func cleanServerURLs(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, v := range values {
		if norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(v)), "/"); norm != "" {
			cleaned = append(cleaned, norm)
		}
	}
	return cleanKeys(cleaned)
}
