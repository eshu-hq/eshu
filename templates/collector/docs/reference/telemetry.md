# Telemetry Reference

This collector emits structured operator health signals and declares a
component-owned Prometheus metrics prefix in `manifest.yaml`.

## Metrics Prefix

- Manifest field: `spec.telemetry.metricsPrefix`
- Go constant: `MetricsPrefix` in `collector.go`
- Template placeholder: `eshu_dp_template_collector_`

Rename the prefix once when scaffolding a new collector repository so it stays
unique across deployed collectors and matches `^[a-z][a-z0-9]*(?:_[a-z0-9]+)*_$`.

## Operator Health Snapshot

Every invocation of `cmd/collector` writes a single JSON health snapshot to
`stderr` (`collector health: {...}`) from `Monitor.Snapshot()` in `health.go`.

| Field | Group | Meaning |
| --- | --- | --- |
| `alive` | `health` | Process started and configuration validated. |
| `last_success_at` | `health` | Timestamp of the last completed claim with emitted facts. |
| `last_digest` | `health` | Last emitted snapshot key for freshness comparison. |
| `consecutive_failures` | `health` | Failures since the last completed claim. |
| `last_error` | `health` | Credential-free failure reason or terminal failure class. |
| `retry_queue_depth` | `health` | Current bounded pending-retry count. |
| `max_retry_queue_depth` | `health` | Configured retry cap; retries past this cap fail terminal. |
| `max_records_per_claim` | `resource` | Active per-claim record budget. |
| `max_payload_bytes` | `resource` | Active per-fact payload byte budget. |
| `claim_timeout_seconds` | `resource` | Active wall-time budget for one claim. |

## Credential-Free Telemetry Rule

Never place API keys, bearer tokens, passwords, signed URLs, or raw source
payloads in logs, metrics, health snapshots, or error strings. Digests are
opaque SHA-256 hashes and failure reasons are bounded, credential-free classes.
