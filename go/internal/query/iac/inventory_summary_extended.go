// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
)

const stateResourceSummaryCTEs = `
active_state_resources AS (
  SELECT BTRIM(fact.scope_id) AS scope_id,
         COALESCE(NULLIF(BTRIM(snap.lineage), ''), '') AS lineage,
         COALESCE(NULLIF(BTRIM(fact.payload->>'address'), ''), '') AS address,
         COALESCE(
           NULLIF(BTRIM(fact.payload->>'type'), ''),
           NULLIF(BTRIM(fact.payload->>'resource_type'), ''),
           ''
         ) AS item_type,
         COALESCE(NULLIF(BTRIM(fact.payload->>'provider'), ''), '') AS provider_raw,
         COALESCE(
           NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''),
           NULLIF(BTRIM(fact.payload->>'repo_id'), ''),
           ''
         ) AS repo_id,
         CASE
           WHEN COALESCE(BTRIM(fact.payload->>'address'), '') LIKE 'module."%'
             THEN split_part(BTRIM(fact.payload->>'address'), '"', 2)
           WHEN COALESCE(BTRIM(fact.payload->>'address'), '') LIKE 'module.%'
             THEN split_part(split_part(substr(BTRIM(fact.payload->>'address'), 8), '.', 1), '[', 1)
           ELSE COALESCE(NULLIF(BTRIM(fact.payload->>'module'), ''), '')
         END AS module_name,
         generation.ingested_at,
         fact.fact_id
  FROM scope_generations AS generation
  JOIN fact_records AS fact
    ON fact.scope_id = generation.scope_id
   AND fact.generation_id = generation.generation_id
  LEFT JOIN LATERAL (
    SELECT COALESCE(NULLIF(BTRIM(sf.payload->>'lineage'), ''), '') AS lineage
    FROM fact_records AS sf
    WHERE sf.scope_id = fact.scope_id
      AND sf.generation_id = fact.generation_id
      AND sf.fact_kind = 'terraform_state_snapshot'
      AND sf.domain_family = 'cloud_infra'
      AND sf.is_tombstone = FALSE
    ORDER BY sf.fact_id DESC
    LIMIT 1
  ) AS snap ON TRUE
  WHERE generation.status = 'active'
    AND fact.fact_kind = 'terraform_state_resource'
    AND fact.domain_family = 'cloud_infra'
    AND fact.is_tombstone = FALSE
    AND COALESCE(NULLIF(BTRIM(fact.payload->>'address'), ''), '') <> ''
    AND (
      NOT $1::boolean
      OR COALESCE(
           NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''),
           NULLIF(BTRIM(fact.payload->>'repo_id'), ''),
           ''
         ) = ANY($2::text[])
      OR fact.scope_id = ANY($3::text[])
    )
),
normalized_state_resources AS (
  SELECT scope_id,
         lineage,
         address,
         item_type,
         COALESCE(
           NULLIF(
             LOWER(
               BTRIM(
                 CASE
                   WHEN strpos(provider_raw, '/') > 0
                     THEN split_part(
                       split_part(
                         split_part(provider_raw, '/', array_length(string_to_array(provider_raw, '/'), 1)),
                         '"]', 1
                       ),
                       '.', 1
                     )
                   WHEN provider_raw LIKE 'provider.%'
                     THEN split_part(substr(provider_raw, 10), '.', 1)
                   ELSE split_part(trim(both '"' FROM provider_raw), '.', 1)
                 END
               )
             ),
             ''
           ),
           NULLIF(LOWER(split_part(item_type, '_', 1)), ''),
           ''
         ) AS provider,
         module_name,
         CASE
           WHEN NOT $1::boolean OR repo_id = ANY($2::text[]) THEN repo_id
           ELSE ''
         END AS repo_id,
         ingested_at,
         fact_id
  FROM active_state_resources
),
deduped_state_resources AS (
  SELECT DISTINCT ON (scope_id, lineage, address)
         'state-resource' AS kind,
         item_type,
         provider,
         module_name,
         repo_id
  FROM normalized_state_resources
  ORDER BY scope_id, lineage, address, ingested_at DESC, fact_id DESC
)`

const extendedFacetSelectSQL = `
facet_counts AS (
  SELECT 'kind' AS dimension,
         kind,
         kind AS value,
         count(*)::bigint AS item_count
  FROM summary_iac
  GROUP BY kind
  UNION ALL
  SELECT 'type', kind, item_type, count(*)::bigint
  FROM summary_iac
  WHERE item_type <> ''
  GROUP BY kind, item_type
  UNION ALL
  SELECT 'provider', kind, provider, count(*)::bigint
  FROM summary_iac
  WHERE provider <> ''
  GROUP BY kind, provider
  UNION ALL
  SELECT 'module', '', module_name, count(*)::bigint
  FROM summary_iac
  WHERE module_name <> ''
  GROUP BY module_name
  UNION ALL
  SELECT 'repository', '', repo_id, count(*)::bigint
  FROM summary_iac
  WHERE repo_id <> ''
  GROUP BY repo_id
),
ranked_facets AS (
  SELECT dimension, kind, value, item_count,
         ROW_NUMBER() OVER (PARTITION BY dimension, kind ORDER BY item_count DESC, value) AS facet_rank
  FROM facet_counts
)
SELECT dimension, kind, value, item_count, facet_rank
FROM ranked_facets
WHERE dimension IN ('kind', 'type', 'provider', 'module', 'repository')
  AND facet_rank <= $4 + 1
ORDER BY dimension, kind, facet_rank`

const inventoryExtendedSummarySQL = currentInventoryCTE + `,` + stateResourceSummaryCTEs + `,
summary_iac AS (
  SELECT CASE entity_type
           WHEN 'TerraformResource' THEN 'resource'
           WHEN 'TerraformModule' THEN 'module'
           WHEN 'TerraformBackend' THEN 'backend'
           ELSE 'data-source'
         END AS kind,
         item_type,
         provider,
         module_name,
         repo_id
  FROM current_iac
  UNION ALL
  SELECT kind, item_type, provider, module_name, repo_id
  FROM deduped_state_resources
),` + extendedFacetSelectSQL

const stateResourceOnlySummarySQL = `WITH` + stateResourceSummaryCTEs + `,
summary_iac AS (
  SELECT kind, item_type, provider, module_name, repo_id
  FROM deduped_state_resources
),` + extendedFacetSelectSQL

// SummaryForKind returns bounded authoritative totals and selector facets for
// the requested kind. Legacy config kinds (resource, module, data-source)
// delegate to Summary so existing callers and the default B-7 snapshot keep
// their exact three-kind contract; extended kinds (backend, state-resource)
// include TerraformBackend and active deduplicated terraform_state_resource
// counts on both the read-model and active-inventory CTE paths.
func (s PostgresIaCInventoryStore) SummaryForKind(
	ctx context.Context,
	kind resourceKind,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (InventorySummary, error) {
	if !isExtendedSummaryKind(kind) {
		return s.Summary(ctx, access, limit)
	}
	summary := newExtendedIaCInventorySummary(limit)
	if s.db == nil {
		return summary, fmt.Errorf("IaC inventory database is required")
	}
	if useTable, err := s.readModelServes(ctx, access); err != nil {
		return summary, err
	} else if useTable {
		return s.summarizeExtendedTable(ctx, summary, access, limit)
	}
	rows, err := s.db.QueryContext(
		ctx,
		inventoryExtendedSummarySQL,
		access.Scoped(),
		access.GrantedRepositoryIDs(),
		access.GrantedScopeIDs(),
		limit,
	)
	if err != nil {
		return summary, fmt.Errorf("summarize extended active IaC inventory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var dimension, rawKind, value string
		var count, rank int
		if err := rows.Scan(&dimension, &rawKind, &value, &count, &rank); err != nil {
			return summary, fmt.Errorf("scan extended active IaC facet: %w", err)
		}
		applyInventoryFacetRow(&summary, dimension, rawKind, value, count, rank, limit)
	}
	if err := rows.Err(); err != nil {
		return summary, fmt.Errorf("summarize extended active IaC inventory: %w", err)
	}
	return summary, nil
}

func (s PostgresIaCInventoryStore) summarizeExtendedTable(
	ctx context.Context,
	summary InventorySummary,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (InventorySummary, error) {
	tableRows, err := inventory.SummarizeIaCEntities(ctx, s.db, iacReadModelLabels, limit)
	if err != nil {
		return summary, err
	}
	for _, row := range tableRows {
		applyInventoryFacetRow(&summary, row.Dimension, row.Kind, row.Value, row.Count, row.Rank, limit)
	}

	stateRows, err := s.db.QueryContext(
		ctx,
		stateResourceOnlySummarySQL,
		access.Scoped(),
		access.GrantedRepositoryIDs(),
		access.GrantedScopeIDs(),
		limit,
	)
	if err != nil {
		return summary, fmt.Errorf("summarize active terraform state resource facets: %w", err)
	}
	defer func() { _ = stateRows.Close() }()

	var extraModules, extraRepos []InventoryFacet
	for stateRows.Next() {
		var dimension, rawKind, value string
		var count, rank int
		if err := stateRows.Scan(&dimension, &rawKind, &value, &count, &rank); err != nil {
			return summary, fmt.Errorf("scan active terraform state resource facet: %w", err)
		}
		switch dimension {
		case "module":
			if rank > limit {
				summary.Truncated["modules"] = true
			} else {
				extraModules = append(extraModules, InventoryFacet{Value: value, Count: count})
			}
		case "repository":
			if rank > limit {
				summary.Truncated["repositories"] = true
			} else {
				extraRepos = append(extraRepos, InventoryFacet{Value: value, Count: count})
			}
		default:
			applyInventoryFacetRow(&summary, dimension, rawKind, value, count, rank, limit)
		}
	}
	if err := stateRows.Err(); err != nil {
		return summary, fmt.Errorf("summarize active terraform state resource facets: %w", err)
	}

	summary.Modules = mergeSharedInventoryFacets(summary.Modules, extraModules, limit, summary.Truncated, "modules")
	summary.Repositories = mergeSharedInventoryFacets(summary.Repositories, extraRepos, limit, summary.Truncated, "repositories")
	sortKindedInventoryFacets(summary.Types)
	sortKindedInventoryFacets(summary.Providers)
	return summary, nil
}

func mergeSharedInventoryFacets(
	base, extra []InventoryFacet,
	limit int,
	truncated map[string]bool,
	truncKey string,
) []InventoryFacet {
	if len(extra) == 0 {
		return base
	}
	counts := make(map[string]int, len(base)+len(extra))
	for _, f := range base {
		counts[f.Value] += f.Count
	}
	for _, f := range extra {
		counts[f.Value] += f.Count
	}
	out := make([]InventoryFacet, 0, len(counts))
	for value, count := range counts {
		out = append(out, InventoryFacet{Value: value, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	if len(out) > limit {
		truncated[truncKey] = true
		out = out[:limit]
	}
	return out
}

func sortKindedInventoryFacets(facets []InventoryFacet) {
	sort.Slice(facets, func(i, j int) bool {
		if facets[i].Kind != facets[j].Kind {
			return facets[i].Kind < facets[j].Kind
		}
		if facets[i].Count != facets[j].Count {
			return facets[i].Count > facets[j].Count
		}
		return facets[i].Value < facets[j].Value
	})
}
