# `storage/postgres/supply/chain/index`

Postgres storage and resumable backfill for `#11943` Stage 2B-1 normalized
vulnerability catalog and active asset key indexes.

## Contract

- **`Store`** implements `supplychaincore.SupplyChainImpactCatalogAssetIndexPort`:
  - `SnapshotPriorCatalogKeys`: reads superseded-generation catalog package/CPE
    keys and the latest activated generation's (`activated_at IS NOT NULL`)
    signal CVEs before `SyncVulnCatalogIndex` updates index state, eliminating
    the Read Committed lost-wake window between concurrent catalog sync and
    asset key evaluation.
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
    reporting `refused=true` when the generation is fenced (non-active) or an
    active delta generation's base cannot be resolved; internal backfill loading
    distinguishes transient generation fencing from deterministic
    active-generation delta refusal.
  - `LoadMatchingCatalogEnvelopes`: joins `vuln_catalog_package_index` and
    `vuln_catalog_cpe_index` against active `ingestion_scopes`
    (`status = 'active'` and `active_generation_id`) to load matching active
    `vulnerability.affected_package`, `vulnerability.affected_product`, and
    sibling `vulnerability.cve` facts.
  - `InvalidateImpactedAssets`: performs set-based SQL joins across
    `asset_dependency_keys`, `asset_cpe_keys`,
    `supply_chain_impact_canonical_winners`
    (`supply_chain_impact_winners_cve_owner_idx`, migration 431), and active
    `supply_chain_impact_finding_supports`
    (`supply_chain_impact_finding_supports_cve_scope_gen_idx`, migration 380,
    so non-winning supporting scopes sharing a converged canonical winner key
    are also invalidated on CVE-keyed signal updates) — including
    prior-generation catalog keys for advisory retractions/narrowings — and
    coalesces impacted non-derived asset scopes in sorted `asset_scope_id ASC`
    order into `supply_chain_impact_asset_dirty_triggers` without overwriting
    pending `'stage2b1_backfill'` trigger reasons.
  - `IsAssetOwnedEvalReady` / `IsCutoverReady`: reads convergence markers from
    `supply_chain_impact_catalog_asset_index_state` and requires (indexed via
    migrations 432–433) both zero pending `'stage2b1_backfill'` dirty triggers
    and zero unfinished `stage = 'reducer' AND domain = 'supply_chain_impact'`
    `fact_work_items` marked with `payload->>'stage2b1_backfill' = 'true'`.
- **`BackfillRunner`**: drives resumable chunked steps for
  `vuln_catalog_index_v1`, `asset_key_index_v1`, and (when
  `AssetOwnedEvaluationEnabled` is true) `asset_owned_eval_v1` over active
  scopes (`status = 'active'`), advancing past deterministic active-generation
  refused delta scopes without head-of-line stalling while fencing (without
  advancing the cursor or completing `asset_key_index_v1`) on superseded or
  concurrently rotated generations so the next step indexes the newly active
  generation, preserving engaged policy authority boundaries on non-derived
  scanner/OS scopes and recording progress in
  `supply_chain_impact_catalog_asset_index_state`, emitting
  `eshu_dp_supply_chain_impact_asset_index_backfill_complete`.
- **`Store.RetractLegacyVulnIntelSupportsBatch`**: drains quiescent
  `vuln-intel://` support rows in bounded WAL-paced batches (default 50
  `(scope_id, generation_id)` pairs and 1,000 rows per call) once
  `IsCutoverReady` is true, and refuses with
  `ErrLegacyVulnIntelRetractNotReady` before that. The pair-selection query
  filters `scope_id >= 'vuln-intel://' AND scope_id < 'vuln-intem'` plus a
  `LIKE 'vuln-intel://%'` re-check so the `(scope_id, generation_id)` btree
  serves an index range scan with no sequential scan. The alphabetical upper
  bound holds under both `C` and glibc `en_US.UTF-8` collations (punctuation
  is primary-ignorable under `en_US.UTF-8`, so the old `'vuln-intel::'`
  bound sorted `vuln-intel://...` rows out of range and returned zero rows).
  Each pair drains in per-chunk transactions — first the pair's
  conflict-domain advisory lock, then a delete bounded to the remaining row
  budget — through the writer's retraction CTE shape (delete plus
  `fact_retract` staging into `supply_chain_impact_winners_dirty_staging`,
  without the dead `cve_id`/`payload` RETURNING columns), so the keyed
  winners tick re-elects the active `image:`/`git-repository-scope:` copy or
  retires an orphaned `EMPTY_OWNER` winner without orphaning rows. Idempotent:
  a re-run with zero rows left reports `Complete: true`.

## Lifecycles & Invariants

- `asset_dependency_keys` and `asset_cpe_keys` FK
  `ingestion_scopes(scope_id) ON DELETE CASCADE` (Census Disposition `3`), never
  `scope_generations(generation_id)`.
- `vuln_catalog_package_index` and `vuln_catalog_cpe_index` FK
  `scope_generations(generation_id) ON DELETE CASCADE` (Census Disposition `2d`)
  with dedicated `generation_id` indexes.
- `image://derived/` is excluded in both Go (`!strings.HasPrefix(s,
  "image://derived/")`) and SQL (`LEFT(s, 16) <> 'image://derived/'`).
