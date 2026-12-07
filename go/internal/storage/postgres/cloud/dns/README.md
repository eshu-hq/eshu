# internal/storage/postgres/cloud/dns

Postgres persistence and active-generation read model for materialized
multi-cloud DNS records (`dns_records_current`, migration `447_dns_records_current.sql`).

## Exported Surface

- `Store` — transaction-safe writer (`ReplaceGenerationRecords`) for atomic per-`(scope_id, generation_id)` DNS record materialization and active sibling-resource lookup (`LoadActiveAccountResources`).
- `Reader` / `ReadDNSRecords` — bounded, keyset-paginated active-generation reader (`ingestion_scopes` + `scope_generations` join) with strict scoped-grant enforcement and `db.WithQuerySummary` spans.
- `Record`, `Filter`, `Page`, `Cursor`, `AccountResourceFact` — typed read/write models and validated cursor helpers.
- `ErrInvalidFilter`, `ErrInvalidCursor` — typed validation errors mapped to HTTP 400 by the query handler.

## Invariants

- Empty tenant grants (`!AllScopes` with empty `AllowedScopeIDs` and empty `AllowedRepoIDs`) return an empty `Page` without issuing any SQL query.
- Reads filter via active `ingestion_scopes` (`status = 'active'` and `active_generation_id = r.generation_id`) and `scope_generations` (`status = 'active'`) semi-join so superseded or pending generations never leak onto read surfaces and selective `dns_records_current` indexes anchor reads directly.
- Only non-empty caller filter predicates are appended to the SQL `WHERE` clause so planner index selection remains sharp.

## Verification

```bash
GOTOOLCHAIN=go1.26.11 go -C go test -race -count=1 ./internal/storage/postgres/cloud/dns
```
