# Telemetry Reference

This reducer plugin reports counters in its terminal frame. The core reducer
extension host replays them as operator metrics; the plugin exposes no
endpoint and writes no logs of its own.

## Metrics Prefix

- Manifest field: `spec.telemetry.metricsPrefix`
- Go constants: `NodesMetric` and `FailClosedMetric` in `handler.go`
- Template placeholder: `eshu_dp_template_reducer_`

Rename the prefix once when scaffolding a new reducer repository so it stays
unique across installed plugins and matches `^[a-z][a-z0-9]*(?:_[a-z0-9]+)*_$`.

## Counters

| Metric | Labels | Meaning |
| --- | --- | --- |
| `eshu_dp_template_reducer_nodes_total` | `op` (`upsert`, `retract`) | Node intents proposed for one claim. |
| `eshu_dp_template_reducer_fail_closed_total` | `reason` (`intent_quota_exceeded`) | Claims the plugin refused with zero intents. |

Keep label values to a closed set. Never label by scope id, resource id, or any
value from a fact: those belong in the host's spans and logs, not in metrics.

## Host Signals

The host adds its own `eshu_dp_reducer_extension_*` metrics, the
`reducer.extension.run` span, and one grant decision per surface. See the Eshu
reducer plugin guide for the full list.

## Credential-Free Telemetry Rule

Never place credentials, tokens, signed URLs, or raw fact payloads in counters,
status frames, or error strings. The SDK refuses intents whose values look like
secrets or raw queries, and the host never forwards credential-named
environment variables to a plugin.
