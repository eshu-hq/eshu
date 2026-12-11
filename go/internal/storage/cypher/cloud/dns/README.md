# internal/storage/cypher/cloud/dns

Graph persistence for multi-cloud DNS records (`:DNSRecord`), zone membership
edges (`IN_ZONE`), and exact routing edges (`ROUTES_TO`) under `cloud_dns`.

## Exported Surface

- `Writer` (`NewWriter`) — upserts `:DNSRecord` nodes (`WriteDNSRecordNodes`), upserts closed-vocabulary `IN_ZONE`/`ROUTES_TO` edges (`WriteDNSRecordEdges`), and runs sequential autocommit generation/scope/uid-scoped edge and node retractions (`RetractStaleDNSRecordEdges`, `RetractStaleDNSRecordNodes`, `RetractDNSRecordEdges`, `RetractDNSRecordEdgesByUIDs`, `RetractScopeDNSRecordNodes`).
- `Phase`, `EvidenceSource`, `DNSRecordLabel`, `DNSRelationshipTypes` — closed metadata and edge vocabulary (`IN_ZONE`, `ROUTES_TO`).
- `CanonicalDNSRecordNodeUpsertCypher`, `CanonicalDNSRecordEdgeUpsertCypherFormat`, `RetractDNSRecordEdgesCypher`, `RetractStaleDNSRecordEdgesCypher`, `RetractDNSRecordEdgesByUIDsCypher`, `RetractStaleDNSRecordNodesCypher`, `RetractScopeDNSRecordNodesCypher`.

## Invariants

- Edges use `MATCH-MATCH-MERGE` against existing `:DNSRecord` and `:CloudResource` nodes; endpoints are never fabricated.
- Retractions keep only indexed `:DNSRecord` predicates (`d.scope_id` or `d.uid`) on the outer `MATCH` and place `evidence_source` and `generation_id` predicates inside `CALL { WITH d ... }` so Neo4j 2026.08.1 uses index seeks.
- Edge/node deletes run through sequential autocommit `Execute` (`OperationCanonicalRetract`), never `ExecuteGroup`.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/storage/cypher/cloud/dns
```
