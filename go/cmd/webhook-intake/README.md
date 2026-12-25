# Webhook Intake Host

## Purpose

`eshu-webhook-intake` is core's dedicated authenticated versioned webhook
intake host (`#8876`, `#13293`). The extracted webhook satellite verifies
provider signatures, normalizes payloads, and submits normalized triggers here
over HTTP; this host authenticates the satellite (Bearer), validates the v1
wire form, bounds the body, persists repository triggers in Postgres, and
submits AWS, GCP, incident (PagerDuty/Jira), and GitHub Actions freshness
triggers directly to `eshu-workflow` over `workflow.v1`. It serves no
provider-facing routes.

## Ownership boundary

This binary owns serving core's intake API and:

- Postgres `EnsureSchema` and writes for `webhook_triggers` (the `repository`
  family consumed by `collector-git` and `ingester`).
- Direct `workflow.v1` submission to `eshu-workflow` for `aws`, `gcp`,
  `incident` (PagerDuty/Jira), and `actions` (GitHub Actions) via
  `intake.WorkflowSubmitter` and `workflow.ClaimPlaneClient`.

It never runs `EnsureSchema` for or writes new rows to the four retired
Postgres trigger tables (`aws_freshness_triggers`, `gcp_freshness_triggers`,
`incident_freshness_triggers`, `cicd_actions_deliveries`), which lost their
in-tree coordinator consumer in `#13287`. When `ESHU_WORKFLOW_CLAIM_PLANE_URL`
is configured, startup runs a bounded drain pass (`drainRetiredTriggerTables`)
before serving HTTP: expired claims are reaped, remaining queued rows are
forwarded to `eshu-workflow` over `workflow.v1` and marked handed off (or
failed with `unauthorized_target`), missing tables (`SQLSTATE 42P01`) are
skipped cleanly, and claim-plane or unexpected database errors abort startup so
queued work is never silently abandoned. Those tables remain in place for a
staged follow-up SQL `DROP TABLE` migration after staging and production
confirm zero remaining rows.

It does not own provider verification or normalization (satellite),
collector claim/handoff (`collector-git`, `eshu-workflow`), fact emission, or
graph writes. It does not own the intake wire contract itself (that lives in
`go/internal/webhook/intake/`).

## Exported surface

This is a `package main`; the surface is the process plus its testable
constructors:

- `run` — telemetry bootstrap, config, Postgres, repository `EnsureSchema`,
  workflow claim-plane wiring, serve loop
- `loadWebhookIntakeConfig` — fail-closed env parsing (Bearer required;
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` validated when set)
- `openRepositoryTriggerStore` — opens `webhook_triggers` and runs
  `EnsureSchema`
- `buildIntakeStores` — wires repository Postgres store plus `WorkflowSubmitter`
  over `workflow.v1` (`workflow.ClaimPlaneClient`) when
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` is set
- `drainRetiredTriggerTables` — bounded startup drain pass over the four
  retired Postgres trigger tables before serving HTTP (skips missing `42P01`
  tables, fails closed on claim-plane error, logs `aws_drained`, `gcp_drained`,
  `incident_drained`, `actions_drained`)
- `buildIntakeServer` — production `intake.Server` constructor
- `newIntakeApplication` — admin mux plus HTTP server plus lifecycle

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/webhook/intake/` — authenticated versioned intake API and
  `WorkflowSubmitter`
- `go/internal/workflow/` — `ClaimPlaneClient` (`workflow.v1` HTTP client)
- `go/internal/storage/postgres/webhook/` — durable repository trigger store
- `go/internal/storage/postgres/freshness/{aws,gcp,incident}/` and
  `go/internal/storage/postgres/webhook/actions/` — read/reap/claim/complete
  handles for the startup drain pass over the four retired trigger tables (no
  `EnsureSchema` or new writes)
- `go/internal/runtime/` — Postgres open, service config, admin mux, HTTP
  server, lifecycle
- `go/internal/status/` plus `go/internal/storage/postgres/` — status reader
  for `/admin/status` and `/readyz`
- `go/internal/telemetry/` — bootstrap, providers, instruments, logger

## Configuration

- `ESHU_WEBHOOK_INTAKE_TOKEN` (required) — the Bearer the satellite
  presents. Sourced from a secret object in deployment, never logged.
- `ESHU_WEBHOOK_MAX_BODY_BYTES` (default `1048576`) — one-request body cap.
  Unset means the default; an explicitly set non-positive or non-numeric
  value fails startup.
- `ESHU_WORKFLOW_CLAIM_PLANE_URL` (optional; fail-closed per route when unset)
  — base URL (`http` or `https` scheme and host, no credentials/query/fragment/
  path) of `eshu-workflow`'s `workflow.v1` claim plane. Invalid values fail
  startup without echoing the raw URL, and startup logs emit only
  `claim_plane_configured=true`. When unset, repository intake continues
  serving via Postgres while `aws`, `gcp`, `incident`, and `actions` return
  HTTP 503 so the satellite retains deliveries for redelivery.
- `ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL` (default `1h`, range
  `1m..24h`) — per-instance burst bound for AWS freshness webhooks routed to a
  component activation (`#12470`, `#13293`). Invalid values fail startup.
- Standard runtime config via `runtime.LoadConfig("webhook-intake")`
  (listen address, metrics address) and `runtime.OpenPostgres` (Postgres
  DSN).

## Telemetry

- Health/readiness: `/healthz` and `/readyz` answer on the shared admin
  mux (the intake subtree's own `/healthz` is shadowed there by
  longest-prefix match, as in the listener).
- Metrics: shared `telemetry.Instruments` on the `webhook-intake` service
  name plus `/metrics` via the Prometheus handler. The intake routes emit
  the registered `eshu_dp_webhook_requests_total`,
  `eshu_dp_webhook_request_duration_seconds`,
  `eshu_dp_webhook_trigger_decisions_total`,
  `eshu_dp_webhook_store_operations_total`, and
  `eshu_dp_webhook_store_duration_seconds` series (`#9811`), plus
  `eshu_dp_workflow_claim_plane_requests_total` and
  `eshu_dp_workflow_claim_plane_request_duration_seconds` on every
  `workflow.v1` call (`#8875`, `#13293`). A claim-plane error or open-run
  pagination-cap exhaustion returns HTTP 503 and increments
  `trigger_decisions_total{status="failed"}` (the `EshuTriggerHandoffFailed`
  alert series) and `eshu_dp_{aws,gcp}_freshness_events_total{action="intake_failed"}`.
  The AWS and GCP routes emit `intake_stored`, `intake_coalesced`, and
  `intake_failed` (`#9814`; GCP with `auth_path="n/a"`).
- Traces: OTEL providers with the `webhook-intake` service name. The intake
  routes emit `webhook.handle` with a `webhook.store` child around the
  repository Postgres write or `workflow.v1` submission (`#9815`). Attributes
  are the closed set `provider`, `event_kind`, `decision`, `outcome`,
  `reason`, `status`.
- Logs: structured intake outcomes through the intake server logger
  (route, provider family, status, machine-readable reason only — Bearer,
  claim-plane URL/credentials, and trigger identities never appear).

## Gotchas / invariants

- Dedicated host, not the public/read API: it mounts only the intake routes
  plus the admin surface, never provider webhook routes.
- Fail closed on claim-plane outages: `aws`, `gcp`, `incident`, and `actions`
  never fall back to the retired Postgres trigger tables and never silently
  drop deliveries — unreachable claim planes, upstream errors, and open-run
  pagination cap exhaustion all answer HTTP 503.
- Repository `EnsureSchema` failure aborts startup so repository intake never
  serves without durable storage.
- Staged SQL table retirement, operator drain verification, and rollback:
  `aws_freshness_triggers`, `gcp_freshness_triggers`,
  `incident_freshness_triggers`, and `cicd_actions_deliveries` are
  intentionally left in historical migrations until staging and production
  confirm zero remaining `queued` or `claimed` rows before applying the
  follow-up `DROP TABLE` migration. On startup with
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` set, `eshu-webhook-intake` drains ready rows
  and logs `aws_drained`, `gcp_drained`, `incident_drained`, and
  `actions_drained`. Before running the follow-up `DROP TABLE` migration, wait
  for any previously deferred `not_before` / `visible_at` windows or in-flight
  claim leases to elapse, restart `eshu-webhook-intake` once to drain any newly
  ready rows, and verify zero pending rows in Postgres:

  ```sql
  SELECT 'aws_freshness_triggers'      AS table_name, count(*) FILTER (WHERE status IN ('queued', 'claimed')) AS pending FROM aws_freshness_triggers
  UNION ALL
  SELECT 'gcp_freshness_triggers',                     count(*) FILTER (WHERE status IN ('queued', 'claimed')) FROM gcp_freshness_triggers
  UNION ALL
  SELECT 'incident_freshness_triggers',                count(*) FILTER (WHERE status IN ('queued', 'claimed')) FROM incident_freshness_triggers
  UNION ALL
  SELECT 'cicd_actions_deliveries',                    count(*) FILTER (WHERE status IN ('queued', 'claimed')) FROM cicd_actions_deliveries;
  ```

  Do not apply the follow-up `DROP TABLE` migration while any `pending > 0`.
  **Rollback:** until the follow-up `DROP TABLE` migration runs, the four
  retired tables remain intact and schema-compatible; rolling back simply
  reverts the `eshu-webhook-intake` image (or unsets
  `ESHU_WORKFLOW_CLAIM_PLANE_URL` during incident response so the four
  workflow-backed routes fail closed with HTTP 503 and satellites retain
  deliveries for redelivery).
- Non-2xx responses signal failure but do not redeliver by themselves —
  GitHub does not automatically redeliver failed deliveries (an operator can
  redeliver from the provider within 3 days on GitHub.com, 7 on GHES), and
  polling remains the authoritative backfill path for missed, dropped, or
  rejected deliveries.

## Related docs

- Intake package contract: `go/internal/webhook/intake/README.md`
- Provider edge and recovery: `docs/internal/runbooks/webhook-satellite-roll-forward.md`
  (the in-tree listener was removed in #8876; the edge is served by
  `eshu-hq/eshu-webhook`)
- Runtime map: `docs/public/deployment/service-runtimes-core.md`
