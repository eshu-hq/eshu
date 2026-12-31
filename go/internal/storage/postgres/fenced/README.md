# internal/storage/postgres/fenced

Shared write machinery for Postgres current-state read models that use the
 generation-aware fence: table specs, batched UNNEST upsert and
tombstone SQL, the scope advisory-lock transaction, and cell formatters.

## Contract

| Piece | Behavior |
|---|---|
| `Fence` / `Fence.After` | Aliased from `internal/contract/model/fenced`. Same generation: `(fencing_token, observed_at)`. Different generation: `(observed_at, fencing_token, generation_id COLLATE "C")`. `OrGeneration` fills an empty generation with the write's own. |
| `WinsSQL` | The same rule as a SQL predicate. `orEqual` admits an equal fence within one generation so an identical replay converges. |
| `Table.UpsertSQL` | One batched `INSERT ... SELECT FROM UNNEST(...) ON CONFLICT (keys) DO UPDATE ... WHERE <WinsSQL>`; stamps `RowUpdatedColumn` with `NOW()`. |
| `Table.DeleteSQL` | Fenced tombstone delete: `$1` scope, then the non-scope keys and three fence cells as parallel `text[]`. |
| `ScopeTx` | One transaction, one `pg_advisory_xact_lock(hashtextextended(lockKey || '|' || scope, 0))`, then skip the whole write (superseded) when `ingestion_scopes.active_generation_id` is set and differs. Refuses a non-transactional database with `ErrTransactionRequired`. |
| `ExecUpserts` / `ExecDeletes` | At most `BatchSize` (500) rows per statement; return rows the fence admitted. |

Every input travels as text: `Bigint`, `Integer`, `NullBool`, `Timestamp`,
`NullTimestamp`, `TextArray` (a JSON string array), and `JSONB` cast in SQL.

## Users

- [`workitem/readmodel`](../workitem/readmodel/README.md) -- `work_items_current`
- [`vault/readmodel`](../vault/readmodel/README.md) -- `vault_inventory_current`

`supply/readmodel` predates this package and keeps its own copy of
the same rule; folding it onto `fenced` is a follow-up refactor.

## Tests

`fenced/fake` is a transactional recording double. Live plan and fence proofs
live with each table's package (`plans_live_test.go`, build tag
`postgres_live`).

This package emits no telemetry; the reducer
projectors that call the table stores own the
`eshu_dp_current_state_read_model_rows_total` counter, spans, and logs.
