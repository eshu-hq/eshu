# `storage/postgres/supply/chain/index`

Postgres storage and resumable backfill for `#11943` Stage 2B-1 normalized
vulnerability catalog and active asset key indexes.

## Contract

- **`Store`** implements `supplychaincore.SupplyChainImpactCatalogAssetIndexPort`:
  - `SyncVulnCatalogIndex`: atomically replaces normalized
    `vuln_catalog_package_index` (`manifest_name`, `package_id`, `purl_key`,
    `os_lookup`) and `vuln_catalog_cpe_index` rows for one `(scope_id,
    generation_id)` under sorted primary-key order.
  - `SyncAssetKeys`: atomically replaces active `asset_dependency_keys` and
    `asset_cpe_keys` for one `asset_scope_id` (updating `generation_id` and
    deleting keys no longer present) while explicitly refusing
    `image://derived/` scopes.
  - `LoadEffectiveAssetManifestEnvelopes`: loads a git asset scope's active
    repository fact and delta-overlaid (`#7797`) manifest dependency rows,
    reporting `refused=true` if a delta base is missing.
  - `LoadMatchingCatalogEnvelopes`: joins `vuln_catalog_package_index` and
    `vuln_catalog_cpe_index` against `ingestion_scopes.active_generation_id` to
    load matching active `vulnerability.affected_package`,
    `vulnerability.affected_product`, and sibling `vulnerability.cve` facts.
  - `InvalidateImpactedAssets`: performs set-based SQL joins across
    `asset_dependency_keys`, `asset_cpe_keys`, and
    `supply_chain_impact_canonical_winners`
    (`supply_chain_impact_winners_cve_owner_idx`, migration 429) — including
    prior-generation catalog keys for advisory retractions/narrowings — and
    coalesces impacted non-derived asset scopes in sorted `asset_scope_id ASC`
    order into `supply_chain_impact_asset_dirty_triggers`.
  - `IsAssetOwnedEvalReady` / `IsCutoverReady`: reads convergence markers from
    `supply_chain_impact_catalog_asset_index_state`.
- **`BackfillRunner`**: drives resumable chunked steps for
  `vuln_catalog_index_v1`, `asset_key_index_v1`, and `asset_owned_eval_v1` in
  `supply_chain_impact_catalog_asset_index_state`, emitting
  `eshu_dp_supply_chain_impact_asset_index_backfill_complete`.

## Lifecycles & Invariants

- `asset_dependency_keys` and `asset_cpe_keys` FK
  `ingestion_scopes(scope_id) ON DELETE CASCADE` (Census Disposition `3`), never
  `scope_generations(generation_id)`.
- `vuln_catalog_package_index` and `vuln_catalog_cpe_index` FK
  `scope_generations(generation_id) ON DELETE CASCADE` (Census Disposition `2d`)
  with dedicated `generation_id` indexes.
- `image://derived/` is excluded in both Go (`!strings.HasPrefix(s,
  "image://derived/")`) and SQL (`LEFT(s, 16) <> 'image://derived/'`).
