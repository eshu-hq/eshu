# testutil/repodepfixture

Builds deterministic repository-dependency fixture fact sets and derives their
production repository catalog and discovered relationship evidence.

## Responsibilities

- Builds the eight-source repository dependency concurrency fixture
  (`ConcurrencyFacts`) and its retained-shape backfill proof expansion
  (`BackfillProofFacts`). Content facts carry eshu-parser v0.5.0
  `parsed_file_data.terraform_repo_references` so structured-only
  discovery can emit the eight expected evidence facts.
- Derives the production repository catalog (`RepositoryCatalog`) and
  discovered relationship evidence (`DiscoveredEvidence`) from fact envelopes.
- Shared between parent-module Postgres relationship-family proofs
  (`go/internal/storage/postgres/relationship_family_*_test.go`) and
  `go/tools/internal/ifa` so both exercise the exact same fixture shapes.

## Dependencies

- Parent-module domain packages only (`facts`, `facts/cloud`, `relationships`,
  `scope`).

## Telemetry and Operations

- Pure test fixture builder; emits no metrics, spans, or logs.

## Proof

```sh
cd go && go test -count=1 ./internal/testutil/repodepfixture/...
```
