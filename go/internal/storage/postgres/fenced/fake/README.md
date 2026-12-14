# internal/storage/postgres/fenced/fake

A transactional `db.ExecQueryer` + `db.Beginner` test double for stores built
on [`fenced`](../README.md).

## Purpose

`fenced.ScopeTx` refuses a database that cannot open a transaction, and the
shared [`fake`](../../fake/README.md) double does not implement `Begin`. This
package gives the fenced stores (`workitem/readmodel`, `vault/readmodel`, `gcp/iam/readmodel`) one
recording double instead of a copy per test file.

## Exported surface

- `DB` -- set `ActiveGeneration` to answer the scope active-generation read
  (empty means no row), `Affected` to fix `RowsAffected` per query fragment,
  and `ExecErr` to fail every statement except the advisory lock. Inspect
  `Statements`, `Executed(fragment)`, `Commits`, and `Rollbacks`.
- `Statement` -- one recorded `ExecContext` call.

## Boundary

Test support only; production code must not import it.
