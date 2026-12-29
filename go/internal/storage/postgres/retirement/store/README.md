# storage/postgres/retirement/store

Package `store` is the single-transaction retirement store over the
`repository_retirements` tombstone table. It opens tombstones, fences
repositories, purges retired repositories, stamps the intent barrier,
captures graph retract keys, and reads tombstone state. The parent
`postgres` package keeps compatibility aliases for existing callers and
owns the ingestion-side derived-scope gate. The sibling `retirement`
package owns the runner's lease-claim lifecycle over the same table.

## Ownership boundary

This package owns the operator retirement statements: tombstone insert,
open-row read, and dry-run preview in `records.go`; the phase-1 fence
and its attempt, scan, and SQL files; the purge, its SQL, and its sweep
in `purge.go`, `purge_sql.go`, and `purge_sweep.go`; the intent barrier
stamp and quiescence recheck in `barrier.go`; graph retract key capture
in `capture.go`; tombstone summary and page reads in `reads.go`; and the
derived go-evidence fence in `go_evidence.go`. It is a leaf package
with no upward or parent-package imports.

## Fence and purge contract

- The fence locks the repository's full scope set, derived
  go-reachability scopes included by exact built id, supersedes live
  generations, marks projector and reducer rows superseded with the
  retirement failure class, nulls active pointers, and asserts under
  lock that no live generation, markable reducer row, or live lease
  remains. Lock contention restarts the attempt a bounded number of
  times; terminal live generations fail closed.
- The purge runs behind the terminal gate: any pending or active
  generation blocks it. Cascade counts are pre-counted into the
  deleted-row ledger (derived scopes and their facts named separately)
  before the deletes run, and the derive advisory-lock wait is bounded
  by the lock budget, which restores the transaction's prior
  `lock_timeout`.
- Every write is idempotent under retry: markers insert on conflict,
  marks re-run safely, and a lost lease or budget exhaustion rolls the
  whole transaction back with nothing written.

## Derived scopes

A derived go-reachability scope carries no repository id in its
partition key; its scope id is the `go-reachability://` prefix plus the
repository id. Scope resolution therefore matches the partition key or
the exact built derived id, never a prefix or LIKE pattern, so one
repository's fence can never erase another repository that shares an
id prefix.
