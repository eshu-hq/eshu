# s3logsto

## Purpose

Projects `s3_bucket_posture` logging-target facts into canonical `LOGS_TO`
edges between S3 `:CloudResource` nodes. This is issue #1144 PR2 (design doc
#1144). This package moved out of the
flat `internal/reducer` root under issue #6061.

## Ownership boundary

This package owns the LOGS_TO edge-row extraction (`ExtractS3LogsToEdgeRows`,
its tally, and its skip vocabulary), the additive domain definition and its
handler, and the edge contract (one edge per source/target bucket pair, never
a fabricated endpoint).

It does **not** own the `aws_resource`/`s3_bucket_posture` decoders
(`schemadecode`), the bucket-name join index and uid derivation (`cloudjoin` —
hoisted there by this move because the s3grant and S3 internet-exposure slices
resolve against the same index), quarantine (`factdecode`), the scoped fact
read (`factload`), or readiness phases (`gpphase`). Registration stays in the
reducer root (`defaults_additive_domains_cloud_relationships.go`), and the
Cypher edge writer lives under `internal/storage/cypher`.

## Exported surface

- `MaterializationDomainDefinition` — the root additive-domain registry
  (`defaults_additive_domains_cloud_relationships.go`)
- `S3LogsToMaterializationHandler` — the root additive-domain registry
- `S3LogsToEdgeWriter` — `cmd/reducer`; `defaults.go` declares
  `DefaultHandlers.S3LogsToEdgeWriter` with this type directly -- no root
  compat file
- `ExtractS3LogsToEdgeRows` — no cross-package caller today; kept exported for
  symmetry with the sibling extraction seams
  (`rdsposture.ExtractRDSPostureRows`,
  `iamescalation.ExtractIAMEscalationEdges`)
- `S3LogsToNodesNotReadyFailureClass` — `internal/storage/postgres`'s
  readiness claim gate -- a storage contract literal, not just a Go
  identifier -- called directly, no root compat alias
- `UnifiedLogsToWriter`, `ExtractUnifiedLogsToEdgeRows`,
  `UnifiedLogsToEvidenceSource` — Phase 2 metadata-only forensic `LOGS_TO`
  projection across ELBv2 access logs, WAFv2 logs, VPC Flow Logs, and
  CloudTrail under `"reducer/unified-logs-to"`
  (`S3LogsToMaterializationHandler.UnifiedWriter`), emitting canonical
  `aws_s3_bucket` and `aws_cloudwatch_logs_log_group` target service types
  (Cloudflare Logpush is deferred to `#12303`).

See `doc.go` for the godoc-rendered contract.

## Dependencies

`reducer/contract`, `reducer/cloudjoin`, `reducer/factdecode`,
`reducer/factload`, `reducer/gpphase`, `reducer/payloadcore`,
`reducer/schemadecode`, `internal/facts`, `internal/graph/edgetype`,
`internal/telemetry`, `internal/truth`, `pkg/log`. Never `internal/reducer`,
never a sibling family package.

## Telemetry

`eshu_dp_s3_logs_to_edges_total` (label `resolution_mode`: `name` for Phase 1
S3 bucket-name resolution; Phase 2 unified `LOGS_TO` rows also emit
`resolution_mode` values `name`, `arn_exact`, and `log_group_name`) counts
materialized edges; `eshu_dp_s3_logs_to_skipped_total` (label
`skip_reason`: `source_unresolved` / `target_unresolved`) counts posture facts
that named a log target but produced no edge. Both counters are map-driven:
they emit only observed modes and nonzero reasons, so a generation with no
edges emits no series — the completion log is the always-present record. Each
handler run's completion log carries `resource_fact_count`,
`posture_fact_count`, `edge_count`, `resolved_by_mode`, `skipped_by_reason`,
`skip_retract`, and per-stage `load_facts` / `resolve` / `retract` /
`graph_write` / `total_duration_seconds` fields plus Phase 2
`unified_edge_count`, `unified_skipped`, and `unified_quarantined` fields —
the same fields the pre-move root file logged. The run is also covered by the
shared `reducer.s3_logs_to_materialization` span.
