# evidence

Active-evidence filter derivation, provenance expansion bounds, loader ports
and budget accounting, scoped-pass filtering, and Stage 2B catalog/asset key
extraction.

## Ownership

- `active_filter.go`, `active_expansion.go`, `criteria_bound.go`,
  `wildcard_filter.go`, `package_bound.go`: active-evidence filter construction
  and two-hop provenance bounds on criteria, wildcard CPE products, and
  package expansion.
- `loaders.go`, `loaded.go`, `truncation.go`, `rounds_cut_frontier.go`,
  `diagnostics.go`: `EvidenceLoader`, `SupplyChainImpactFactLoader` extension
  seams, envelope/byte budget tracking, headroom gauges, and round-cap frontier
  reporting.
- `manifest_dependency.go`, `repository.go`, `go_reachability_load.go`,
  `asset_dirty_trigger.go`: targeted stage loaders and Stage 2B normalized
  catalog/asset key extractors (`ExtractAssetKeys`, `ExtractVulnCatalogKeys`,
  `ExtractVulnInvalidationCVEIDs`).

## Dependencies

Tier 8 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`suppress`, `version`, `advisory`, `reach`, `evaluate`, and `writer`.
