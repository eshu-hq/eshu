# Cloud AWS Forensic Logs-To Writer

Writes metadata-only `(:CloudResource)-[:LOGS_TO]->(:CloudResource)` edges for
ELBv2 access logs, WAFv2 logs, VPC Flow Logs, and CloudTrail trails without
storing log contents or fabricating target nodes (`unified_writer.go`;
Cloudflare Logpush is deferred to `#12303`).

## Consumers

- `go/cmd/reducer` constructs `UnifiedLogsToWriter`.
- `go/internal/reducer/s3logsto` invokes Phase 2 unified `LOGS_TO` writes and retracts.
- `go/internal/storage/cypher/edge/materialized` registers the `unified_logs_to` family.
