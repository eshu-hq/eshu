// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ListActiveRepositoryFactsQuery reads the cross-scope repository catalog,
// projecting out facts.RepositoryCatalogOmittedPayloadKeys in SQL via a
// single-detoast LATERAL expression (#9567).
const ListActiveRepositoryFactsQuery = `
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
    CASE WHEN jsonb_typeof(detoasted.payload) = 'object'
         THEN detoasted.payload - 'imports_map' - 'git_refs' - 'delta_relative_paths' - 'delta_deleted_relative_paths'
         ELSE detoasted.payload END
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted
WHERE fact.domain_family = 'code'
  AND fact.fact_kind = 'repository'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    $1::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// LoadActiveRepositoryFactsUncached performs the paginated active repository
// catalog load without in-process coalescing and returns both the envelopes
// and their raw projected payload byte size.
func LoadActiveRepositoryFactsUncached(ctx context.Context, env Env) ([]facts.Envelope, int64, error) {
	if env.DB == nil {
		return nil, 0, fmt.Errorf("fact store database is required")
	}

	var loaded []facts.Envelope
	var payloadBytes int64
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, pageBytes, err := listActiveRepositoryFactsPage(ctx, env, cursorObservedAt, cursorFactID)
		if err != nil {
			return nil, 0, err
		}
		loaded = append(loaded, page...)
		payloadBytes += pageBytes
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, payloadBytes, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func listActiveRepositoryFactsPage(
	ctx context.Context,
	env Env,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, int64, error) {
	query, err := ProtectedImpactStaticFactSQL(env.StaticSnapshot, ListActiveRepositoryFactsQuery)
	if err != nil {
		return nil, 0, err
	}
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	rows, err := env.DB.QueryContext(
		ctx,
		query,
		cursor,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list active repository facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	var payloadBytes int64
	for rows.Next() {
		envelope, size, scanErr := backfill.ScanFactEnvelopeWithPayloadSize(rows)
		if scanErr != nil {
			return nil, 0, fmt.Errorf("list active repository facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
		payloadBytes += int64(size)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list active repository facts: %w", err)
	}

	return loaded, payloadBytes, nil
}

// repositoryCatalogDomains is the closed label set for the
// eshu_dp_repository_catalog_load_* histograms: the reducer domains that read
// the catalog. Any other context value is recorded as "unknown".
var repositoryCatalogDomains = map[string]struct{}{
	string(reducercontract.DomainContainerImageIdentity):      {},
	string(reducercontract.DomainSupplyChainImpact):           {},
	string(reducercontract.DomainPackageSourceCorrelation):    {},
	string(reducercontract.DomainServiceCatalogCorrelation):   {},
	string(reducercontract.DomainSecurityAlertReconciliation): {},
}

// RecordRepositoryCatalogLoad records one successful repository catalog load
// on env.Instruments. It is a no-op when env.Instruments is nil.
func RecordRepositoryCatalogLoad(ctx context.Context, env Env, rows int, payloadBytes int64) {
	if env.Instruments == nil {
		return
	}
	domain := telemetry.RepositoryCatalogDomain(ctx)
	if _, ok := repositoryCatalogDomains[domain]; !ok {
		domain = "unknown"
	}
	attrs := metric.WithAttributes(telemetry.AttrDomain(domain))
	if env.Instruments.RepositoryCatalogLoadRows != nil {
		env.Instruments.RepositoryCatalogLoadRows.Record(ctx, int64(rows), attrs)
	}
	if env.Instruments.RepositoryCatalogLoadBytes != nil {
		env.Instruments.RepositoryCatalogLoadBytes.Record(ctx, payloadBytes, attrs)
	}
}
