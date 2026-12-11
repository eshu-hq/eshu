# internal/storage/postgres/cloudflare

Postgres read store loading active-generation cross-cloud origin candidates,
AWS ALB listeners/rules, and AWS security group rules from `fact_records` for
`DomainCloudflareResourceMaterialization`.

## Exported Surface

- `OriginCandidateStore` — `LoadOriginCandidates(ctx)` executes bounded
  two-step queries over committed active AWS (`aws_elbv2_load_balancer`,
  `aws_elb_load_balancer`, `aws_cloudfront_distribution`) and GCP
  (`compute.googleapis.com/ForwardingRule`, `compute.googleapis.com/GlobalForwardingRule`)
  origin endpoints, followed by targeted `aws_elbv2_listener`, ingress-only
  `aws_security_group_rule` / non-egress `aws_ec2_security_group_rule`, and
  `aws_elbv2_rule` evidence attached to matched load balancers.
- `OriginCandidateSet`, `OriginCandidateFacts` & `OriginCandidateFact` — typed
  immutable result holding loaded candidate rows plus `Truncated`,
  `CandidatesTruncated` (Step 1 origin candidate `LIMIT MaxRows+1` overflow),
  and `SecurityEvidenceTruncated` (Step 2 listener, ingress SG rule, or
  listener rule `LIMIT MaxRows+1` overflow). `Facts` is read with `Len()` and
  `All()` (which yields copies); `Payload` is the JSON text as a `string`.
  `NewOriginCandidateFacts` copies its input into such a list.

## Invariants

- Every SQL branch joins `ingestion_scopes` (`status = 'active'`) with
  `scope_generations` (`status = 'active'`), filters `fr.is_tombstone = FALSE`,
  and requires `graph_projection_phase_state` `phase = 'canonical_nodes_committed'`
  (`aws_resource_materialization:` / `gcp_resource_materialization:`) so
  uncommitted or deleted generations never correlate or drive false bypass states.
- Queries probe `MaxRows+1` (default `DefaultMaxOriginCandidateRows = 50000`)
  ordered by `(observed_at ASC, fact_id ASC)` and surface `Truncated=true` so
  callers fail closed to `origin_evidence_truncated`.
- Query contexts carry `db.WithQuerySummary` tags
  `cloudflare.load_origin_candidates_watermark`,
  `cloudflare.load_origin_candidates`, `cloudflare.load_origin_listeners_and_sgs`,
  and `cloudflare.load_origin_listener_rules`.
- `OriginCandidateStore` caches one immutable `OriginCandidateSet` snapshot per
  effective `MaxRows` limit for `CacheTTL` (default `DefaultOriginCandidateCacheTTL = 30s`;
  `CacheTTL < 0` disables caching and `InvalidateCache()` drops cached snapshots
  and blocks stale in-flight repopulation). A hit returns that snapshot without
  copying it, so its only cost is the watermark read. Keep every field of
  `OriginCandidateFact` a string or `time.Time`: a slice, map, or pointer field
  would let a caller write into the shared snapshot. Every cached read first
  validates against a lightweight Postgres committed-origin watermark over
  `ingestion_scopes`, `scope_generations`, and `graph_projection_phase_state`
  so cross-pod AWS/GCP commits, generation rollovers, retirements, or phase
  re-commits invalidate immediately without waiting for TTL expiry.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/storage/postgres/cloudflare
ESHU_CLOUDFLARE_STORE_PROOF_DSN="postgres://eshu:<password>@localhost:15432/eshu?sslmode=disable" \
  ESHU_CLOUDFLARE_STORE_PROOF_DISPOSABLE=1 \
  GOTOOLCHAIN=go1.26.12 go -C go test -v -race -count=1 ./internal/storage/postgres/cloudflare -run 'TestCloudflareStoreLive'
```
