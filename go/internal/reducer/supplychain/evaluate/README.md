# evaluate

Pure in-memory correlation index construction (`SupplyChainImpactIndex`) and
finding derivation (`BuildSupplyChainImpactFindings`,
`BuildAuthorizedScanImpactFindings`).

## Ownership

- `index.go`, `index_build.go`, `findings_build.go`, `impact_classify.go`,
  `missing_evidence.go`: fact indexing, quarantine accounting, finding
  classification, coalescing, and deterministic output ordering.
- `manifest_consumption.go`, `manifest_groups.go`: manifest/lockfile consumption
  matching and multi-version repository split (`CountMultiVersionRepositoryGroups`).
- `product.go`, `sbom_subjects.go`, `host_sbom_match.go`,
  `cpe_consumption_*.go`, `runtime.go`: NVD CPE product matching against image
  SBOMs, AMI/SSM host SBOMs, Maven coordinates, and SSM host applications.
- `os_advisory_*.go`, `os_package_advisory_load.go`, `representative_join.go`:
  OS upstream CVE filing, alias-component unioning, vendor release-line
  telemetry, and joinable representative selection.
- `derived_partition.go`, `derived_conflict.go`: authorized static-scan union
  and conflict gating.

## Dependencies

Tier 6 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`suppress`, `version`, `advisory`, `reach`, and sibling `cpe`/`ssm`/`lifecycle`
subpackages; performs zero database I/O.
