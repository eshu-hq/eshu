# go/coreserve v0.9.0, v0.9.1, and v0.9.2 (tagged)

Moved out of [README.md](README.md) to keep that file under 500 lines.

## v0.9.0 (tagged)

`go/coreserve/v0.9.0` is the annotated tag on merge commit `9caf0fef07`
(eshu-hq/eshu#12176). v0.9.0 adds 12 names (177 in the v0.8.2 tag, 189 here) and changes no
earlier name or signature. The parent pin moves from main commit
`96d23482bb2d` to main commit `2a7f38a1b7d7`
(`v0.0.0-20261205165236-2a7f38a1b7d7`). `go/apilib` stays `v0.5.0`, and
committed `go.mod`/`go.sum` carry no `replace` directives.

- `cli_support.go`: `MountServiceReportCompose(mux *http.ServeMux) error`
  is a one-line identity forwarder to
  `go/internal/cli/support.MountServiceReportCompose(mux)`, registering
  ONLY `POST /api/v0/service/report/compose` on `mux` (`GET` answers
  405; the other CLI-support routes plus `/readyz` and
  `/api/v0/surface-inventory` stay 404). A nil `mux` returns core's
  non-nil error and registers nothing; mounting twice on one `mux`
  panics. Request contract is a pure function of the request body (no
  SQL, graph, collector, or queue reads, and no auth guard of its own):
  strictly decodes one JSON object (`dossier` required; optional `truth`,
  `supply_chain`, `supply_chain_truth`), answers 400 on missing `dossier`,
  unknown fields, or trailing JSON values, answers 413 past 1 MiB, and
  negotiates plain JSON or `application/eshu.envelope+json` via `Accept`.
- `ask.go`: exports `AskDeps`, `AskResult`, and `BuildAsk` for
  `POST /api/v0/ask` (eshu-hq/eshu-api#338). `BuildAsk` delegates to
  `go/internal/askwiring`, installs the derived narration posture via
  `SetPosture` internally, and mounts `ask.Handler` on a dedicated
  `*http.ServeMux` (405 on non-POST, 404 on trailing slash or foreign
  paths). `AskResult.NarrationPosture()` assigns directly to
  `CoreServeDeps.NarrationPosture`.
- `packet_render.go`: `MountInvestigationPacketRender(mux *http.ServeMux) error`
  is a one-line identity forwarder to
  `go/internal/cli/support/packet/render.Mount(mux)`, registering ONLY
  `POST /api/v0/investigation/packet/render` on `mux` (`GET` answers
  405; sibling CLI-support and query routes stay 404). Pure function of
  the request body: strict single-object JSON decode requiring
  `packet.packet_id`, `> 1 MiB` -> `413`, unknown fields / trailing
  values / invalid format -> `400`, raw JSON/Markdown/HTML output.
- `metrics.go`: adds `MetricPoint`, `MetricsRangeQuery`,
  `PrometheusMetricsTimeSeriesConfig`,
  `NewPrometheusMetricsTimeSeriesSource`,
  `ResolvePrometheusMetricsTimeSeriesConfigFromEnv`,
  `NewPrometheusMetricsTimeSeriesSourceFromEnv`, and
  `NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient` over
  `go/internal/query/metrics` and `go/internal/metrics/env` so a host
  can wire `CoreServeDeps.Metrics` for `GET /api/v0/metrics/timeseries`
  using its own HTTP client/TLS/redirect/SSRF policy.
- Probe follows the pin: the new pin embeds 447 migration ledger rows
  (446 at `v0.8.2`, plus adds-only migration 424,
  `424_container_image_identity_current_support_facts_index_anchored.sql`,
  with no modifications). A database behind `2a7f38a1b7d7` probes
  incompatible for every operation, and one bootstrapped by a newer core
  probes unknown.
- Observability: pure delegation; no new metric, span, log, status
  field, or env var is defined.
- Module closure grows from 1092 at `v0.8.2` to 1145 packages
  (`GOWORK=off go list -deps .`, or 1147 with `go list -deps ./...`), adding
  `go/internal/askwiring`,
  `go/internal/ask/{catalog,engine,governance,provider}`, the
  `go/internal/mcp*` tree, `go/internal/payloadusage`,
  `go/internal/cli/support`, `go/internal/cli/support/packet/render`,
  `go/internal/metrics/env`, `go/internal/serviceintel`,
  `go/internal/reportbundle`, `go/internal/answerquality`,
  `go/internal/answernarration`, and `go/internal/replay` (0 new
  third-party modules; excludes `go/internal/ask/sandbox`).

## v0.9.1 (tagged)

`go/coreserve/v0.9.1` is the annotated tag on merge commit `acee2affaf`
(eshu-hq/eshu#12191). v0.9.1 adds no names (189 here, same as `v0.9.0`)
and changes no `v0.9.0` name or signature: parent re-pin only, carrying
the runtime behavior changes below. The parent pin moves from main commit
`2a7f38a1b7d7` to main commit `4670f146b535`
(`v0.0.0-20261205232949-4670f146b535`). `go/apilib` stays `v0.5.0`;
committed `go.mod`/`go.sum` carry no `replace` directives.

- Probe follows the pin: the new pin embeds 449 migration ledger rows
  (447 at `v0.9.0`, plus adds-only migrations 425,
  `425_container_image_identity_scope_state_last_set_idx.sql`, and 426,
  `426_advisory_catalog_rollup_fact_kind_capture.sql`, with no
  modifications). Admin mutation and reader grant manifests are unchanged.
  A database behind `4670f146b535` probes incompatible for every
  operation, and one bootstrapped by a newer core probes unknown.
- Content search wiring (`#12171`, `#12043`, `#12069`): `NewCoreServeMux`
  parses `ESHU_CONTENT_SEARCH_BUDGET_MS` via `CoreServeDeps.Getenv`
  (defaulting when unset or when `Getenv` is nil, and failing closed with
  an error on invalid values), threads `CoreServeDeps.Logger` into
  unscoped search and `scoped_search_context_deadline` warning logs, and
  redacts snippet re-read errors on spans into a closed `error_class`
  plus validated SQLSTATE.
- IaC dead-code bounds & budget (`#12175`, `#12182`, `#12052`–`#12054`,
  `#12145`): `POST /api/v0/iac/dead` batches fallback content reads,
  honors request context cancellation in reachability analysis, and fails
  closed with HTTP 422 when fallback content exceeds 10,000 files per
  repository instead of silently truncating.
- Regional AWS scopes (`#12180`, `#12045`): IaC management access,
  replatforming selectors, and runtime drift reads accept 3-part
  `aws:<account>:<region>` scopes alongside existing 4-part scopes.
- Background/storage fixes carried by the pin (`#12169`, `#12172`,
  `#12183`, `#12186`, `#12189`): bounded `cmd/core-api` primary Postgres
  pool via `runtime.OpenBoundedPostgres` (external consumers already wrap
  their own pools via `NewBoundedConnector`), container-image support
  dedup/GC, advisory rollup fact-kind dirty capture, repository freshness
  JIT avoidance, and generation retention predrain fencing.
- Module closure holds at 1145 packages (`GOWORK=off go list -deps .`, or
  1147 with `go list -deps ./...`), with 0 new third-party modules.

## v0.9.2 (tagged)

`go/coreserve/v0.9.2` is the annotated tag on merge commit `8be9c8f69c`
(eshu-hq/eshu#12193). v0.9.2 adds 4 names over `v0.9.1` (189 in `v0.9.1`,
193 here) and changes no earlier name or signature, keeping the
`4670f146b535` parent pin and `go/apilib v0.5.0` without re-pinning core.

- `service_intelligence.go`: exports `ServiceIntelligenceReportDeps` and
  `MountServiceIntelligenceReport(mux, deps) error` (`eshu-hq/eshu-api#280`),
  registering only `GET /api/v0/services/{service_name}/intelligence-report`
  over `serviceintelhttp.ReportHandler` and `entity.Handler` 1:1 with
  `core-api` (`DB` backs entity + incidents; optional `SupplyChainDB` backs
  impact aggregates with explicit `ReadImpactFromWinners`, defaulting to `DB`
  when nil; nil pools keep DB-backed sources nil; `GraphBackend` is preserved;
  `Profile` defaults to production; `Logger` defaults to `slog.Default()`).
  Nil `mux`, nil `deps.Graph`, or invalid `ESHU_CONTENT_SEARCH_BUDGET_MS`
  fails closed registering nothing; duplicate mount panics. Adds no auth
  middleware: callers MUST authenticate first and attach an `AuthContext`
  (`ContextWithSharedAuthContext` or resolved principal), because absent
  `AuthContext` runs unscoped (`AllScopes`).
- `report_bundle.go`: exports `MountReportBundleCapture(mux) error`
  (`eshu-hq/eshu-api#438`) and `MountReportBundleValidate(mux) error`
  (`eshu-hq/eshu-api#439`). Each delegates to core's
  `(&support.Handlers{}).Mount` on a private inner `*http.ServeMux` and
  registers ONLY its exact POST route (`POST /api/v0/report/bundle/capture`
  or `POST /api/v0/report/bundle/validate`; `GET` answers 405 with
  `Allow: POST`; sibling CLI-support and query routes stay 404). Pure
  functions of the request body (no SQL, graph, auth middleware, or
  telemetry): strict single-object JSON decode (400 on empty/malformed/
  unknown fields/trailing values/missing required fields), 413 past 8 MiB
  (capture) or 1 MiB (validate), 422 on capture credential/gate refusal
  without echoing secrets, 200 `{valid, message}` verdict on validate, and
  `Accept` negotiation between plain JSON and
  `application/eshu.envelope+json`. Nil `mux` fails closed registering
  nothing; duplicate mount panics.
- Module closure grows from 1145 at `v0.9.1` to 1146 packages
  (`GOWORK=off go list -deps .`, or 1148 with `go list -deps ./...`),
  adding `go/internal/serviceintelhttp` with 0 new third-party modules
  (`report_bundle.go` adds 0 packages).
