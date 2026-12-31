<!-- docs-catalog
title: Threat Model (CNCF TAG Security Self-Assessment)
description: Concise CNCF TAG Security self-assessment covering Eshu trust zones, data flows, attacker capabilities, security controls, and residual risks.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# Threat Model (CNCF TAG Security Self-Assessment)

This page provides a concise security self-assessment following the
[CNCF TAG Security Self-Assessment](https://tag-security.cncf.io/community/assessments/guide/self-assessment/)
structure for enterprise security reviews. For vulnerability disclosure and
response SLAs, see
[`SECURITY.md`](https://github.com/eshu-hq/eshu/blob/main/SECURITY.md).

## 1. Metadata and Scope

| Attribute | Value |
| --- | --- |
| Project | Eshu (self-hosted context graph for engineering, security, and platform teams) |
| Repositories in scope | `eshu` (core data plane), `eshu-api`, `eshu-mcp`, `eshu-console`, `eshu-workflow`, `eshu-webhook`, `eshu-deploy`, and read-only collector satellites |
| License | MIT (including SSO, MFA, RBAC, and audit logging) |
| Deployment model | 100% self-hosted (Docker Compose or Kubernetes/Helm inside customer VPC); zero vendor telemetry |
| Disclosure channel | [GitHub Private Vulnerability Reporting](https://github.com/eshu-hq/eshu/security/advisories/new) (initial ack <= 2 business days, triage <= 5 business days, Critical/High patch target 14–30 days) |

## 2. System Boundaries and Trust Zones

```mermaid
flowchart LR
  subgraph Z0["Zone 0: Customer Systems & IdPs"]
    Src["Git, Cloud, K8s,\nRegistries, Trackers"]
    IdP["OIDC / SAML / GitHub IdP"]
  end
  subgraph Z1["Zone 1: Clients"]
    UI["Console Browser"]
    MCP["AI Assistants / CLI"]
  end
  subgraph Z2["Zone 2: Read & Auth Plane"]
    API["eshu-api (distroless:nonroot)\nRBAC, SSO/MFA, CSRF, audit"]
    MCPS["eshu-mcp (distroless:nonroot)\nRead-only MCP tools"]
  end
  subgraph Z3["Zone 3: Collection & Intake"]
    WH["eshu-webhook\nSignature verify only"]
    Coll["Read-only collectors\n(off by default)"]
  end
  subgraph Z4["Zone 4: Core Write & Reduction"]
    Ing["eshu-ingester (UID 10001)"]
    Red["eshu-reducer (UID 10001)\nSole cross-source graph writer"]
  end
  subgraph Z5["Zone 5: Data Stores"]
    PG[("PostgreSQL 18\nFacts, queues, auth, audit")]
    Neo[("Neo4j 5.23+\nCanonical graph")]
  end
  UI & MCP -->|"TLS + auth"| API & MCPS
  API <-->|"OIDC/SAML"| IdP
  Src -->|"read-only APIs"| Coll
  Src -->|"signed webhooks"| WH
  WH -->|"ClusterIP + bearer"| Ing
  Coll -->|"redacted facts"| Ing
  Ing --> PG
  PG --> Red --> Neo
  PG & Neo -->|"read-only guarded pool"| API & MCPS
  API -->|"auth + audit writes"| PG
```

- **Zone 0 (External / Customer Sources & IdPs):** Untrusted input payloads
  (code, IaC, cloud metadata, tickets, webhooks) and authoritative external
  identity providers.
- **Zone 1 (Clients):** Browsers (`eshu-console`), coding assistants (MCP), and
  CLI/automation callers.
- **Zone 2 (Read & Auth Plane):** `eshu-api` and `eshu-mcp` authenticate every
  caller, enforce RBAC/scoped grants, append audit events, and run read-only
  queries over guarded reader pools (`default_transaction_read_only=on`).
- **Zone 3 (Collection & Webhook Intake):** `eshu-webhook` verifies provider
  signatures and forwards durable triggers without parsing code or writing to
  Neo4j. Optional collectors observe external systems read-only and emit typed
  facts.
- **Zone 4 (Core Write & Reduction Plane):** `eshu-ingester` validates and
  persists facts; `eshu-reducer` is the sole cross-source graph writer.
- **Zone 5 (Data Stores):** PostgreSQL stores authoritative facts, queues,
  hashed credentials/sessions, and `governance_audit_events`; Neo4j stores the
  rebuildable canonical graph.

## 3. Assets Protected

1. **Source code and IaC content** indexed into `content_files`,
   `content_entities`, and `fact_records`.
2. **Cloud, Kubernetes, IAM, and supply-chain topology metadata** stored in
   PostgreSQL and Neo4j.
3. **Authentication secrets and user credentials** (API/MCP tokens, browser
   session cookies, MFA secrets, IdP client secrets, signing keys).
4. **Customer secrets accidentally committed to repositories or Terraform
   state** (must be excluded, redacted, or purged via
   [Credential File Cleanup](../deployment/credential-file-cleanup.md)).
5. **Governance audit logs** (`governance_audit_events`) proving who accessed
   or mutated what.

## 4. Attacker Capabilities and Mitigations

| Threat / Attacker capability | Implemented mitigations |
| --- | --- |
| **Unauthenticated network access to API or MCP** | Fail-closed auth on `/api/v0/*` and MCP HTTP transports (`401` on missing/invalid creds; MCP refuses keyless HTTP startup unless `ESHU_MCP_ALLOW_UNAUTHENTICATED=true`). ClusterIP services by default; `pprof` restricted to private loopback (`verify-hosted-security-posture.sh` fails closed on public pprof or inline secret values). |
| **Privilege escalation / cross-tenant data access** | Built-in RBAC separates `tenant_admin` from sensitive-data classes; personal tokens cannot exceed issuer grants; `ESHU_SCOPED_TOKENS_FILE` and `identity_token_metadata` enforce repo/scope grants; `hosted_multi_tenant` refuses `all_scopes` tokens on grant-bound routes and MCP transport (`403`); out-of-grant selectors return `not_found` (no existence leak); `X-Eshu-CSRF` required on unsafe cookie requests. |
| **SAML assertion forgery / parser DoS** | Linked against `github.com/crewjam/saml v0.5.2` (fixing nil-pointer panics and foreign-namespace NameID spoofing) with strict audience/bearer checks, fail-closed metadata refresh, panic recovery (`401` + `assertion_invalid` audit + `eshu_dp_query_saml_verifier_panics_total`), and CI `govulncheck`. |
| **Collector mutating customer cloud or poisoning graph** | All 21 optional + 1 experimental collectors are off by default, structurally read-only, and cannot write Neo4j directly. Application-layer egress policies (`ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON`, `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON`) pair with Kubernetes `NetworkPolicy` `mode=restricted`. |
| **Malicious or tampered collector plugin / extension** | Process-adapter isolation (`eshu-collector-component-extension`); trust modes (`disabled`, `allowlist`, `strict` with Cosign OCI signature + `slsaprovenance1` attestation bound to component ID, publisher, digest, and schema versions); expiring core-issued producer grants rechecked on every emission (`InvalidResult`, zero facts committed on deny); offline OCR/audio subprocesses run with scrubbed environment and zero network. |
| **Credential leakage into facts, logs, metrics, or status** | Vault collector reads metadata only (never KV `/data`); Terraform-state, AWS, OCR, and media collectors redact credential-shaped fields at intake; observability collectors ingest metadata only (never log lines or trace payloads); tokens, sessions, recovery codes, and audit actor/scope IDs store SHA-256 hashes only; DB-stored IdP secrets are sealed under `ESHU_AUTH_SECRET_ENC_KEY`; hosted redaction canary registry and negative-leakage proof gate guard every surface. |
| **Container breakout / supply-chain compromise** | Read-plane satellites (`eshu-api`, `eshu-mcp`) ship on digest-pinned `gcr.io/distroless/static:nonroot`; core `eshu` runs as non-root `USER eshu` (UID `10001`) on digest-pinned Alpine with fail-closed CVE package floors, `no-cache-filters: runtime`, Trivy scanning, and `govulncheck`. |
| **Spoofed webhook events** | `eshu-webhook` verifies provider HMAC/signatures before forwarding; core webhook intake listens on ClusterIP only with shared bearer auth and never allows unverified callers to inject facts directly. |
| **Fabricated or silently downgraded security answers** | Wire-level [Truth Label Protocol](../reference/truth-label-protocol.md) (`exact`, `derived`, `partial`, `fallback`) separates `permission_denied` from `missing_evidence` and fails closed (`unsupported_capability`) rather than guessing. |

## 5. Explicit Residual Risks and Non-Goals

- **Shared bearer key (`ESHU_API_KEY`) is not a tenant boundary:** Deployments
  using only `ESHU_API_KEY` share one read scope. Multi-tenant isolation
  requires scoped tokens or RBAC identities plus
  `ESHU_GOVERNANCE_MODE=hosted_multi_tenant`, and full per-source ACL coverage
  across every optional collector remains staged ([Hosted Governance Posture](hosted-governance.md)).
- **Arbitrary plugin code execution:** Trust verification proves publisher
  identity, digest integrity, and producer-grant boundaries, not formal safety
  of arbitrary third-party plugin code ([Plugin Trust Model](../reference/plugin-trust-model.md#non-goals)).
- **Indirect prompt injection via indexed content:** Source files, comments,
  docs, and Jira/Confluence text are returned as read-only evidence to coding
  assistants over MCP. Eshu never executes commands on behalf of MCP callers,
  but downstream LLM clients must treat retrieved evidence as untrusted data.
- **Core image base surface:** Because `eshu-ingester` invokes `git` and `ssh`
  to clone repositories, the core image uses hardened non-root Alpine with
  pinned CVE floors rather than scratch/distroless (unlike `eshu-api` and
  `eshu-mcp`, which use `distroless/static:nonroot`).
- **Staged operational controls:** Runtime deletion/retention automation
  ([Hosted Retention and Deletion Policy](../reference/hosted-retention-deletion-policy.md)),
  SCIM v2 provisioning, and native push SIEM connectors are still on the
  roadmap.

## Related Docs

- [Security and Data Boundary](security-and-data-boundary.md)
- [RBAC and Permission Model](rbac-and-permissions.md)
- [Audit Log Schema and SIEM Export](audit-log-schema.md)
- [Outbound Endpoints and Egress Allowlist](egress-allowlist.md)
- [Plugin Trust Model](../reference/plugin-trust-model.md)
