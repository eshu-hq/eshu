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
- `runtime.go`, `missing_evidence.go`: runtime context joins and missing
  evidence. CI/CD run correlation, deployment lanes, workload identity, and
  service catalog evidence attach by repository. A
  `reducer_kubernetes_correlation` image decision proves a finding's subject
  digest runs only when it is `exact`, not provenance-only, and resolved by a
  join mode the RUNS_IMAGE edge also promotes (`digest`,
  `owned_pod_cri_digest`). Such a finding becomes `deployed_image`, carries the
  decision as an evidence hop, and joins workloads and services through the
  image's single git source repository when its own `RepositoryID` is an OCI
  registry id. `RepositoryID` itself is never rewritten because it is part of
  the finding identity. Derived (tag), ambiguous, stale, rejected, unresolved,
  and provenance-only decisions for the digest attach nothing and are named in
  missing evidence.

## Dependencies

Tier 6 subpackage under `go/internal/reducer/supplychain`: depends on `finding`,
`suppress`, `version`, `advisory`, `reach`, and sibling `cpe`/`ssm`/`lifecycle`
subpackages, plus the sibling families `cicdrun`, `catalog/service`, and
`kubernetes/correlation` for their outcome vocabularies; performs zero database
I/O.
