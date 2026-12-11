# Cloud DNS Records Readback (`query/cloud/dns`)

`query/cloud/dns` implements the `GET /api/v0/cloud/dns-records` query handler and owns the `cloud_dns.records.list` capability contract.

## Purpose and ownership boundary

Reads active-generation multi-cloud DNS records materialized into `dns_records_current` by `reducer/cloud/dns`. All queries join against active `ingestion_scopes` and `scope_generations`, apply caller-supplied filters (`provider`, `account_id`, `hosted_zone_id`, `hosted_zone_name`, `record_name`, `record_type`, `target`, `owning_repo_id`), and enforce repository/scope grant filtering before paging.

## Exported surface

- `Capability`: `"cloud_dns.records.list"`
- `Support() querycontract.CapabilitySupport`: declares `local_lightweight` unsupported (`nil`), and `derived` truth ceiling on `local_authoritative`, `local_full_stack`, and `production`.
- `DNSRecordReader`: narrow read port satisfied directly by `*pgclouddns.Reader`.
- `Handler`: HTTP mux mounter (`Mount`) and request handler for `GET /api/v0/cloud/dns-records`.
- `ListResponse`: response payload (`records`, `count`, `limit`, `truncated`, `next_cursor`).

## Dependencies

Depends on `internal/query/querycontract`, `internal/query/tracing`, `internal/storage/postgres/cloud/dns`, `internal/storage/postgres/db`, and `internal/telemetry`.

## Telemetry

Emits handler span `telemetry.SpanQueryCloudDNSRecords` (`query.cloud_dns_records`) with `http.route` and `eshu.capability` plus bounded `eshu.cloud_dns.*` count/limit/truncated attributes, and tags SQL reads with `db.WithQuerySummary`.

## Verification

Run `GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/query/cloud/dns`.
