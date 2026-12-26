<!-- docs-catalog
title: Supported Versions And Boundaries
description: Summarizes exact version ceilings, parser and resolver coverage, integration boundaries, and unparsed formats across Eshu.
type: reference
audience: practitioner, operator, maintainer
entrypoint: true
landing: false
-->

# Supported Versions And Boundaries

This page collects the concrete version ceilings, parser and resolver limits,
format restrictions, and integration boundaries that apply across Eshu today.
Use it as a single lookup when checking whether a specific provider version,
lockfile, SBOM format, or external API matches what Eshu parses and correlates.

Where a boundary is missing evidence rather than an error, Eshu keeps the gap
explicit through truth labels and readiness fields instead of assuming a clean
result. See [Truth Label Protocol](truth-label-protocol.md) and
[Capability Catalog](capability-catalog.md) for the wire contracts.

## At A Glance

| Surface | Current boundary | Detailed reference |
| --- | --- | --- |
| Terraform and HCL | 21 single-version schemas (6,236 resource types); HCL v2 `.tf` only; `.tofu` and `ephemeral` blocks are not parsed yet | [Terraform Provider Support](../guides/terraform-provider-schemas.md) |
| Source languages and SCIP | 30 parser rows (21 code, 2 HCL/IaC, 7 YAML/JSON config); 12 rows E2E `supported`; 13 dedicated call resolvers; SCIP requires external `scip-*` binaries on `PATH` | [Parser Support Matrix](../languages/support-maturity.md) |
| Package ecosystems and reachability | 13 dependency-coverage ecosystems; 6 package-registry metadata parsers; Go-only call-level `govulncheck` reachability | [Dependency Coverage](dependency-coverage.md) |
| SBOM, attestations, and OSV | JSON-only CycloneDX 1.4–1.6 and SPDX 2.2–2.3; bare in-toto SLSA v0.1/v0.2/v1 JSON; 5 OSV Linux distros | [Security Intelligence Source Coverage](security-intelligence-source-coverage.md) |
| External integrations | Cloud-only Jira v3 and Confluence v2; Git-file-only service catalogs; S3/local Terraform state v4 JSON; 17 live Kubernetes projector fact kinds (including 4 CRD kinds across 7 CRD families) | [Collector-Reducer Readiness](collector-reducer-readiness.md) |
| CLI and Console | `eshu-cli` (`v0.2.3+`) retains 4 core stubs (`admin`, `graph`, `watch`, `w`); Console serves 47 routes across 44 routed page components | [CLI Reference](cli-reference.md) |

## Terraform And HCL

Eshu bundles 21 single-version Terraform provider schemas totaling 6,236
resource types under `go/internal/terraformschema/schemas/`. Representative
bundled versions include `aws` `5.100.0` (1,526 types), `alicloud` `1.273.0`
(1,125 types), `azurerm` `4.66.0` (1,124 types), `google` `6.50.0` (1,096
types), and `kubernetes` `2.38.0` (82 types). See
[Terraform Provider Support](../guides/terraform-provider-schemas.md) for the
complete 21-provider table and refresh workflow.

| Boundary | Behavior |
| --- | --- |
| Bundled provider schemas | One committed schema version per provider (21 providers, 6,236 resource types). Schema-driven identity inference and relationship extraction run only for resource types present in that committed set. |
| Unlisted providers and newer major versions | Resources from unlisted providers or newer provider majors (such as AWS v6+ additions) still parse as HCL resources with `resource_category: "infrastructure"` fallback, but emit no schema-driven relationship evidence. |
| OpenTofu and newer HCL blocks | `.tofu` files and `ephemeral` blocks are not parsed yet. |

## Languages, Call Resolution, And SCIP

The [Parser Support Matrix](../languages/support-maturity.md) tracks 30 parser
rows in total: 20 tree-sitter programming languages plus TypeScript JSX
(`tsx`) make 21 code rows, alongside 2 HCL/IaC parsers (Terraform and
Terragrunt) and 7 YAML/JSON configuration parsers.

- **End-to-end maturity:** 12 of the 30 rows hold the E2E `supported` grade in
  the golden-corpus gate: 10 programming languages (`Dart`, `Go`, `Groovy`,
  `JavaScript`, `PHP`, `Python`, `Ruby`, `SQL`, `Swift`, `TypeScript`) plus 2
  HCL/IaC parsers (`Terraform`, `Terragrunt`). Among the remaining code rows,
  `Java` and `Scala` are `real-repo-validated` for real-repo validation and
  `fixture-backed` for E2E indexing, while the rest are `fixture-backed`.
- **Dedicated call resolvers:** 13 dedicated call-resolver packages cover 14
  code rows. Seven programming languages have no dedicated call resolver (`C`,
  `C++`, `C#`, `PHP`, `Ruby`, `Scala`, and `SQL`) and fall back to generic
  same-file, import, and repository-unique-name resolution.
- **SCIP enrichment:** SCIP (Source Code Intelligence Protocol) ingestion is
  opt-in enrichment for `go/internal/collector/repo/git`. It requires the
  external `scip-*` indexer binary (`scip-python`, `scip-typescript`,
  `scip-go`, `scip-rust`, `scip-java`, or `scip-clang`) on `PATH`. None of
  these `scip-*` binaries are bundled in Eshu Docker images; when absent,
  enrichment is skipped while native tree-sitter file coverage continues.

## Package Ecosystems And Reachability

Dependency manifest and lockfile parsing spans 13 ecosystems in
[Dependency Coverage](dependency-coverage.md): `cargo`, `composer`, `go`,
`gradle`, `hex`, `maven`, `npm`, `nuget`, `pub`, `pypi`, `rubygems`, `sbt`,
and `swift`.

| Dimension | Current scope | Explicit boundary |
| --- | --- | --- |
| Package registry metadata (`eshu-collector-package-registry`) | 6 registry metadata parsers: `npm`, `pypi`, `go`, `maven`, `nuget`, and `generic`. | Ecosystems without a dedicated registry parser do not receive native metadata enrichment beyond generic handling. |
| Call-level vulnerability reachability (`eshu-scanner-worker`) | Go `govulncheck` call-level reachability. | Go is the only ecosystem with call-level `govulncheck` reachability today; see [Go Reachability Operator Plan](../operate/go-reachability-operator-plan.md). |
| Unparsed lockfiles and manifests | Exact lockfiles and manifests listed as `covered` in [Dependency Coverage](dependency-coverage.md). | Excluded formats include Bun (`bun.lock`, `bun.lockb`), Gradle (`gradle.lockfile`), PDM (`pdm.lock`), Conda (`conda-lock.yml`, `environment.yml`), `go.sum` (checksum-only audit rows, never admitted as consumption), and `Package.swift`. |

Missing dependency evidence reports `missing_evidence` or `evidence_incomplete`
rather than a zero-findings verdict.

## SBOM, Attestations, VEX, And OSV

Supply-chain artifact ingestion in `eshu-collector-sbom-attestation` and
advisory ingestion in `eshu-collector-vulnerability-intelligence` enforce
strict format boundaries:

| Artifact or source | Accepted formats | Explicit exclusions |
| --- | --- | --- |
| CycloneDX SBOMs | JSON only, versions `1.4` through `1.6`. | XML and Protobuf CycloneDX encodings are excluded. |
| SPDX SBOMs | JSON only, versions `2.2` and `2.3` (`2.x`). | SPDX `3.0` JSON-LD, XML, tag-value, RDF, and YAML are excluded. |
| Provenance attestations | Bare in-toto JSON Statements carrying SLSA provenance `v0.1`, `v0.2`, or `v1`. | DSSE envelope unwrapping and cryptographic Sigstore/Cosign signature verification are absent. |
| Standalone SBOM attestation intake | `configured_source` ingestion in standalone `eshu-collector-sbom-attestation`. | `oci_referrer` ingestion is absent in standalone `eshu-collector-sbom-attestation`. |
| VEX and suppressions | Operator-recorded or ingested `vulnerability.suppression` facts (and outbound `eshu vuln-scan --export vex`). | Inbound OpenVEX, CSAF, and CycloneDX VEX document ingestion is absent. |
| OSV Linux distributions | 5 Linux distributions: `AlmaLinux`, `Alpine`, `Debian`, `Rocky Linux`, and `Ubuntu`. | Other Linux distributions rely on separate vendor or NVD paths where configured; binary-to-source package name mismatches (for example `libssl3` vs `openssl`) do not join automatically. |

## Integrations

| Integration | Accepted contract | Explicit boundary |
| --- | --- | --- |
| Jira | Jira Cloud REST API v3. | Jira Server and Jira Data Center are excluded. See [Jira Evidence](jira-evidence.md). |
| Confluence | Confluence Cloud REST API v2. | Confluence Data Center REST API v1 is excluded. |
| Service catalogs | Git-file provenance ingestion for Backstage (`catalog-info.yaml`), OpsLevel (`opslevel.yml`), and Cortex (`cortex.yaml`). | No hosted API collectors exist for Backstage, OpsLevel, or Cortex. |
| PagerDuty | Collects incidents, incident lifecycle, change events, and observed services and integrations. | PagerDuty webhooks act as freshness triggers only, not as an independent fact source. See [PagerDuty Evidence](pagerduty-evidence.md). |
| Terraform state collector | S3 and local file backends reading Terraform state v4 JSON, iterating all resource instances in each state snapshot. | Other remote state backends (such as Terraform Cloud/Enterprise, GCS, or Azure Blob) and pre-v4 state schemas are excluded. See [Terraform State Collector](../services/collector-terraform-state.md). |
| Kubernetes live objects projector | 17 live projector fact kinds (12 core Kubernetes object kinds, 1 warning kind, and 4 CRD kinds covering 7 CRD families across 18 static GVR segments plus dynamic Crossplane claims/XRs: Argo CD, Flux, Gateway API, External Secrets/CSI, Crossplane, Karpenter, and Grafana Operator). | Live CRDs outside those 7 families are not projected into dedicated typed facts. |
| Kubernetes Git YAML parsing | Dedicated walkers for Argo CD, Crossplane, Flux, Kustomize, and Prometheus Operator alongside standard Kubernetes workloads. | Other CRDs committed in Git YAML are handled generically without dedicated typed walkers. |

## CLI And Console Boundaries

- **CLI binary split (`eshu-cli` `v0.2.3+`):** Standalone `eshu-cli` ships
  full user CLI parity with zero deferred extraction stubs remaining. Four
  core-retained stubs (`admin`, `graph`, `watch`, and `w`) intentionally remain
  owned by the core `eshu` binary built from this repository. See
  [CLI Reference](cli-reference.md) for per-command ownership.
- **Console route surface:** The production Console serves 47 routes defined in
  `apps/console/src/appRoutePaths.ts`, backed by 44 distinct routed page
  components tracked in
  `go/internal/capabilitycatalog/data/surface-inventory.generated.json` (three
  detail routes share their list/workbench page component).

## Related Reference Pages

- [Capability Catalog](capability-catalog.md)
- [Terraform Provider Support](../guides/terraform-provider-schemas.md)
- [Parser Support Matrix](../languages/support-maturity.md)
- [Dependency Coverage](dependency-coverage.md)
- [Security Intelligence Source Coverage](security-intelligence-source-coverage.md)
- [Collector-Reducer Readiness](collector-reducer-readiness.md)
- [CLI Reference](cli-reference.md)
