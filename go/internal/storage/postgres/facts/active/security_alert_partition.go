// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListSecurityAlertPartitionFactsQuery loads the security_alert.repository_alert
// facts (live and tombstone) of one scope generation whose raw
// payload->>'repository_id' is in the partition's repository set (#12962).
//
// A partitioned security_alert_reconciliation pass needs only the alerts of
// its own repositories, yet the kind-filtered generation read returned every
// alert of the generation and dropped all but one partition's share in Go —
// O(partitions x generation) rows per generation. Each arm below is shaped
// for an existing partial index, so the read needs no migration:
//
//   - The live arm matches fact_records_security_alert_repository_lookup_idx
//     (kind + is_tombstone = FALSE predicate, payload->>'repository_id'
//     leading key, generation_id in the key). It deliberately omits scope_id:
//     with scope_id present the planner prefers
//     fact_records_scope_generation_idx and walks the whole generation again.
//
//   - The tombstone arm repeats the NOT LIKE 'reducer\_%' literal of
//     fact_records_changed_since_tombstone_keys_idx so a generic plan can
//     prove that partial index applies; a generation without tombstones costs
//     one empty index probe.
//
//   - The outer join fetches each matched fact_id by key and re-asserts
//     scope_id and generation_id, so a generation_id shared with another
//     scope can never leak that scope's alerts. It does not repeat the kind
//     predicate, which keeps the planner driving from matched_ids.
//
//   - Every arm and the join carry the literal domain_family of
//     security_alert.repository_alert ('supply_chain'), so plan-time
//     partition pruning keeps all three on the one LIST leaf that holds the
//     kind and its leaf-local indexes, and the join probes that leaf's
//     (domain_family, fact_id) primary key. Without it each arm and every
//     join loop appends all eight leaves, and on the populated leaves that
//     lack the kind's partial indexes the planner must scan them.
//
// The ORDER BY matches ListFactsByKind, so the partition read returns
// the same rows in the same order as the full read filtered in Go.
const ListSecurityAlertPartitionFactsQuery = `
WITH matched_ids AS MATERIALIZED (
    SELECT fact_id
    FROM fact_records
    WHERE domain_family = 'supply_chain'
      AND fact_kind = 'security_alert.repository_alert'
      AND is_tombstone = FALSE
      AND (payload ->> 'repository_id') = ANY($3::text[])
      AND generation_id = $2
    UNION
    SELECT fact_id
    FROM fact_records
    WHERE domain_family = 'supply_chain'
      AND scope_id = $1
      AND generation_id = $2
      AND is_tombstone = TRUE
      AND fact_kind NOT LIKE 'reducer\_%'
      AND fact_kind = 'security_alert.repository_alert'
      AND (payload ->> 'repository_id') = ANY($3::text[])
)
SELECT
    f.fact_id,
    f.scope_id,
    f.generation_id,
    f.fact_kind,
    f.stable_fact_key,
    f.schema_version,
    f.collector_kind,
    f.fencing_token,
    f.source_confidence,
    f.source_system,
    f.source_fact_key,
    COALESCE(f.source_uri, ''),
    COALESCE(f.source_record_id, ''),
    f.observed_at,
    f.is_tombstone,
    f.payload
FROM matched_ids AS m
JOIN fact_records AS f
  ON f.domain_family = 'supply_chain'
 AND f.fact_id = m.fact_id
WHERE f.scope_id = $1
  AND f.generation_id = $2
ORDER BY f.observed_at ASC, f.fact_id ASC
`

// ProtectedStaticSecurityAlertPartitionFactsQuery carries the same derived
// image scope exclusion the protected kind-filtered read applies
// (protectedStaticScopeFactPredicate), so a supply-chain impact snapshot
// store never serves derived image scope rows through the partition read.
var ProtectedStaticSecurityAlertPartitionFactsQuery = strings.Replace(
	ListSecurityAlertPartitionFactsQuery,
	"WHERE f.scope_id = $1",
	"WHERE f.scope_id NOT LIKE 'image://derived/%'\n  AND f.scope_id = $1",
	1,
)

// ListSecurityAlertPartitionFacts loads the security_alert.repository_alert
// facts of one scope generation whose payload repository_id is one of
// repositoryIDs, live and tombstoned, in observed_at, fact_id order (#12962).
// It is the indexed read behind a partitioned security_alert_reconciliation
// pass that excludes unscoped alerts; its result equals the kind-filtered
// generation read restricted to those repositories. Matching is exact on the
// stored payload->>'repository_id' text the lookup index keys. repositoryIDs
// are trimmed, deduplicated and sorted; an empty set returns no facts.
func ListSecurityAlertPartitionFacts(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	repositoryIDs []string,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	repositoryIDs = pgshared.CleanStringFilterValues(repositoryIDs)
	if len(repositoryIDs) == 0 {
		return nil, nil
	}
	query := ListSecurityAlertPartitionFactsQuery
	if env.StaticSnapshot {
		query = ProtectedStaticSecurityAlertPartitionFactsQuery
	}
	rows, err := env.DB.QueryContext(ctx, query, scopeID, generationID, repositoryIDs)
	if err != nil {
		return nil, fmt.Errorf("list security alert partition facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list security alert partition facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list security alert partition facts: %w", err)
	}
	return loaded, nil
}
