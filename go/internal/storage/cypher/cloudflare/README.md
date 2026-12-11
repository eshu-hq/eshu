# internal/storage/cypher/cloudflare

Cypher writer for `DomainCloudflareResourceMaterialization` (`cloudflare_origin_edges`).

## Exported Surface

- `CloudflareGraphWriter` — batched Neo4j/Cypher executor wrapper (`NewCloudflareGraphWriter`), wrapped in `graphowner.NewCloudflareGraphLockedWriter` in `cmd/reducer`.
- `WriteCloudflareNodeProperties` — idempotent batched `MATCH (r:CloudResource {uid: row.uid}) SET ...` updating Cloudflare provider, origin-bypass posture, and WAF ruleset detail properties (`zone_id`, `zone_name`, `zone_uid`, `phase`, `ruleset_kind`, `rule_count`, `enabled_rule_count`, `managed_ruleset_refs`, `action_counts_json`, `rule_summaries_json`, `rule_summaries_truncated`) on already-materialized nodes without fabricating stub nodes. Every row carries every key; nil clears stale values on superseding generations.
- `WriteCloudflareEdges` — closed-vocabulary batched `MATCH-MATCH-MERGE` writer for `FRONTED_BY` (`origin -> cfDNS`), `ROUTES_TO` (`cfDNS -> origin`), and `IN_ZONE` (`zone-scoped WAF ruleset -> parent zone`), keyed by `{scope_id: row.scope_id}` on `MERGE` so identical edges emitted from sibling scopes remain independent relationships.
- `RetractCloudflareEdges` / `RetractStaleCloudflareEdges` — scoped `evidence_source = "reducer/cloudflare-resource"` edge retraction matching `(:CloudResource)-[rel:FRONTED_BY|ROUTES_TO|IN_ZONE]->(:CloudResource)` filtered by `rel.scope_id` and `rel.evidence_source` (preserving sibling scopes sharing a `:CloudResource` UID; validated by unit, cost-counting, and live Neo4j `PROFILE`/retraction proofs in `writer_live_test.go` under `-tags live_nornicdb_answer_truth`).
- `CloudflareRelationshipTypes`, `CanonicalCloudflareEdgeUpsertCypherFormat`, `RetractCloudflareEdgesCypher`, `RetractStaleCloudflareEdgesCypher`, `EvidenceSource`, `ResolutionModeHostnameExact`, `ResolutionModeIPUnique`.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/storage/cypher/cloudflare
GOTOOLCHAIN=go1.26.12 go -C go test -tags live_nornicdb_answer_truth -race -count=1 ./internal/storage/cypher/cloudflare -run TestCloudflareWriterLiveProjectionRetractionAndProfile
```
