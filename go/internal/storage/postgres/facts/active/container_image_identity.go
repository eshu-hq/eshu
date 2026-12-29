// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// IdentityFactFilterSQL is the shared 7-arm filter embedded verbatim by both
// the identity load query and the identity epoch probe.
const IdentityFactFilterSQL = `(
    (
      fact.fact_kind IN ('oci_registry.image_tag_observation', 'oci_registry.image_manifest', 'oci_registry.image_index')
      AND fact.source_system = 'oci_registry'
    )
    OR (
      fact.fact_kind = 'aws_image_reference'
      AND fact.source_system = 'aws'
    )
    OR (
      fact.fact_kind = 'azure_image_reference'
      AND fact.source_system = 'azure'
    )
    OR (
      fact.fact_kind = 'gcp_image_reference'
      AND fact.source_system = 'gcp'
    )
    OR (
      fact.fact_kind = 'aws_relationship'
      AND fact.source_system = 'aws'
      AND fact.payload->>'target_type' = 'container_image'
    )
    OR (
      fact.fact_kind = 'content_entity'
      AND fact.source_system = 'git'
      AND (
        fact.payload->'entity_metadata' ? 'container_images'
        OR fact.payload->'metadata' ? 'container_images'
      )
    )
    OR (
      fact.fact_kind = 'file'
      AND fact.source_system = 'git'
      AND fact.payload->'parsed_file_data' ? 'dockerfile_stages'
    )
  )`

// ListActiveContainerImageIdentityFactsQuery streams the full active identity
// fact set in global (observed_at, fact_id) order over
// fact_records_identity_epoch_scope_gen_idx (#13184).
const ListActiveContainerImageIdentityFactsQuery = `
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
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
 AND generation.status = 'active'
JOIN fact_records AS fact
  ON fact.scope_id = scope.scope_id
 AND fact.generation_id = scope.active_generation_id
WHERE ` + IdentityFactFilterSQL + `
  AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)
  AND fact.is_tombstone = FALSE
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ProbeIdentityEpochQuery returns (count, max(observed_at), active_fingerprint)
// over active identity facts via a two-level grouped scan of
// fact_records_identity_epoch_scope_gen_idx (#12031).
const ProbeIdentityEpochQuery = `
SELECT
    COALESCE(SUM(fact.cnt), 0)::bigint AS cnt, MAX(fact.max_observed),
    encode(sha256(convert_to(COALESCE(string_agg(DISTINCT fact.scope_id::text || ':' || fact.generation_id::text, '|' ORDER BY fact.scope_id::text || ':' || fact.generation_id::text), ''), 'UTF8')), 'hex') AS fingerprint
FROM (
    SELECT
        fact.scope_id,
        fact.generation_id,
        COUNT(*) AS cnt,
        MAX(fact.observed_at) AS max_observed
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
     AND generation.status = 'active'
    JOIN fact_records AS fact
      ON fact.scope_id = scope.scope_id
     AND fact.generation_id = scope.active_generation_id
    WHERE ` + IdentityFactFilterSQL + `
      AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)
      AND fact.is_tombstone = FALSE
    GROUP BY fact.scope_id, fact.generation_id
) AS fact
`

// LoadIdentityFactsUncached performs the streaming identity load without
// caching. When useSnapshot is true, the stream executes inside one read-only
// repeatable-read snapshot (or LSN-fenced standby reader) so concurrent
// generation commits cannot tear the result set.
func LoadIdentityFactsUncached(ctx context.Context, env Env, useSnapshot bool) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if useSnapshot {
		var loaded []facts.Envelope
		err := pgshared.WithLSNFencedOrRepeatableRead(
			ctx,
			env.DB,
			env.activeLSNReader(),
			func(lsnCtx context.Context) (string, error) {
				return pgshared.ResolveCurrentPrimaryWALMinLSN(lsnCtx, env.DB)
			},
			func(attemptCtx context.Context, queryer db.Queryer) error {
				attemptLoaded, loadErr := ListActiveContainerImageIdentityFactsStream(attemptCtx, queryer)
				if loadErr != nil {
					return loadErr
				}
				loaded = attemptLoaded
				return nil
			},
		)
		if err != nil {
			return nil, err
		}
		return loaded, nil
	}
	return ListActiveContainerImageIdentityFactsStream(ctx, env.DB)
}

// ListActiveContainerImageIdentityFactsStream runs the single streaming
// identity load (#13184) on queryer.
func ListActiveContainerImageIdentityFactsStream(
	ctx context.Context,
	queryer db.Queryer,
) ([]facts.Envelope, error) {
	return ListActiveStreamingFactRows(
		ctx,
		queryer,
		ListActiveContainerImageIdentityFactsQuery,
		"list active container image identity facts",
	)
}
