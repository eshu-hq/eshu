# metrics/env

Resolves the Prometheus/Mimir `metrics.TimeSeriesSource` behind
`GET /api/v0/metrics/timeseries` from collector inventory environment
variables.

## Ownership

Owns environment-driven selection and target mapping from
`ESHU_COLLECTOR_INSTANCES_JSON` and
`ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID` into
`metrics.PrometheusTimeSeriesConfig` and `metrics.TimeSeriesSource`.
`cmd/core-api` and `cmd/eshu-local-api` share this package today (and a
follow-up `go/coreserve` PR will re-export it) so every API binary resolves
metrics targets with the exact same fail-closed rules.

## Dependencies

- `internal/query/metrics` — `TimeSeriesSource`,
  `PrometheusTimeSeriesConfig`, and `NewPrometheusTimeSeriesSource`.
- `internal/scope` — `CollectorPrometheusMimir`.
- `internal/workflow` — `DesiredCollectorInstance` and
  `ParseDesiredCollectorInstancesJSON`.

## Telemetry

None. This package runs once at process wiring time to resolve configuration;
per-request metrics and spans live in `internal/query/metrics`.

## Gotchas / invariants

- Unconfigured or disabled collectors/targets return `(nil, nil)` (a literal
  `nil` `metrics.TimeSeriesSource` interface) so `metrics.Handler` answers with
  unavailable freshness instead of erroring at startup.
- Ambiguous enabled collector instances (without
  `ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID`) or ambiguous enabled targets
  fail closed rather than picking a winner.
- Non-`prometheus_mimir` collector instances (such as
  `vulnerability_intelligence` or `loki`) are ignored during selection.
- `token_env` and `tenant_id_env` must resolve to non-empty values when named;
  `tenant_id_env` overrides a static `tenant_id`.
