# Multi-cloud DNS record materialization (`reducer/cloud/dns`)

`cloud/dns` implements `DomainDNSRecordMaterialization`, resolving `aws_dns_record` (raw), `gcp_dns_record` (plaintext name and targets when the producer sends them, else fingerprinted), `azure_dns_record` (fingerprinted), and `cloudflare_dns_record` (raw or redacted) against same-generation and active sibling cloud resources into the `dns_records_current` Postgres read model and canonical `:DNSRecord`, `IN_ZONE`, and exact-only `ROUTES_TO` Neo4j graph truth.

## Purpose and ownership boundary

Owns per-provider DNS decode via `facts/schema`, bounded account-scoped zone and target join indexing (`aws_route53_hosted_zone`, `dns.googleapis.com/ManagedZone`, Azure DNS zones, `cloudflare_zone`, ELB/ELBv2, CloudFront, API Gateway, S3 including bare `<bucket>.s3.amazonaws.com` virtual-hosted endpoints, GCP App Engine applications and Cloud Storage buckets), fail-closed ambiguity rejection (`>= 2` distinct targets yield `""` and zero `ROUTES_TO` edges), same-scope and cross-scope sibling canonical-node readiness deferral (`dns_record_nodes_not_ready` + bounded `scope.ReadinessWaitLedger`), cross-scope wake enrollment (`DomainAWSResourceMaterialization`, `DomainGCPResourceMaterialization`, and `DomainCloudflareResourceMaterialization` -> `DomainDNSRecordMaterialization`), and generation-scoped retract/write orchestration. Postgres persistence lives in `internal/storage/postgres/cloud/dns` and Cypher writers live in `internal/storage/cypher/cloud/dns`.

## Exported surface

- `MaterializationDomainDefinition` returns the additive domain contract for `DomainDNSRecordMaterialization` with `DomainAWSResourceMaterialization`, `DomainGCPResourceMaterialization`, and `DomainCloudflareResourceMaterialization` declared in `CrossScopeDependencies`.
- `DNSRecordStore`, `SiblingScopeLister`, and `DNSRecordGraphWriter` declare the storage, sibling-readiness, and Neo4j graph writer ports.
- `Handler` reduces scope-generation intents into Postgres read-model rows and `:DNSRecord` / `IN_ZONE` / `ROUTES_TO` graph truth.
- `DNSRecordNodesNotReadyFailureClass` names the non-counting retryable readiness deferral class.

## Dependencies

Depends on `internal/facts`, `internal/facts/cloud`, `internal/facts/contract`, `internal/graph/edgetype`, `internal/reducer/contract`, `internal/reducer/engine/cross/scope`, `internal/reducer/facts/decode`, `internal/reducer/facts/load`, `internal/reducer/intents/readiness`, `internal/reducer/facts/payload`, `internal/reducer/facts/schema`, `internal/storage/postgres/cloud/dns`, `internal/storage/postgres/facts/payload` (exact-int64 fact payload decoding), `internal/telemetry`, and `internal/truth`.

## Telemetry

Emits `eshu_dp_dns_record_materialization_records_total{provider,outcome}` (`materialized`, `fingerprinted`, `skipped_invalid`), `eshu_dp_dns_record_materialization_edges_total{provider,outcome}` (`in_zone`, `routes_to`, `zone_unresolved`, `target_unresolved`, `target_ambiguous`), `eshu_dp_reducer_readiness_waits_total{domain,outcome}` when `ReadinessWaits` is wired, and wraps runs in span `reducer.dns_record_materialization`.

## Gotchas and invariants

- **Exact-only promotion**: zero `ROUTES_TO` edges are emitted when multiple AWS targets share the normalized hostname or multiple record values resolve to distinct resources. GCP and Azure fingerprinted records materialize `:DNSRecord` + `IN_ZONE` without fabricating `ROUTES_TO`. GCP plaintext records (rc.25 `record_name` and `targets`) promote `ROUTES_TO` only for exact same-project targets (`resolve_gcp.go`): a CNAME to an App Engine application's `default_hostname`, or a CNAME to `c.storage.googleapis.com` whose record name is a Cloud Storage bucket name. Shared front ends (`ghs.googlehosted.com`) and A/AAAA records (the collector reads no IP address) stay unresolved, and two matches resolve to none. Target lookup keys derive from `project_id` (when non-empty and not `"_"`) or `attributes.project_number` / `attributes.project_id` / CAI ancestors while keeping `CloudResourceUID` byte-identical to `gcp_resource_materialization` (preserving `""` or `"_"`), and cross-scope sibling loading includes GCP DNS target asset types alongside `dns.googleapis.com/ManagedZone`.
- **GCP plaintext stays fingerprint-anchored**: the GCP record UID is derived from the required `record_name_fingerprint`, so a producer that starts sending plaintext replaces its legacy row instead of adding a duplicate. `is_fingerprinted` describes the targets, as for redacted Cloudflare records: a plaintext name with fingerprint-only targets (TXT-style free text) stays `is_fingerprinted=true`.
- **Cross-scope sibling readiness (no Postgres/Neo4j split-brain)**: `LoadActiveAccountResources` reads only sibling scopes whose active generation has published `canonical_nodes_committed` for `<provider>_resource_materialization:<scope_id>`, and `ListAccountSiblingScopes` defers via `dns_record_nodes_not_ready` (`ReadinessWaits`) while active/pending sibling DNS-join scopes remain uncommitted.
- **Same-scope stale exclusion**: when joining `LoadActiveAccountResources` across scopes, rows whose `scope_id` matches the current intent are skipped so a prior active generation in the same scope never creates false ambiguity against the new generation.
- **No fabricated endpoints**: edge projection delegates to `DNSRecordGraphWriter` (`storage/cypher/cloud/dns.Writer` using `MATCH-MATCH-MERGE`), gating first on same-scope `<provider>_resource_materialization:<scope>` canonical-nodes phases when resource facts co-occur in the current generation.

## Verification

Run `GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/reducer/cloud/dns/...`.
