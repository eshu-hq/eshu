<!-- docs-catalog
title: Outbound Endpoints and Egress Allowlist
description: Per-collector outbound host and port matrix, optional IdP/OTLP/LLM egress, Kubernetes NetworkPolicy classes, and air-gapped deployment notes.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# Outbound Endpoints and Egress Allowlist

Core Eshu sends **zero vendor telemetry, crash reports, or usage analytics** to
external services. All 21 optional collectors and 1 experimental collector are
**off by default**. Outbound network egress is required only for the source
systems, identity providers, telemetry sinks, or container registries you
explicitly enable.

## Per-Collector Outbound Matrix (23 Collectors)

### Core Repository Collector (1)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| Git (`git`) | `eshu-collector-git` | Configured Git host(s) (e.g., `github.com`, `gitlab.com`, or self-hosted Git) | HTTPS `443` or SSH `22` | Zero outbound calls in local filesystem mode. |

### Cloud and Infrastructure Collectors (6 — Optional, Off by Default)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| AWS Cloud (`aws`) | `eshu-collector-aws-cloud` | Regional AWS service endpoints (`*.amazonaws.com`, STS/IAM/EC2/ECS/EKS/S3/RDS/etc.) | HTTPS `443` | Allowlist only configured regions and services; supports VPC endpoints. |
| GCP Cloud (`gcp`) | `eshu-collector-gcp-cloud` | `cloudasset.googleapis.com`, `oauth2.googleapis.com` (ADC / metadata server in GCP) | HTTPS `443` | Read-only Cloud Asset Inventory APIs. |
| Azure Cloud (`azure`) | `eshu-collector-azure-cloud` | `management.azure.com`, `login.microsoftonline.com` | HTTPS `443` | Gated / not charted in standard deployment. |
| Kubernetes Live (`kubernetes_live`) | `eshu-collector-kubernetes-live` | Target Kubernetes API server (`<k8s-api-host>`) | HTTPS `443` / `6443` | In-cluster service IP or external cluster endpoint. |
| Terraform State (`terraform_state`) | `eshu-collector-terraform-state` | Configured S3/state backend (`s3.<region>.amazonaws.com` or custom endpoint) | HTTPS `443` | Zero egress when reading local state files; secrets redacted at intake. |
| Vault Live (`vault_live`) | `eshu-collector-vault-live` | Configured Vault cluster URL (`<vault-addr>`) | HTTPS `443` / `8200` | Metadata endpoints only; never reads KV `/data`. |

### Supply Chain and Registry Collectors (5 — Optional, Off by Default)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| OCI Registry (`oci_registry`) | `eshu-collector-oci-registry` | Configured OCI registries (e.g., `ghcr.io`, `*.dkr.ecr.*.amazonaws.com`, `registry-1.docker.io`, private registries) | HTTPS `443` | Reads tags, manifests, and OCI referrers. |
| Package Registry (`package_registry`) | `eshu-collector-package-registry` | Configured `metadata_url` or defaults: `registry.npmjs.org`, `pypi.org`, `proxy.golang.org`, `repo.maven.apache.org`, `api.nuget.org`, `repo.packagist.org`, `rubygems.org`, `api.github.com` | HTTPS `443` | Allowlist only the package ecosystems or internal mirrors you enable. |
| SBOM & Attestation (`sbom_attestation`) | `eshu-collector-sbom-attestation` | Configured HTTP(S) SBOM/attestation endpoints or OCI registries | HTTPS `443` | CycloneDX, SPDX, and in-toto metadata. |
| Vulnerability Intelligence (`vulnerability_intelligence`) | `eshu-collector-vulnerability-intelligence` | `www.cisa.gov` (KEV), `api.first.org` (EPSS), `api.osv.dev` & `storage.googleapis.com` (OSV / OSV delta), `services.nvd.nist.gov` & `nvd.nist.gov` (NVD API / 2.0 feeds), `api.github.com` (GHSA), `cveawg.mitre.org` (CVE List v5) | HTTPS `443` | Every source supports internal mirror/fallback URLs or cached offline artifacts. |
| Security Alerts (`security_alert`) | `eshu-collector-security-alerts` | `api.github.com` (or configured GitHub Enterprise Server API host) | HTTPS `443` | Allowlisted Dependabot alerts only. |

### Delivery, Work, and Document Collectors (6 — Optional, Off by Default)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| CI/CD Run (`ci_cd_run`) | `eshu-collector-cicd-run` | `api.github.com` (or GHES) and/or configured GitLab API host | HTTPS `443` | Runs inside component-extension collector host. |
| Jira (`jira`) | `eshu-collector-jira` | Configured Jira host (`<site>.atlassian.net` or self-hosted Jira) | HTTPS `443` | Read-only REST API v3. |
| PagerDuty (`pagerduty`) | `eshu-collector-pagerduty` | `api.pagerduty.com` (or configured EU/custom PagerDuty host) | HTTPS `443` | Bounded incidents, log entries, and change events. |
| Confluence (`documentation`) | `eshu-collector-confluence` | Configured Confluence host (`<site>.atlassian.net` or self-hosted Confluence) | HTTPS `443` | Read-only `GET` restricted to explicit space/page scope. |
| Document Import (`document_import`) | `eshu-collector-document-import` | **None** | None | Offline pinned Tesseract OCR over local artifact directory. |
| Media Import (`media_import`) | `eshu-collector-media-import` | **None** | None | Offline pinned whisper.cpp transcription over local WAV directory. |

### Observability Collectors (4 — Optional, Off by Default)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| Grafana (`grafana`) | `eshu-collector-grafana` | Configured Grafana URL | HTTPS `443` / `3000` | Dashboards, datasources, and rules metadata only. |
| Prometheus / Mimir (`prometheus_mimir`) | `eshu-collector-prometheus-mimir` | Configured Prometheus/Mimir URL | HTTPS `443` / `9090` | Active targets/rules metadata and timeseries proxy. |
| Loki (`loki`) | `eshu-collector-loki` | Configured Loki URL | HTTPS `443` / `3100` | Label, series, and ruler metadata only (never log streams). |
| Tempo (`tempo`) | `eshu-collector-tempo` | Configured Tempo URL | HTTPS `443` / `3200` | Tag and service metadata only (never raw traces/spans). |

### Experimental Collector (1 — Not Part of Standard Deployment)

| Collector (`collector_kind`) | Repository | Default / target outbound hosts | Protocol / Port | Notes |
| --- | --- | --- | --- | --- |
| Cloudflare (`cloudflare`) | `eshu-collector-cloudflare` | `api.cloudflare.com` (`/client/v4`) | HTTPS `443` | Experimental; disabled and excluded from standard installs. |

## Non-Collector Optional Egress

| Surface | When egress is needed | Target host / port |
| --- | --- | --- |
| Identity providers (`eshu-api`) | Only when OIDC, SAML, or GitHub SSO is enabled | Configured OIDC issuer/JWKS/token URLs, SAML metadata URLs, or `github.com` / `api.github.com` (`443`). |
| OTLP telemetry export | Only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set | Operator-configured OpenTelemetry Collector (`4317` gRPC / `4318` HTTP). |
| Semantic / LLM providers | **Off by default.** Shipped builds wire `semantic.DisabledProviderClient` and default local search embeddings to deterministic `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=auto_hash` (zero network). | Only your configured internal LLM gateway or explicitly policy-allowed provider under `ESHU_SEMANTIC_EXTRACTION_POLICY_JSON` (`443`). |
| Container image pulls | Deployment / upgrade time | `ghcr.io` (for `ghcr.io/eshu-hq/*`) or your private mirrored OCI registry (`443`). |

## Kubernetes NetworkPolicy and Policy Enforcement

The `eshu-deploy` Helm chart supports least-privilege egress via
`networkPolicy.egress.mode: restricted` with explicit destination selectors:

- **Internal cluster classes:** `dns` (UDP/TCP `53`), `datastores` (PostgreSQL
  TCP `5432`), `graph` (Neo4j Bolt TCP `7687`), and `internalServices` (TCP
  `8080`).
- **External egress classes (TCP `443`):** `classes.api`, `classes.mcp`,
  `classes.repoSync`, `classes.collectorProviders`, `classes.semanticProviders`,
  and `classes.extensions`.

Pair Kubernetes `NetworkPolicy` with application-layer allowlists so the
workflow coordinator refuses unplanned provider traffic before claiming work:
`ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON`,
`ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON`, and
`ESHU_SEMANTIC_EXTRACTION_POLICY_JSON`. Validate rendered NetworkPolicies using
the `eshu-deploy` NetworkPolicy egress verifier (see
[Hosted Governance Posture — Proof Gates](hosted-governance.md#proof-gates)).

## Air-Gapped and Offline Operation

Eshu's core code-intelligence, IaC parsing, and local SQLite code-graph paths
run completely offline with zero external internet access:

1. Mirror the pinned container images (`eshu`, `eshu-api`, `eshu-mcp`,
   `eshu-console`, `eshu-collector-git`, `eshu-workflow`, and any enabled
   collectors) into your internal OCI registry.
2. Point the Git collector at your internal Git server (or mounted workspaces)
   and leave optional cloud/SaaS collectors disabled.
3. For vulnerability intelligence in air-gapped networks, configure internal
   mirror URLs or offline cached advisory bundles instead of public feed hosts.
4. Keep `ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER=auto_hash` and leave semantic
   provider profiles unset so zero external LLM calls occur.

## Related Docs

- [Security and Data Boundary](security-and-data-boundary.md)
- [Hosted Governance Posture](hosted-governance.md)
- [Service Runtimes](../deployment/service-runtimes.md)
- [Threat Model (CNCF TAG Security Self-Assessment)](threat-model.md)
