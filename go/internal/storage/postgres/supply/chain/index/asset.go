// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	upsertAssetDependencyKeysSQL = `
INSERT INTO asset_dependency_keys (
    asset_scope_id, generation_id, key_kind, ecosystem, lookup_key, updated_at
)
SELECT
    $1, $2, t.key_kind, t.ecosystem, t.lookup_key, NOW()
FROM unnest($3::text[], $4::text[], $5::text[])
    AS t(key_kind, ecosystem, lookup_key)
ORDER BY t.key_kind, t.ecosystem, t.lookup_key
ON CONFLICT (asset_scope_id, key_kind, ecosystem, lookup_key) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    updated_at    = NOW()`

	deleteStaleAssetDependencyKeysSQL = `
DELETE FROM asset_dependency_keys AS k
WHERE k.asset_scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[], $4::text[])
          AS cur(key_kind, ecosystem, lookup_key)
      WHERE cur.key_kind = k.key_kind
        AND cur.ecosystem = k.ecosystem
        AND cur.lookup_key = k.lookup_key
  )`

	deleteAllAssetDependencyKeysSQL = `
DELETE FROM asset_dependency_keys
WHERE asset_scope_id = $1`

	upsertAssetCPEKeysSQL = `
INSERT INTO asset_cpe_keys (
    asset_scope_id, generation_id, cpe_product_key, cpe, version, updated_at
)
SELECT
    $1, $2, t.cpe_product_key, t.cpe, t.version, NOW()
FROM unnest($3::text[], $4::text[], $5::text[])
    AS t(cpe_product_key, cpe, version)
ORDER BY t.cpe_product_key, t.cpe
ON CONFLICT (asset_scope_id, cpe_product_key, cpe) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    version       = EXCLUDED.version,
    updated_at    = NOW()`

	deleteStaleAssetCPEKeysSQL = `
DELETE FROM asset_cpe_keys AS k
WHERE k.asset_scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[]) AS cur(cpe_product_key, cpe)
      WHERE cur.cpe_product_key = k.cpe_product_key
        AND cur.cpe = k.cpe
  )`

	deleteAllAssetCPEKeysSQL = `
DELETE FROM asset_cpe_keys
WHERE asset_scope_id = $1`

	advisoryLockAssetKeysSQL = `SELECT pg_advisory_xact_lock(hashtextextended('eshu_asset_keys:' || $1, 0))`

	checkAssetScopeActiveGenSQL = `
SELECT COALESCE(BTRIM(active_generation_id), ''), COALESCE(BTRIM(status), '')
FROM ingestion_scopes
WHERE scope_id = $1`

	isActiveAssetScopeGenSQL = `
SELECT EXISTS (
    SELECT 1
    FROM ingestion_scopes
    WHERE scope_id = $1
      AND status = 'active'
      AND active_generation_id = $2
)`

	loadAssetRepoFactsSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind IN ('repository', 'repositoryFact')
ORDER BY fact.fact_id`

	loadAssetManifestDepsSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND fact.payload->>'entity_type' = 'Variable'
  AND (
      (fact.payload->'entity_metadata'->>'config_kind') = 'dependency'
      OR (fact.payload->>'config_kind') = 'dependency'
  )
ORDER BY fact.fact_id`

	loadDeltaBaseGenerationSQL = `
SELECT base.generation_id
FROM scope_generations AS cur
JOIN scope_generations AS base
  ON base.scope_id = cur.scope_id
 AND base.is_delta = FALSE
 AND base.activated_at IS NOT NULL
 AND base.source_commit_sha = COALESCE(NULLIF(cur.delta_union_base_commit_sha, ''), cur.delta_baseline_commit_sha)
WHERE cur.scope_id = $1
  AND cur.generation_id = $2
  AND cur.is_delta = TRUE
  AND COALESCE(NULLIF(cur.delta_union_base_commit_sha, ''), cur.delta_baseline_commit_sha) <> ''
ORDER BY base.ingested_at DESC, base.generation_id DESC
LIMIT 1`
)

// SyncAssetKeys atomically updates asset_dependency_keys and asset_cpe_keys for
// assetScopeID (updating generation_id in place and deleting stale keys no
// longer present). Derived image scopes (image://derived/) are refused.
func (s Store) SyncAssetKeys(
	ctx context.Context,
	assetScopeID, generationID string,
	depKeys []supplychaincore.AssetDependencyKey,
	cpeKeys []supplychaincore.AssetCPEKey,
) (written, deleted int64, err error) {
	written, deleted, _, err = s.syncAssetKeys(ctx, assetScopeID, generationID, depKeys, cpeKeys)
	return written, deleted, err
}

func (s Store) syncAssetKeys(
	ctx context.Context,
	assetScopeID, generationID string,
	depKeys []supplychaincore.AssetDependencyKey,
	cpeKeys []supplychaincore.AssetCPEKey,
) (written, deleted int64, fenced bool, err error) {
	if s.DB == nil {
		return 0, 0, false, errors.New("catalog/asset index store database is required")
	}
	assetScopeID = strings.TrimSpace(assetScopeID)
	generationID = strings.TrimSpace(generationID)
	if assetScopeID == "" || strings.HasPrefix(assetScopeID, derivedImageScopePrefix) || !supplychaincore.IsAssetDirtyTriggerScope(assetScopeID) {
		return 0, 0, false, fmt.Errorf("asset_scope_id %q is not an owned non-derived asset scope", assetScopeID)
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return 0, 0, false, errors.New("catalog/asset index store requires a transaction beginner")
	}
	started := time.Now()
	tx, err := beginner.Begin(ctx)
	if err != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, false, fmt.Errorf("begin asset keys sync tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, lockErr := tx.ExecContext(ctx, advisoryLockAssetKeysSQL, assetScopeID); lockErr != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, false, fmt.Errorf("lock asset_scope_id %q: %w", assetScopeID, lockErr)
	}
	var activeGenID, scopeStatus string
	fenceRows, fenceErr := tx.QueryContext(ctx, checkAssetScopeActiveGenSQL, assetScopeID)
	if fenceErr != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, false, fmt.Errorf("check asset_scope_id active generation: %w", fenceErr)
	}
	hasScope := fenceRows.Next()
	if hasScope {
		if scanErr := fenceRows.Scan(&activeGenID, &scopeStatus); scanErr != nil {
			_ = fenceRows.Close()
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("scan asset_scope_id active generation: %w", scanErr)
		}
	}
	if rowsErr := fenceRows.Err(); rowsErr != nil {
		_ = fenceRows.Close()
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, false, fmt.Errorf("read asset_scope_id active generation: %w", rowsErr)
	}
	_ = fenceRows.Close()
	if !hasScope || scopeStatus != "active" || (generationID != "" && activeGenID != generationID) {
		// Fenced out by newer/inactive scope generation: never overwrite or wipe newer keys.
		return 0, 0, true, nil
	}

	sortedDepKeys := slices.Clone(depKeys)
	slices.SortFunc(sortedDepKeys, func(a, b supplychaincore.AssetDependencyKey) int {
		return cmp.Or(cmp.Compare(a.KeyKind, b.KeyKind), cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.LookupKey, b.LookupKey))
	})
	depKeys = sortedDepKeys
	sortedCPEKeys := slices.Clone(cpeKeys)
	slices.SortFunc(sortedCPEKeys, func(a, b supplychaincore.AssetCPEKey) int {
		return cmp.Or(cmp.Compare(a.CPEProductKey, b.CPEProductKey), cmp.Compare(a.CPE, b.CPE), cmp.Compare(a.Version, b.Version))
	})
	cpeKeys = sortedCPEKeys

	if len(depKeys) == 0 {
		res, execErr := tx.ExecContext(ctx, deleteAllAssetDependencyKeysSQL, assetScopeID)
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("delete all asset_dependency_keys: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted += n
		}
	} else {
		kinds := make([]string, len(depKeys))
		ecos := make([]string, len(depKeys))
		keys := make([]string, len(depKeys))
		for i, k := range depKeys {
			kinds[i] = k.KeyKind
			ecos[i] = k.Ecosystem
			keys[i] = k.LookupKey
		}
		res, execErr := tx.ExecContext(ctx, upsertAssetDependencyKeysSQL, assetScopeID, generationID, array.Of(kinds), array.Of(ecos), array.Of(keys))
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("upsert asset_dependency_keys: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			written += n
		}
		delRes, execErr := tx.ExecContext(ctx, deleteStaleAssetDependencyKeysSQL, assetScopeID, array.Of(kinds), array.Of(ecos), array.Of(keys))
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("delete stale asset_dependency_keys: %w", execErr)
		}
		if n, _ := delRes.RowsAffected(); n > 0 {
			deleted += n
		}
	}

	if len(cpeKeys) == 0 {
		res, execErr := tx.ExecContext(ctx, deleteAllAssetCPEKeysSQL, assetScopeID)
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("delete all asset_cpe_keys: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted += n
		}
	} else {
		products := make([]string, len(cpeKeys))
		cpes := make([]string, len(cpeKeys))
		versions := make([]string, len(cpeKeys))
		for i, k := range cpeKeys {
			products[i] = k.CPEProductKey
			cpes[i] = k.CPE
			versions[i] = k.Version
		}
		res, execErr := tx.ExecContext(ctx, upsertAssetCPEKeysSQL, assetScopeID, generationID, array.Of(products), array.Of(cpes), array.Of(versions))
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("upsert asset_cpe_keys: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			written += n
		}
		delRes, execErr := tx.ExecContext(ctx, deleteStaleAssetCPEKeysSQL, assetScopeID, array.Of(products), array.Of(cpes))
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, false, fmt.Errorf("delete stale asset_cpe_keys: %w", execErr)
		}
		if n, _ := delRes.RowsAffected(); n > 0 {
			deleted += n
		}
	}

	if err := tx.Commit(); err != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, false, fmt.Errorf("commit asset keys sync tx: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, time.Since(started))
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeWritten, written)
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetAssetKeys, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeDeleted, deleted)
	return written, deleted, false, nil
}

type effectiveManifestLoadStatus uint8

const (
	effectiveManifestLoaded effectiveManifestLoadStatus = iota
	effectiveManifestRefused
	effectiveManifestFenced
)

// LoadEffectiveAssetManifestEnvelopes returns the active repository fact and
// effective delta-overlaid (#7797) live git manifest dependency rows for one
// git asset scope generation. Returns refused=true if the generation is no
// longer active/current or if an active delta generation's base cannot be
// resolved.
func (s Store) LoadEffectiveAssetManifestEnvelopes(
	ctx context.Context,
	scopeID, generationID string,
) ([]facts.Envelope, bool, error) {
	envs, status, err := s.loadEffectiveAssetManifestEnvelopes(ctx, scopeID, generationID)
	return envs, status != effectiveManifestLoaded, err
}

// loadEffectiveAssetManifestEnvelopes distinguishes transient generation
// fencing (effectiveManifestFenced: generation superseded, pending, or rotated
// away mid-read) from deterministic active-generation delta refusal
// (effectiveManifestRefused: generation remains active yet its delta base
// cannot be resolved or its manifest chain is degraded).
func (s Store) loadEffectiveAssetManifestEnvelopes(
	ctx context.Context,
	scopeID, generationID string,
) ([]facts.Envelope, effectiveManifestLoadStatus, error) {
	if s.DB == nil {
		return nil, effectiveManifestLoaded, errors.New("catalog/asset index store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return nil, effectiveManifestLoaded, nil
	}
	if s.ManifestReader != nil {
		gen, err := s.ManifestReader.ReadManifestDependencyGeneration(ctx, scopeID, generationID)
		if err != nil {
			if active, activeErr := queryIsActiveScopeGeneration(ctx, s.DB, scopeID, generationID); activeErr == nil && !active {
				return nil, effectiveManifestFenced, nil
			}
			return nil, effectiveManifestLoaded, err
		}
		if gen.Activation != supplychaincore.ManifestGenerationActive {
			return nil, effectiveManifestFenced, nil
		}
		if gen.Current.BaseMissing || gen.Degraded {
			status, statusErr := classifyManifestGenerationRefusal(ctx, s.DB, scopeID, generationID)
			return nil, status, statusErr
		}
		return overlayEffectiveManifestRows(gen.Current.Base, gen.Current.Rows), effectiveManifestLoaded, nil
	}
	active, err := queryIsActiveScopeGeneration(ctx, s.DB, scopeID, generationID)
	if err != nil {
		return nil, effectiveManifestLoaded, err
	}
	if !active {
		return nil, effectiveManifestFenced, nil
	}
	curRows, err := loadRawManifestRows(ctx, s.DB, scopeID, generationID)
	if err != nil {
		return nil, effectiveManifestLoaded, err
	}
	if !facts.ParseDeltaScope(curRows).IsDelta {
		return filterLiveEnvelopes(curRows), effectiveManifestLoaded, nil
	}
	baseGenID, err := queryDeltaBaseGenerationID(ctx, s.DB, scopeID, generationID)
	if err != nil {
		return nil, effectiveManifestLoaded, err
	}
	if baseGenID == "" {
		status, statusErr := classifyManifestGenerationRefusal(ctx, s.DB, scopeID, generationID)
		return nil, status, statusErr
	}
	baseRows, err := loadRawManifestRows(ctx, s.DB, scopeID, baseGenID)
	if err != nil {
		return nil, effectiveManifestLoaded, err
	}
	return overlayEffectiveManifestRows(baseRows, curRows), effectiveManifestLoaded, nil
}

func classifyManifestGenerationRefusal(
	ctx context.Context,
	q db.Queryer,
	scopeID, generationID string,
) (effectiveManifestLoadStatus, error) {
	active, err := queryIsActiveScopeGeneration(ctx, q, scopeID, generationID)
	if err != nil {
		return effectiveManifestLoaded, err
	}
	if !active {
		return effectiveManifestFenced, nil
	}
	return effectiveManifestRefused, nil
}

func overlayEffectiveManifestRows(baseRows, curRows []facts.Envelope) []facts.Envelope {
	delta := facts.ParseDeltaScope(curRows)
	if !delta.IsDelta {
		return filterLiveEnvelopes(curRows)
	}
	return filterLiveEnvelopes(facts.OverlayDeltaBase(baseRows, curRows, delta))
}

func filterLiveEnvelopes(rows []facts.Envelope) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(rows))
	for _, env := range rows {
		if env.IsTombstone {
			continue
		}
		out = append(out, env)
	}
	return out
}

func loadRawManifestRows(ctx context.Context, q db.Queryer, scopeID, generationID string) ([]facts.Envelope, error) {
	repos, err := queryFactEnvelopes(ctx, q, loadAssetRepoFactsSQL, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("load asset repository facts: %w", err)
	}
	deps, err := queryFactEnvelopes(ctx, q, loadAssetManifestDepsSQL, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("load asset manifest dependency facts: %w", err)
	}
	return append(repos, deps...), nil
}

func queryIsActiveScopeGeneration(ctx context.Context, q db.Queryer, scopeID, generationID string) (bool, error) {
	rows, err := q.QueryContext(ctx, isActiveAssetScopeGenSQL, scopeID, generationID)
	if err != nil {
		return false, fmt.Errorf("check active scope generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var active bool
	if rows.Next() {
		if err := rows.Scan(&active); err != nil {
			return false, fmt.Errorf("scan active scope generation: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check active scope generation: %w", err)
	}
	return active, nil
}

func queryDeltaBaseGenerationID(ctx context.Context, q db.Queryer, scopeID, generationID string) (string, error) {
	rows, err := q.QueryContext(ctx, loadDeltaBaseGenerationSQL, scopeID, generationID)
	if err != nil {
		return "", fmt.Errorf("resolve delta base generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var baseGenID string
	if rows.Next() {
		if err := rows.Scan(&baseGenID); err != nil {
			return "", fmt.Errorf("scan delta base generation: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("resolve delta base generation: %w", err)
	}
	return strings.TrimSpace(baseGenID), nil
}
