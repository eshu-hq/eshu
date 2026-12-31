<!-- docs-catalog
title: Audit Log Schema and SIEM Export
description: Durable PostgreSQL governance audit schema, closed event vocabularies, structured JSON log fields, and current SIEM ingestion patterns.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# Audit Log Schema and SIEM Export

Eshu records security-relevant authentication, authorization, identity, token,
and administrative decisions in a durable PostgreSQL audit table
(`governance_audit_events`) alongside structured JSON runtime logs on stdout.

## PostgreSQL Audit Table (`governance_audit_events`)

The canonical audit sink is owned by
`go/internal/storage/postgres/governance/audit/` and applied by
`eshu-bootstrap-data-plane`. Every write validates the event through
`governanceaudit.NormalizeEvent` before SQL execution and inserts in batches of
up to 500 rows with `ON CONFLICT (event_id) DO NOTHING` for retry idempotency.

| Column | Type | Nullable | Description |
| --- | --- | --- | --- |
| `event_id` | `TEXT` (`PRIMARY KEY`) | No | Deterministic SHA-256 content hash across all event fields, including `tenant_id` and `workspace_id` (prevents cross-tenant deduplication collisions). |
| `event_type` | `TEXT` | No | Closed governance event family (see table below). |
| `actor_class` | `TEXT` | No | Closed actor category (`anonymous`, `shared_token`, `scoped_token`, `browser_session`, `service_principal`, `operator`, `system`). |
| `actor_id_hash` | `TEXT` | Yes | Opaque `sha256:` actor digest; required for identity-bearing actor classes unless `service_principal_id` is set. |
| `service_principal_id` | `TEXT` | Yes | Opaque service-principal identifier for automation actors. |
| `scope_class` | `TEXT` | No | Closed resource scope class (`tenant`, `workspace`, `repository`, `source_class`, `provider_profile`, `collector_kind`, `extension_component`, `admin`). |
| `scope_id_hash` | `TEXT` | Yes | Opaque `sha256:` digest of the affected scope. |
| `decision` | `TEXT` | No | Closed outcome: `allowed`, `denied`, or `unavailable`. |
| `reason_code` | `TEXT` | No | Bounded snake-case reason token (never free-form error text). |
| `correlation_id` | `TEXT` | Yes | Safe request/trace correlation token (<= 96 chars, `[a-z0-9_:-]`). |
| `policy_revision_hash` | `TEXT` | Yes | Opaque `sha256:` hash of the active governance policy revision. |
| `occurred_at` | `TIMESTAMPTZ` | No | UTC timestamp when the decision occurred. |
| `persisted_at` | `TIMESTAMPTZ` | No | UTC timestamp when the batch persisted to Postgres. |
| `tenant_id` | `TEXT` | Yes | Tenant identifier; `NULL` only for genuine platform-global events (such as bootstrap). |
| `workspace_id` | `TEXT` | Yes | Workspace identifier when scoped below tenant level. |

### Indexes

- `governance_audit_events_query_idx` on `(event_type, actor_class, scope_class, decision, occurred_at ASC, event_id ASC)`
- `governance_audit_events_correlation_idx` on `(correlation_id, occurred_at ASC, event_id ASC) WHERE correlation_id IS NOT NULL`
- `governance_audit_events_reason_idx` on `(reason_code, occurred_at ASC, event_id ASC)`
- `governance_audit_events_tenant_idx` on `(tenant_id, occurred_at ASC, event_id ASC) WHERE tenant_id IS NOT NULL`

## Closed Event Vocabularies

Write-path validation rejects values outside these closed sets so downstream
SIEM alerts and SQL filters remain low-cardinality and free of raw secrets,
emails, prompts, URLs, or source payloads:

| Event category | `event_type` values |
| --- | --- |
| Authentication & MFA | `api_mcp_authentication`, `identity_authentication`, `mfa_lifecycle`, `session_lifecycle` |
| Authorization & access | `read_authorization`, `tenant_switch`, `sensitive_data_access`, `ask_search_run`, `export`, `audit_read` |
| Identity & token admin | `token_lifecycle`, `idp_config_change`, `role_grant_change`, `bootstrap`, `break_glass` |
| Platform governance & recovery | `collector_activation`, `semantic_policy_decision`, `provider_budget_decision`, `extension_activation`, `admin_recovery_action`, `admin_retirement_action` |

Common `reason_code` values emitted by `eshu-api` authentication and route
authorization include: `authentication_required`, `expired`, `wrong_audience`,
`unknown_issuer`, `bad_signature`, `malformed`, `no_grants`,
`jwks_fetch_failure`, `grant_resolution_unavailable`,
`identity_store_unavailable`, `scoped_route_not_enabled`,
`scoped_route_all_scope_grant_required`, and `scoped_read_allowed`.

Note the distinction between `denied` and `unavailable`: dependency outages
(`jwks_fetch_failure`, `grant_resolution_unavailable`,
`identity_store_unavailable`) record `decision = 'unavailable'` so an IdP or
database outage is never misreported as a mass authorization failure.

## Querying Audit Events via API and MCP

- **Detailed tenant-scoped events (all-scopes admin):**
  `GET /api/v0/auth/admin/audit/events` returns bounded pages (`limit` 1–500,
  ordered newest-first) scoped to the caller's `tenant_id` (excluding
  `NULL`-tenant global events).
- **Tenant aggregate summary (all-scopes admin):**
  `GET /api/v0/auth/admin/audit/summary` returns counts by `event_type`,
  `decision`, `reason_code`, `actor_class`, and `scope_class` without selecting
  `actor_id_hash`, `scope_id_hash`, `service_principal_id`,
  `policy_revision_hash`, or `correlation_id`.
- **Governance status readback (API and MCP):**
  `GET /api/v0/status/governance` and MCP tool `get_hosted_governance_status`
  expose aggregate posture and denied/unavailable counts only.

During rolling upgrades where an older API pod reads rows written by a newer
pod with an unfamiliar enum token, the reader tolerates bounded, shape-checked
tokens and logs a `WARN` (`governance audit list kept a value this build does
not know`) rather than failing the page.

## Structured JSON Runtime Logs

All Go runtimes emit structured JSON via `slog` to stdout (see
[Telemetry Logs](../reference/telemetry/logs.md) for the full key registry).
Every log line includes:

| Field | Description |
| --- | --- |
| `timestamp` | UTC RFC 3339 timestamp |
| `severity_text` / `severity_number` | Log severity (`INFO`, `WARN`, `ERROR`, plus numeric level inside active spans) |
| `message` | Human-readable event message |
| `service_name` / `service_namespace` | Service identity (`eshu-api`, `eshu-mcp`, `eshu-ingester`, `eshu-reducer`, etc.) and namespace (`eshu`) |
| `component` / `runtime_role` | Runtime component and role label |
| `trace_id` / `span_id` | W3C OpenTelemetry trace context when inside an active span |
| `pipeline_phase` / `request_id` | Pipeline stage (`discovery`, `parsing`, `emission`, `projection`, `reduction`, `shared`, `query`, `serve`) and request correlation ID |

Security-relevant structured log families include `producer_grant.*`
allow/deny decisions, `auth.identity_store.unavailable`,
`postgres.store.error`, `admin_recovery.finalize_after_client_cancel`, and
SAML verifier panic recovery (`eshu_dp_query_saml_verifier_panics_total`).

## SIEM Export Story (Current State and Roadmap)

Eshu does **not** yet ship native push SIEM connectors (such as built-in Splunk
HEC, Datadog Events push, S3/GCS audit archive push, or CEF/OCSF exporters).
Those connectors are planned roadmap work.

Today, enterprise operators integrate Eshu with existing SIEMs through three
supported pull/shipper paths:

1. **PostgreSQL read-only polling or CDC on `governance_audit_events`:**
   Grant a dedicated read-only Postgres role `SELECT` on
   `governance_audit_events` and poll using `(occurred_at, event_id)` keyset
   pagination (or consume via Debezium / logical replication into Kafka,
   Splunk DB Connect, or your data warehouse):

   ```sql
   SELECT event_id, occurred_at, persisted_at, event_type, actor_class,
          actor_id_hash, service_principal_id, scope_class, scope_id_hash,
          decision, reason_code, correlation_id, policy_revision_hash,
          tenant_id, workspace_id
   FROM governance_audit_events
   WHERE (occurred_at, event_id) > ($1, $2)
   ORDER BY occurred_at ASC, event_id ASC
   LIMIT 500;
   ```

2. **Bounded HTTP API polling:** Poll `GET /api/v0/auth/admin/audit/events`
   with a dedicated service-principal token for tenant-scoped audit feeds, and
   alert on aggregate anomalies via `GET /api/v0/status/governance`.
3. **Standard container log shippers and OTLP:** Collect structured JSON stdout
   logs from Kubernetes pods or Docker containers with Fluent Bit, Vector,
   Grafana Alloy/Promtail, Datadog Agent, Splunk Universal Forwarder, or the
   OpenTelemetry Collector (`OTEL_EXPORTER_OTLP_ENDPOINT` for traces/metrics).

### Retention

Detailed audit rows remain in `governance_audit_events` until pruned according
to your deployment's retention schedule (`GovernanceAuditStore.DeleteExpired`
deletes rows older than a UTC cutoff). See
[Hosted Retention and Deletion Policy](../reference/hosted-retention-deletion-policy.md)
for data-class retention boundaries.

## Related Docs

- [RBAC and Permission Model](rbac-and-permissions.md)
- [Hosted Governance Posture](hosted-governance.md)
- [Telemetry Logs](../reference/telemetry/logs.md)
- [Security and Data Boundary](security-and-data-boundary.md)
