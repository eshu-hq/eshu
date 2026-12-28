// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// activeAWSResourcesByARNSQL loads active, non-tombstoned aws_resource facts
// whose exact payload ARN equals one of $1 across any AWS resource type
// (#13461). The materialized inner arm probes the existing
// fact_records_aws_resource_target_keys_v1_idx GIN index (adding zero new
// Postgres indexes) and the outer predicate enforces exact ARN equality.
const activeAWSResourcesByARNSQL = `
WITH matched_facts AS MATERIALIZED (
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
    FROM fact_records AS fact
    WHERE fact.domain_family = 'cloud_infra'
      AND fact.fact_kind = 'aws_resource'
      AND fact.is_tombstone = FALSE
      AND eshu_aws_resource_target_keys_v1(fact.payload) && $1::text[]
    OFFSET 0
)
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
    fact.source_uri,
    fact.source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM matched_facts AS fact
INNER JOIN ingestion_scopes AS s
    ON s.scope_id = fact.scope_id
   AND s.status = 'active'
   AND s.active_generation_id = fact.generation_id
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
WHERE COALESCE(fact.payload->>'arn', '') = ANY($1::text[])
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// LookupAWSResourcesByARN returns every active, non-tombstoned aws_resource
// fact whose exact payload ARN equals one of arns. It probes the existing
// fact_records_aws_resource_target_keys_v1_idx GIN index and filters by exact
// ARN equality. Returns nil without querying when arns is empty.
func (s *CrossScopeStore) LookupAWSResourcesByARN(ctx context.Context, arns []string) ([]facts.Envelope, error) {
	arns = cleanKeys(arns)
	if len(arns) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, activeAWSResourcesByARNSQL, array.StringArray(arns))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge aws_resource arn targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan kubernetes bridge aws_resource arn target: %w", scanErr)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge aws_resource arn targets: %w", err)
	}
	return out, nil
}
