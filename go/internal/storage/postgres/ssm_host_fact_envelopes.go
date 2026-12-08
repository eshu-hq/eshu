// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// ssmHostFactKinds are the SSM host inventory fact kinds the cross-scope
// supply-chain and sbom-attestation stages read: the platform observation
// anchors an AMI/EC2 host subject, and the application observations name the
// software that host reported.
var ssmHostFactKinds = []string{
	"aws_ssm_host_application",
	"aws_ssm_host_platform",
}

// listSSMHostFactEnvelopesQuery loads admitted SSM host envelopes for the
// given EC2 instance IDs. The predicate is selective by instance, not a
// fleet scan: callers pass only the instance IDs their own scope's evidence
// names (SBOM attachment subjects), so the result set stays proportional to
// the pass, and fact_records_ssm_host_instance_idx (migration 460) serves
// the instance-equality predicate scoped to exactly these two SSM kinds with
// tombstoned rows excluded. The kind IN-list repeats the partial predicate
// verbatim so the planner keeps the read inside the two SSM kinds.
const listSSMHostFactEnvelopesQuery = `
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
	COALESCE(fact.source_uri, ''),
	COALESCE(fact.source_record_id, ''),
	fact.observed_at,
	fact.is_tombstone,
	fact.payload
FROM fact_records AS fact
WHERE fact.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
  AND fact.payload->>'instance_id' = ANY($1::text[])
  AND fact.is_tombstone = FALSE
  AND (
    (fact.scope_id, fact.generation_id) IN (
      SELECT scope.scope_id, scope.active_generation_id
      FROM ingestion_scopes AS scope
      JOIN scope_generations AS generation
        ON generation.scope_id = scope.scope_id
       AND generation.generation_id = scope.active_generation_id
      WHERE generation.status = 'active'
    )
  )
ORDER BY fact.fact_id ASC
LIMIT $2
`

// ListSSMHostFactEnvelopes loads the active aws_ssm_host_application and
// aws_ssm_host_platform envelopes for the given EC2 instance IDs,
// rehydrated as facts.Envelope values a cross-scope reducer consumer feeds
// through the normal fact-decode seam exactly as if the facts had loaded
// natively for its own scope.
//
// The read is narrowed to instanceIDs because the finding set of one pass
// depends only on hosts its own scope's evidence names (SBOM attachment
// subjects); an empty key set or a non-positive limit reads nothing. Only
// each scope's active generation contributes, so a superseded capture never
// anchors a current pass, and tombstoned rows never return. The returned int
// counts rows skipped for a missing instance identity; a persistently
// non-zero skip count signals a systematic producer gap. truncated reports
// that the limit cut the set; the kept page is complete up to the limit.
func (s FactStore) ListSSMHostFactEnvelopes(
	ctx context.Context,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	instanceIDs = cleanStringFilterValues(instanceIDs)
	if len(instanceIDs) == 0 || limit <= 0 {
		return nil, 0, false, nil
	}
	// One row past the limit distinguishes a complete read from a cut one:
	// truncated is exact, never a boundary guess, so a complete pass is
	// never mislabeled partial.
	rows, err := s.database.QueryContext(ctx, listSSMHostFactEnvelopesQuery, instanceIDs, limit+1)
	if err != nil {
		return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		envelopes []facts.Envelope
		skipped   int
		truncated bool
	)
	for rows.Next() {
		envelope, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
		}
		// The SQL predicate already restricts kinds to the two SSM host
		// kinds and instance_id to the requested key set, so a row that
		// fails this check signals query drift rather than bad input.
		if !isSSMHostFactKind(envelope.FactKind) {
			skipped++
			continue
		}
		if len(envelopes) >= limit {
			truncated = true
			break
		}
		envelopes = append(envelopes, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("list SSM host fact envelopes: %w", err)
	}
	return envelopes, skipped, truncated, nil
}

// isSSMHostFactKind reports whether kind is one of the SSM host inventory
// kinds this reader serves.
func isSSMHostFactKind(kind string) bool {
	for _, allowed := range ssmHostFactKinds {
		if kind == allowed {
			return true
		}
	}
	return false
}
