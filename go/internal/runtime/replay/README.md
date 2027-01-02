# replay

Adds validated per-claim metric deltas from out-of-process extensions to core's
cumulative OpenTelemetry meter.

## Flow

```mermaid
flowchart LR
  X[extension process] -->|Telemetry deltas on result or terminal| H[host validation]
  H --> R[Replayer.Replay]
  R -->|eshu_dp_* only, bounded labels and series| M[core MeterProvider]
  R -->|dropped or truncated| D[drops counter by reason]
```

## Safety rules

| Rule | Effect when violated |
| --- | --- |
| Metric name must start with `eshu_dp_` | Dropped, reason `invalid_snapshot` |
| Label key or value looks like identity, location, tenancy, or a principal | Dropped, reason `forbidden_label` |
| Negative value, sum, or bound | Dropped, reason `negative_value` |
| Histogram bounds differ from the registered instrument | Dropped, reason `bounds_mismatch` |
| Instrument count, per-metric series, or total series cap reached | Dropped, reasons `instrument_cap` or `series_cap` |
| Histogram delta above 4096 observations | Truncated, reason `count_truncated` |

## Use

`replay.New(meter, replay.Options{MeterName, Drops})`.
A nil meter selects the global provider. The collector host and the reducer
host each register their own drops counter under a literal `eshu_dp_*` name
and pass it as `Drops`, so the telemetry registry can find it. A `Replayer` is safe for concurrent
use.

## Tests

`go test -race -count=1 ./internal/runtime/replay/...` covers cap enforcement
under concurrent replay, label and bounds safety, and truncation accounting.

## Contributor notes

- Keep the drop reasons a closed set; never add a reason built from input text.
- Replay must never return an error or panic on extension input. Add a drop
  reason and a test instead.
- The package imports only OpenTelemetry and the collector SDK telemetry type.
  Do not import collector or reducer host packages.
