// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	priorCatalogPackageKeysSQL = `
SELECT DISTINCT key_kind, ecosystem, lookup_key, cve_id
FROM vuln_catalog_package_index
WHERE scope_id = $1 AND generation_id <> $2`

	priorCatalogCPEKeysSQL = `
SELECT DISTINCT cpe_product_key, cve_id
FROM vuln_catalog_cpe_index
WHERE scope_id = $1 AND generation_id <> $2
  AND NOT unbounded_wildcard`

	priorCatalogSignalCVEsSQL = `
SELECT DISTINCT COALESCE(
    NULLIF(BTRIM(payload->>'cve_id'), ''),
    NULLIF(BTRIM(payload->>'cve'), ''),
    NULLIF(BTRIM(payload->>'advisory_id'), ''),
    ''
) AS cve_id
FROM fact_records
WHERE scope_id = $1
  AND generation_id = COALESCE((
      SELECT sg.generation_id
      FROM scope_generations AS sg
      WHERE sg.scope_id = $1
        AND sg.generation_id <> $2
        AND sg.activated_at IS NOT NULL
      ORDER BY sg.activated_at DESC, sg.generation_id DESC
      LIMIT 1
  ), '')
  AND NOT is_tombstone
  AND fact_kind = ANY($3::text[])`

	invalidateAssetsByPackageKeysSQL = `
SELECT DISTINCT k.asset_scope_id
FROM unnest($1::text[], $2::text[], $3::text[]) AS q(key_kind, ecosystem, lookup_key)
JOIN asset_dependency_keys AS k
  ON k.key_kind = q.key_kind
 AND k.ecosystem = q.ecosystem
 AND k.lookup_key = q.lookup_key
WHERE LEFT(k.asset_scope_id, 16) <> 'image://derived/'
ORDER BY k.asset_scope_id ASC`

	invalidateAssetsByCPEKeysSQL = `
SELECT DISTINCT k.asset_scope_id
FROM unnest($1::text[]) AS q(cpe_product_key)
JOIN asset_cpe_keys AS k
  ON k.cpe_product_key = q.cpe_product_key
WHERE LEFT(k.asset_scope_id, 16) <> 'image://derived/'
ORDER BY k.asset_scope_id ASC`

	invalidateAssetsByWinnersCVESQL = `
SELECT DISTINCT w.owner_scope_id
FROM supply_chain_impact_canonical_winners AS w
WHERE w.cve_id = ANY($1::text[])
  AND w.cve_id <> ''
  AND w.owner_scope_id <> ''
  AND LEFT(w.owner_scope_id, 16) <> 'image://derived/'
ORDER BY w.owner_scope_id ASC`

	// invalidateAssetsBySupportsCVESQL locates every active asset scope that
	// still holds a finding support for any affected CVE via a WITH RECURSIVE
	// loose index scan over supply_chain_impact_finding_supports_cve_scope_gen_idx
	// (migration 380). Canonical winners keep only one winning owner_scope_id per
	// converged key (#11103), so querying supports as well ensures losing
	// supporting scopes are also invalidated when EPSS, KEV, or other CVE-keyed
	// signals change or retract.
	invalidateAssetsBySupportsCVESQL = `
WITH RECURSIVE
lookup_cves(cve_id) AS MATERIALIZED (
    SELECT DISTINCT id FROM unnest($1::text[]) AS t(id) WHERE id <> ''
),
cve_pairs(cve_id, scope_id, generation_id) AS (
    SELECT first_row.cve_id, first_row.scope_id, first_row.generation_id
    FROM lookup_cves AS k
    CROSS JOIN LATERAL (
        SELECT s.cve_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.cve_id <> ''
          AND s.cve_id = k.cve_id
        ORDER BY s.cve_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS first_row
    UNION ALL
    SELECT next_row.cve_id, next_row.scope_id, next_row.generation_id
    FROM cve_pairs AS prev
    CROSS JOIN LATERAL (
        SELECT s.cve_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.cve_id <> ''
          AND s.cve_id = prev.cve_id
          AND (s.scope_id, s.generation_id) > (prev.scope_id, prev.generation_id)
        ORDER BY s.cve_id, s.scope_id, s.generation_id
        LIMIT 1
    ) AS next_row
)
SELECT DISTINCT c.scope_id
FROM cve_pairs AS c
JOIN ingestion_scopes AS sc
  ON sc.scope_id = c.scope_id
 AND sc.active_generation_id = c.generation_id
WHERE c.scope_id <> ''
  AND LEFT(c.scope_id, 16) <> 'image://derived/'
ORDER BY c.scope_id ASC`

	coalesceAssetDirtyTriggersSQL = `
INSERT INTO supply_chain_impact_asset_dirty_triggers (
    asset_scope_id,
    dirty_version,
    trigger_reason,
    source_scope_id,
    enqueued_at,
    updated_at,
    coalesced_count
)
SELECT
    t.asset_scope_id,
    1,
    $2,
    $3,
    NOW(),
    NOW(),
    1
FROM unnest($1::text[]) AS t(asset_scope_id)
ORDER BY t.asset_scope_id ASC
ON CONFLICT (asset_scope_id) DO UPDATE SET
    dirty_version   = supply_chain_impact_asset_dirty_triggers.dirty_version + 1,
    coalesced_count = supply_chain_impact_asset_dirty_triggers.coalesced_count + 1,
    trigger_reason  = CASE
        WHEN supply_chain_impact_asset_dirty_triggers.trigger_reason = 'stage2b1_backfill'
             OR EXCLUDED.trigger_reason = 'stage2b1_backfill'
        THEN 'stage2b1_backfill'
        WHEN EXCLUDED.trigger_reason <> '' THEN EXCLUDED.trigger_reason
        ELSE supply_chain_impact_asset_dirty_triggers.trigger_reason
    END,
    source_scope_id = CASE WHEN EXCLUDED.source_scope_id <> '' THEN EXCLUDED.source_scope_id ELSE supply_chain_impact_asset_dirty_triggers.source_scope_id END,
    updated_at      = NOW()
RETURNING asset_scope_id, (xmax = 0) AS inserted`
)

// SnapshotPriorCatalogKeys loads indexed keys and active signal CVEs from
// superseded generations of sourceScopeID before SyncVulnCatalogIndex replaces
// them so concurrent asset syncs and catalog invalidation never lose a wake.
func (s Store) SnapshotPriorCatalogKeys(
	ctx context.Context,
	sourceScopeID, generationID string,
) ([]supplychaincore.VulnCatalogPackageKey, []supplychaincore.VulnCatalogCPEKey, []string, error) {
	if s.DB == nil {
		return nil, nil, nil, errors.New("catalog/asset index store database is required")
	}
	sourceScopeID = strings.TrimSpace(sourceScopeID)
	generationID = strings.TrimSpace(generationID)
	if sourceScopeID == "" {
		return nil, nil, nil, nil
	}
	depSet := make(map[supplychaincore.AssetDependencyKey]struct{})
	cpeSet := make(map[string]struct{})
	cveSet := make(map[string]struct{})
	if err := s.mergePriorCatalogKeys(ctx, sourceScopeID, generationID, depSet, cpeSet, cveSet); err != nil {
		return nil, nil, nil, err
	}
	pkgKeys := make([]supplychaincore.VulnCatalogPackageKey, 0, len(depSet))
	for k := range depSet {
		pkgKeys = append(pkgKeys, supplychaincore.VulnCatalogPackageKey{
			KeyKind:   k.KeyKind,
			Ecosystem: k.Ecosystem,
			LookupKey: k.LookupKey,
		})
	}
	slices.SortFunc(pkgKeys, func(a, b supplychaincore.VulnCatalogPackageKey) int {
		return cmp.Or(cmp.Compare(a.KeyKind, b.KeyKind), cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.LookupKey, b.LookupKey))
	})
	cpeKeys := make([]supplychaincore.VulnCatalogCPEKey, 0, len(cpeSet))
	for prod := range cpeSet {
		cpeKeys = append(cpeKeys, supplychaincore.VulnCatalogCPEKey{CPEProductKey: prod})
	}
	slices.SortFunc(cpeKeys, func(a, b supplychaincore.VulnCatalogCPEKey) int {
		return cmp.Compare(a.CPEProductKey, b.CPEProductKey)
	})
	cves := make([]string, 0, len(cveSet))
	for cve := range cveSet {
		cves = append(cves, cve)
	}
	sort.Strings(cves)
	return pkgKeys, cpeKeys, cves, nil
}

// InvalidateImpactedAssets performs set-based SQL joins across
// asset_dependency_keys, asset_cpe_keys, and
// supply_chain_impact_canonical_winners (migration 431) — including keys and
// CVEs from superseded generations of sourceScopeID for retractions/narrowings
// — and coalesces all impacted non-derived owned asset scopes in sorted
// asset_scope_id ASC order into supply_chain_impact_asset_dirty_triggers.
func (s Store) InvalidateImpactedAssets(
	ctx context.Context,
	sourceScopeID, generationID, cause string,
	cveIDs []string,
	pkgKeys []supplychaincore.VulnCatalogPackageKey,
	cpeKeys []supplychaincore.VulnCatalogCPEKey,
) (supplychaincore.CatalogAssetInvalidationResult, error) {
	var res supplychaincore.CatalogAssetInvalidationResult
	if s.DB == nil {
		return res, errors.New("catalog/asset index store database is required")
	}
	sourceScopeID = strings.TrimSpace(sourceScopeID)
	generationID = strings.TrimSpace(generationID)

	depSet := make(map[supplychaincore.AssetDependencyKey]struct{}, len(pkgKeys))
	for _, k := range pkgKeys {
		if k.KeyKind != "" && k.LookupKey != "" {
			depSet[supplychaincore.AssetDependencyKey{KeyKind: k.KeyKind, Ecosystem: k.Ecosystem, LookupKey: k.LookupKey}] = struct{}{}
		}
	}
	cpeSet := make(map[string]struct{}, len(cpeKeys))
	for _, k := range cpeKeys {
		if !k.UnboundedWildcard && k.CPEProductKey != "" {
			cpeSet[k.CPEProductKey] = struct{}{}
		}
	}
	cveSet := make(map[string]struct{}, len(cveIDs))
	for _, id := range cveIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			cveSet[trimmed] = struct{}{}
		}
	}

	// Capture keys & CVEs from superseded generations of sourceScopeID so
	// advisory retractions or narrowings invalidate previously matching assets.
	if sourceScopeID != "" {
		if err := s.mergePriorCatalogKeys(ctx, sourceScopeID, generationID, depSet, cpeSet, cveSet); err != nil {
			return res, err
		}
	}

	allTargets := make(map[string]struct{})
	if len(depSet) > 0 {
		kinds := make([]string, 0, len(depSet))
		ecos := make([]string, 0, len(depSet))
		keys := make([]string, 0, len(depSet))
		for k := range depSet {
			kinds = append(kinds, k.KeyKind)
			ecos = append(ecos, k.Ecosystem)
			keys = append(keys, k.LookupKey)
		}
		scopes, err := queryStringColumn(ctx, s.DB, invalidateAssetsByPackageKeysSQL, array.Of(kinds), array.Of(ecos), array.Of(keys))
		if err != nil {
			return res, fmt.Errorf("invalidate assets by package index: %w", err)
		}
		for _, sc := range scopes {
			if sc != sourceScopeID && supplychaincore.IsAssetDirtyTriggerScope(sc) {
				res.PackageTargets++
				allTargets[sc] = struct{}{}
			}
		}
	}

	if len(cpeSet) > 0 {
		prods := sortedSetSlice(cpeSet)
		scopes, err := queryStringColumn(ctx, s.DB, invalidateAssetsByCPEKeysSQL, array.Of(prods))
		if err != nil {
			return res, fmt.Errorf("invalidate assets by cpe index: %w", err)
		}
		for _, sc := range scopes {
			if sc != sourceScopeID && supplychaincore.IsAssetDirtyTriggerScope(sc) {
				res.CPETargets++
				allTargets[sc] = struct{}{}
			}
		}
	}

	if len(cveSet) > 0 {
		cves := sortedSetSlice(cveSet)
		cveTargets := make(map[string]struct{})
		allowScope := supplychaincore.IsAssetDirtyTriggerScope
		if cause == supplychaincore.TriggerReasonSuppression {
			allowScope = supplychaincore.IsSuppressionInvalidationScope
		}
		scopes, err := queryStringColumn(ctx, s.DB, invalidateAssetsByWinnersCVESQL, array.Of(cves))
		if err != nil {
			return res, fmt.Errorf("invalidate assets by winners cve_owner_idx: %w", err)
		}
		for _, sc := range scopes {
			if sc != sourceScopeID && allowScope(sc) {
				cveTargets[sc] = struct{}{}
			}
		}
		supportScopes, err := queryStringColumn(ctx, s.DB, invalidateAssetsBySupportsCVESQL, array.Of(cves))
		if err != nil {
			return res, fmt.Errorf("invalidate assets by supports cve_scope_gen_idx: %w", err)
		}
		for _, sc := range supportScopes {
			if sc != sourceScopeID && allowScope(sc) {
				cveTargets[sc] = struct{}{}
			}
		}
		res.WinnersTargets = int64(len(cveTargets))
		for sc := range cveTargets {
			allTargets[sc] = struct{}{}
		}
	}

	if len(allTargets) == 0 {
		return res, nil
	}
	ordered := make([]string, 0, len(allTargets))
	for sc := range allTargets {
		ordered = append(ordered, sc)
	}
	sort.Strings(ordered)
	res.TotalTargets = int64(len(ordered))

	inserted, coalesced, err := s.coalesceDirtyTriggers(ctx, ordered, cause, sourceScopeID)
	if err != nil {
		return res, err
	}
	res.Inserted = inserted
	res.Coalesced = coalesced

	s.Instruments.RecordSupplyChainImpactAssetInvalidationTargets(ctx, telemetry.SupplyChainImpactAssetInvalidationSourcePackageIndex, res.PackageTargets)
	s.Instruments.RecordSupplyChainImpactAssetInvalidationTargets(ctx, telemetry.SupplyChainImpactAssetInvalidationSourceCPEIndex, res.CPETargets)
	s.Instruments.RecordSupplyChainImpactAssetInvalidationTargets(ctx, telemetry.SupplyChainImpactAssetInvalidationSourceWinnersCVEOwner, res.WinnersTargets)
	s.Instruments.RecordSupplyChainImpactAssetInvalidationTargets(ctx, telemetry.SupplyChainImpactAssetInvalidationSourceTotal, res.TotalTargets)
	return res, nil
}

func (s Store) mergePriorCatalogKeys(
	ctx context.Context,
	sourceScopeID, generationID string,
	depSet map[supplychaincore.AssetDependencyKey]struct{},
	cpeSet map[string]struct{},
	cveSet map[string]struct{},
) error {
	rows, err := s.DB.QueryContext(ctx, priorCatalogPackageKeysSQL, sourceScopeID, generationID)
	if err != nil {
		return fmt.Errorf("load prior vuln_catalog_package_index keys: %w", err)
	}
	for rows.Next() {
		var kind, eco, key, cve string
		if err := rows.Scan(&kind, &eco, &key, &cve); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan prior vuln_catalog_package_index key: %w", err)
		}
		if kind != "" && key != "" {
			depSet[supplychaincore.AssetDependencyKey{KeyKind: kind, Ecosystem: eco, LookupKey: key}] = struct{}{}
		}
		if cve != "" {
			cveSet[cve] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate prior vuln_catalog_package_index keys: %w", err)
	}
	_ = rows.Close()

	cpeRows, err := s.DB.QueryContext(ctx, priorCatalogCPEKeysSQL, sourceScopeID, generationID)
	if err != nil {
		return fmt.Errorf("load prior vuln_catalog_cpe_index keys: %w", err)
	}
	for cpeRows.Next() {
		var prod, cve string
		if err := cpeRows.Scan(&prod, &cve); err != nil {
			_ = cpeRows.Close()
			return fmt.Errorf("scan prior vuln_catalog_cpe_index key: %w", err)
		}
		if prod != "" {
			cpeSet[prod] = struct{}{}
		}
		if cve != "" {
			cveSet[cve] = struct{}{}
		}
	}
	if err := cpeRows.Err(); err != nil {
		_ = cpeRows.Close()
		return fmt.Errorf("iterate prior vuln_catalog_cpe_index keys: %w", err)
	}
	_ = cpeRows.Close()

	signalCVEs, err := queryStringColumn(ctx, s.DB, priorCatalogSignalCVEsSQL, sourceScopeID, generationID, array.Of([]string{
		chain.VulnerabilityCVEFactKind,
		chain.VulnerabilityEPSSScoreFactKind,
		chain.VulnerabilityKnownExploitedFactKind,
	}))
	if err != nil {
		return fmt.Errorf("load prior signal cves for %s: %w", sourceScopeID, err)
	}
	for _, cve := range signalCVEs {
		if trimmed := strings.TrimSpace(cve); trimmed != "" {
			cveSet[trimmed] = struct{}{}
		}
	}
	return nil
}

func (s Store) coalesceDirtyTriggers(ctx context.Context, orderedScopes []string, cause, sourceScopeID string) (inserted, coalesced int64, err error) {
	rows, err := s.DB.QueryContext(ctx, coalesceAssetDirtyTriggersSQL, array.Of(orderedScopes), strings.TrimSpace(cause), strings.TrimSpace(sourceScopeID))
	if err != nil {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeError, 1)
		return 0, 0, fmt.Errorf("coalesce asset dirty triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var scopeID string
		var wasInserted bool
		if err := rows.Scan(&scopeID, &wasInserted); err != nil {
			s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeError, 1)
			return 0, 0, fmt.Errorf("scan coalesced asset dirty trigger: %w", err)
		}
		if wasInserted {
			inserted++
		} else {
			coalesced++
		}
	}
	if err := rows.Err(); err != nil {
		s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeError, 1)
		return 0, 0, fmt.Errorf("coalesce asset dirty triggers: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeInserted, inserted)
	s.Instruments.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, telemetry.SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced, coalesced)
	return inserted, coalesced, nil
}

func queryStringColumn(ctx context.Context, q db.Queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
