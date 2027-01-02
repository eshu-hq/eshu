<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/rulepack

`rulepack` owns PostgreSQL persistence for `rule_pack_registry` and active
scope/generation discovery for reducer startup reconciliation.

## Ownership boundary

- `store.go` (`Store`, `NewStore`, `Record`, `ActiveScope`, `GrantedOutputs`,
  `PackMetadata`) reads and updates `rule_pack_registry` rows (`List`, `Get`,
  `UpsertActive`, `MarkRetired`) and reads active scopes from
  `ingestion_scopes` (`ListActiveScopes`, `ListActiveScopesForFactKinds`).
- Table and index DDL live exclusively in
  `go/internal/storage/postgres/migrations/033_rule_pack_registry.sql`.

## Dependencies

Depends only on `go/internal/storage/postgres/db`,
`go/internal/storage/postgres/array`,
`go/internal/storage/postgres/internal/pgshared`, and the Go standard library.
Never imports parent `storage/postgres`.

## Telemetry

`Store` emits no standalone metrics of its own; callers wrap the database
handle with `InstrumentedDB` (`eshu_dp_postgres_query_duration_seconds`).
