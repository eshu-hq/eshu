<!-- docs-catalog
title: Security and Data Boundary
description: One-page CISO and security-reviewer brief covering data residency, read-only collector boundaries, secret handling, authentication, and audit controls.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# Security and Data Boundary

Use this brief when reviewing Eshu for security approval, data residency, or
least-privilege compliance. For detailed operator configuration and preflight
checks, see [Hosted Governance Posture](hosted-governance.md).

## 1. Data Residency and Zero Telemetry

- **100% self-hosted.** Every service, database (PostgreSQL and Neo4j), and
  collector runs inside your own VPC or Kubernetes cluster.
- **Zero vendor telemetry.** Eshu sends no usage analytics, crash reports, or
  source metadata to external endpoints. Optional OTLP/Prometheus telemetry
  exports only to targets you configure.
- **Offline-capable core.** Code indexing, IaC parsing, and air-gapped EOL
  runtime checks run without outbound internet calls once images and Git
  checkouts are available.

## 2. Read-Only Collector Trust Boundary

All 21 optional collectors and 1 experimental collector are **off by default**
(23 collectors total, including the 1 core Git collector). When enabled, each
collector is structurally constrained to observe and emit typed facts:

```mermaid
flowchart LR
  subgraph Customer["Your Systems"]
    Src["Git, Cloud, K8s,\nRegistries, Trackers"]
  end
  subgraph EshuVPC["Self-Hosted Eshu Boundary"]
    Coll["Read-Only Collectors\nambient IRSA / scoped tokens"] -->|"redacted facts only"| PG[("PostgreSQL\nauthoritative facts")]
    PG --> Red["Reducer\nsole cross-source graph writer"]
    Red --> Neo[("Neo4j\ncanonical graph")]
    PG & Neo --> API["eshu-api\nRBAC + audit + OIDC/SAML"]
  end
  Src -->|"read-only APIs"| Coll
```

- **No mutations.** Collectors never modify cloud resources, Kubernetes
  workloads, Terraform state, repositories, or incident tickets. Replatforming
  and Terraform import plans are read-only proposals.
- **No direct graph writes.** Hosted collectors and webhook listeners cannot
  write to Neo4j; only the core projector and reducer write graph state after
  schema validation.
- **Ambient workload identity.** Cloud collectors prefer workload identity
  (such as AWS IRSA or instance roles) with explicit account, region, and
  service allowlists rather than wildcard credentials.

## 3. Secret Handling and Redaction

- **Secret values are never stored.** The Vault collector inspects mount, auth,
  and policy metadata only and never reads secret values.
- **Automatic redaction at intake.** The Terraform-state collector and AWS
  scanners redact credential-shaped fields before committing facts to Postgres.
- **Metadata-only observability.** Grafana, Prometheus/Mimir, Loki, and Tempo
  collectors ingest dashboard, rule, target, and label/service metadata only —
  never raw log lines, metric samples, or trace payloads.
- **Accidental credential cleanup.** If a repository commits a secret file, use
  [Credential File Cleanup](../deployment/credential-file-cleanup.md) to purge
  indexed content and verify removal.

## 4. Authentication, Authorization, and Audit

- **SSO and MFA (MIT-licensed).** The Console supports OIDC, SAML, GitHub SSO,
  local accounts, and TOTP MFA out of the box. SCIM v2 directory provisioning
  and dedicated SIEM log streaming are not yet shipped (planned roadmap items);
  audit events are stored durably in Postgres and emitted via structured logs.
- **Fail-closed HTTP and MCP auth.** Shared deployments require authenticated
  requests (OIDC/SAML sessions, scoped API/MCP bearer tokens, or shared keys);
  unauthenticated HTTP MCP startup fails closed unless explicitly overridden
  for loopback development.
- **Role-based access and audit trails.** Operator and tenant roles separate
  administrative mutations (reindexing, repository retirement, token
  management) from read-only exploration, with durable audit logs and
  permission-scoped responses.
- **Honest refusal over guessing.** Every API and MCP response carries a truth
  label (`exact`, `derived`, `partial`, `fallback`) and explicitly reports
  `missing_evidence` or `unsupported_capability` instead of fabricating answers.

## 5. Related Security Documents

- [RBAC and Permission Model](rbac-and-permissions.md) — built-in roles, data
  classes, token tiers, and SSO/MFA boundaries
- [Audit Log Schema and SIEM Export](audit-log-schema.md) — PostgreSQL
  `governance_audit_events` schema, structured JSON logs, and SIEM ingestion
- [Outbound Endpoints and Egress Allowlist](egress-allowlist.md) — per-collector
  host/port allowlist, NetworkPolicy classes, and air-gap guidance
- [Threat Model (CNCF TAG Security Self-Assessment)](threat-model.md) — trust
  zones, attacker capabilities, mitigations, and explicit residual risks
- [Hosted Governance Posture](hosted-governance.md) — full operator governance
  checklist and semantic-provider egress controls
- [MCP Client Authentication](mcp-client-auth.md) — scoped token and OIDC setup
  for coding assistants
- [Hosted Retention and Deletion Policy](../reference/hosted-retention-deletion-policy.md)
  — repository retirement and data purge contracts
- [Vulnerability Disclosure (`SECURITY.md`)](https://github.com/eshu-hq/eshu/blob/main/SECURITY.md)
