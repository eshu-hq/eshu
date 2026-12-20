# Cloud Resource-Type and Relationship Verb Catalog (`query/cloud/catalog`)

`query/cloud/catalog` holds query-side static lookup tables for cloud
surfaces without importing `internal/collector/...`:

1. **Supported cloud resource-type catalog (#12360):** every AWS
   `(service_kind, resource_type)` pair plus the six Cloudflare
   `CloudResource`-projected kinds in deterministic `(provider, service_kind,
   resource_type)` order.
2. **AWS cloud relationship verb catalog (#12361):** the closed set of
   materialized `AWS_*` cloud topology relationship verbs used for query-side
   verb validation before Cypher interpolation.

## Purpose and ownership boundary

Owns static provider-composing catalogs and lookup tables only: no reads, no
HTTP, no SQL, no Cypher.

- **Resource types:** `GET /api/v0/cloud/resource-types` and `GET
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
- **AWS relationship verbs:** `POST /api/v0/relationships/edges` validates
  dynamic `AWS_*` topology verbs against this package before interpolating the
  canonical mixed-case relationship type into Cypher. The verb lists in
  `aws_relationship_verbs_a.go` and `aws_relationship_verbs_b.go` are kept in
  byte-exact lockstep with `Relationship*` constants in
  `go/internal/collector/awscloud/catalog` by
  `aws_relationship_verbs_sync_test.go`.

## Exported surface

- `ProviderAWS`, `ProviderCloudflare`: closed provider values (`"aws"`,
  `"cloudflare"`).
- `Entry{Provider, ServiceKind, ResourceType}`: one supported cloud resource
  type.
- `AllEntries() []Entry`: full resource-type catalog in canonical sort order.
- `LookupAWSRelationshipVerb(verb string) (string, bool)`: resolves any casing
  of a known `AWS_*` verb to its canonical mixed-case graph token.

## Dependencies

Depends on standard library packages (`slices`, `strings`), the generated
snapshot literals (`aws_snapshot_*.go`, `aws_relationship_verbs_*.go`), and
`internal/facts/cloud` (Cloudflare fact-kind constants) only. It must never
import the collector, reducer, storage, or MCP layers: consumers bridge from
here, and the snapshots keep the collector tree out of the `go/cmd`
dependency closure.

## Telemetry

None; this package holds static read-only catalogs and lookup tables.

## Verification

Run `(cd go && go test -race -count=1 ./internal/query/cloud/catalog ./internal/collector/awscloud/catalog)`.
