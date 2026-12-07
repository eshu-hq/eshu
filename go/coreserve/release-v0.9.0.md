# go/coreserve v0.9.0 (tagged)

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
