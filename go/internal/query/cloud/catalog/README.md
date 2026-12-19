# Supported Cloud Resource-Type Catalog (`query/cloud/catalog`)

`query/cloud/catalog` composes the canonical supported cloud resource-type
catalog for #12360: every AWS `(service_kind, resource_type)` pair plus the
six Cloudflare `CloudResource`-projected kinds, in deterministic `(provider,
service_kind, resource_type)` order.

## Purpose and ownership boundary

Owns the provider-composing catalog only: no reads, no HTTP, no SQL, no
Cypher. `GET /api/v0/cloud/resource-types` and `GET
/api/v0/cloud/resources/summary` with `include_catalog=true` merge these
entries as zero-count rows over observed grouped counts fetched first from
Neo4j (unscoped non-origin fast path) or the Postgres owner ledger (scoped
callers and `management_origin` filters). Catalog rows carry no tenant data,
so they never widen a scoped grant. The AWS half is a generated literal
snapshot (`aws_snapshot_*.go`) of the single-owner collector
`awscloud/catalog` registry: the query tree must not import the collector
tree (`TestCmdPackagesDoNotImportAWSCloudOrSDK`), so the compiler-checked
pairing lives in the registry and `TestCloudCatalogSnapshotInSync` in the
collector catalog keeps the snapshot byte-identical (regenerate with
`UPDATE_CLOUDCATALOG_SNAPSHOT=1`). The Cloudflare side is drift-gated by
`TestCloudflareCatalogMatchesNodeRowBuilders` here, which AST-scans
`reducer/cloudflare/node_rows.go` so a 7th `*NodeRow` builder fails without a
catalog entry.

## Exported surface

- `ProviderAWS`, `ProviderCloudflare`: closed provider values (`"aws"`,
  `"cloudflare"`).
- `Entry{Provider, ServiceKind, ResourceType}`: one supported type.
- `AllEntries() []Entry`: full catalog in canonical sort order.
- `EntriesForProvider(provider string) []Entry`: per-provider slice in
  canonical order (empty provider returns all; unknown returns empty).

## Dependencies

Depends on the generated `aws_snapshot_*.go` literals and
`internal/facts/cloud` (Cloudflare fact-kind constants) only. It must never
import the collector, reducer, storage, or MCP layers: consumers bridge from
here, and the snapshot keeps the collector tree out of the `go/cmd`
dependency closure.

## Verification

Run `go -C go test -race -count=1 ./internal/query/cloud/catalog`.
