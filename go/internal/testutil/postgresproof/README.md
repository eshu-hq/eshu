# postgresproof

## Purpose

`postgresproof` creates an empty PostgreSQL database, or an isolated schema,
for live tests that need destructive schema or data setup.

## Ownership boundary

This package owns proof-database and proof-schema creation, connection
setup, and cleanup, and the DSN validation of `OpenDisposableDatabase`. It does not bootstrap Eshu's schema or seed fixtures. The calling test
owns those steps after it receives the isolated connection.

## Exported surface

- `OpenDisposableDatabase` creates a random database from `template0` and
  drops it during test cleanup (database.go).
- `WithClientReceiveBuffer` is an opt-in `OpenOption` of
  `OpenDisposableDatabase` and `OpenBootstrapTemplateClone` (receive_buffer.go).
  It wraps the handle's pgx `DialFunc`, keeping the dialer and keepalive pgx
  configured, sets `SO_RCVBUF` on each TCP connection, and logs `requested`,
  `reported`, and `rmem_max` once per handle. Other connection types are left
  alone. A latency proof uses it so a small initial receive window cannot stall
  a large read until the server's next window probe.
- `OpenDisposableBootstrapDatabase` opens that disposable database and runs
  the caller's apply (usually the full production bootstrap) on it before
  returning, so public-qualified `SECURITY DEFINER` bodies install into
  `public` (database.go). The caller passes the administrative DSN and the
  explicit opt-in; neither is derived.
- `OpenIsolatedSchema` creates and drops (under a bounded 2-minute cleanup
  timeout) a timestamped schema in the database its DSN names and runs the
  caller's schema setup on it; it supports subset DDL and non-authority
  full-bootstrap callers (`postgres.ApplyBootstrap*` under the test-only
  `PublicOnly` skip, which logs every skipped authority migration
  loudly), while authority proofs that need public-qualified `SECURITY DEFINER`
  bodies must use `OpenDisposableBootstrapDatabase` or
  `OpenBootstrapTemplateClone`, so this package still owns no Eshu schema
  (schema.go).
- `InstallTrigramExtension` installs `pg_trgm` in `public` under the
  transaction advisory lock `TrigramExtensionLockKey`, so concurrent proofs on
  one server install it one at a time. No code outside this package
  references the constant.
- `DeferredPartitionProofDSN` reads `ESHU_DEFERRED_PARTITION_PROOF_DSN`, then
  `ESHU_LATEST_GENERATION_PROOF_DSN`, or skips.
- `RaisePoolForConcurrentClaimers` sizes a proof pool to one pinned
  connection per concurrent claimer plus slack, so claim-race proofs never
  serialize behind one connection (pool.go). Callers prove the concurrency
  is real with distinct `pg_backend_pid` values and pool stats, not sleeps.
- `WaitAllVisible` runs `VACUUM ANALYZE` on an ordinary table or materialized
  view until `pg_class` shows every page all-visible, bounded by
  `VisibilityWaitTimeout` (15s), then fails the test with the
  `VisibilityDiagnostics` report (visibility.go). Any other relation
  kind (a partitioned parent, a view) fails before the first VACUUM. It never sets planner
  settings or runs `VACUUM (FREEZE)`; a proof that needs `Heap Fetches: 0`
  should also seed with `SET LOCAL synchronous_commit = on`.
- `VisibilityDiagnostics` returns `relpages`/`relallvisible`/`reltuples` and
  the possible horizon holders: same-database backends with `backend_xmin`,
  `backend_xid`, or `backend_type = 'autovacuum worker'`, this database's
  `pg_prepared_xacts`, and replication slots with `xmin` or `catalog_xmin`.
  Finding none does not establish a cause (visibility_report.go).
- `WaitClearXmin` waits until no other backend in the current database holds a
  `backend_xmin` snapshot and no `autovacuum worker` remains attached, bounded
  by `XminWaitTimeout` (10s). It verifies `pg_read_all_stats` membership first,
  fails loudly on missing privilege, and fails with the horizon-holder report
  on query error, cancellation, or timeout (xmin_wait.go).
- `OpenBootstrapTemplate` builds one template database per (proof server,
  flavour) per test process with the caller's apply and caches it;
  `OpenBootstrapTemplateClone` (or the error-returning
  `CloneBootstrapTemplate`) clones it into a fresh disposable database.
  `DiscardBootstrapTemplates` drops every template the process built, called
  from the owning test package's `TestMain` (template_clone.go;
  `OpenBootstrapTemplateClone` is in template_clone_open.go). Flavours are
  pinned apply shapes shared through `FlavourPublicBootstrap`,
  `FlavourPublicWithoutContentSearchIndexes`, and `FlavourIsolatedBootstrap`
  (the 276-shape production bootstrap in a fixed-name schema first on the
  search path, pg_trgm in public); distinct apply shapes need distinct
  flavours.

The godoc contract is in [doc.go](doc.go).

## Dependencies

`OpenDisposableDatabase` uses `pgx` to parse the administrative DSN and opens
a copied connection configuration whose database name is the generated proof
database and whose search path is `public`. Creating from `template0` excludes
extensions and relations installed in `template1`. Cleanup is registered
immediately after successful creation, closes the target pool, terminates the
database's other backends, and force-drops with a bounded SQLSTATE 55006 retry,
and reports cleanup errors. Every connection it opens to that database runs the infra read
model's derive-aware writer `SET`

## Telemetry

This test helper emits no metrics, spans, or structured logs. Test failures
identify the failed lifecycle step without printing the DSN. A handle opened
with `WithClientReceiveBuffer` writes one `client SO_RCVBUF:` line to the test
log.

## Gotchas / invariants

`OpenDisposableDatabase` must never accept an application database such as
`eshu`, and tests that use it must not issue `DROP SCHEMA` against its
administrative connection. Its opt-in value must be exactly `1`, and the DSN's
database must be exactly `postgres`. Its cleanup force-drops only a name it
generated. Callers that also invoke `WaitClearXmin` require `pg_read_all_stats`
membership (or superuser) so `pg_stat_activity` exposes other sessions'
`backend_xmin` and `backend_type`.

`OpenIsolatedSchema` applies none of those checks. It creates its schema in
whatever database the DSN names, installs `pg_trgm` there, and at cleanup runs
`DROP SCHEMA ... CASCADE` on that generated schema only, through its own
connection. Its callers take the DSN from `DeferredPartitionProofDSN` or
their own variables. The `live-postgres-readiness` runner refuses a proof DSN
that does not target the administrative `postgres` database or lacks its
`*_DISPOSABLE=1`; a local run outside the runner is not checked, so point it
only at a disposable server.

Linux caps `SO_RCVBUF` at `net.core.rmem_max` and reports twice the stored
value. Under `-race`, a `WithClientReceiveBuffer` request above that limit
fails the test; it is never skipped. Raise the limit on the proof host with
`sudo sysctl -w net.core.rmem_max=4194304`. The hosted `aws_cloud` proof step
does this in `.github/actions/postgres-scheduled-bulk/action.yml`.

## Related docs

The repository's live-test and database verification rules are in
[`docs/public/reference/local-testing.md`](../../../../docs/public/reference/local-testing.md).

Focused verification:

```bash
cd go
go test ./internal/testutil/postgresproof -count=1
```

## Keeping a clone for a lab run

`ESHU_PROOF_KEEP_DB=1` makes `OpenBootstrapTemplateClone` leave the clone database in place at the end of the test: the handle
is closed, the drop and its verification are skipped, and the clone's name is written to the test log (use `-v`). Drop it by
hand when finished. Unset, every clone is dropped and verified as before. It is for lab measurements against a seeded database,
never for CI.

## Finding write stop

Proof databases carry the finding-kind reject trigger
(`fact_records_reject_supply_chain_impact_finding` PR-C2 k, migration 358) **armed**, as
production does: a forgotten disarm fails loudly with SQLSTATE 55000, where a forgotten arm
would pass silently. A proof that must plant a frozen finding fact disables it around the
plant with `SeedFindingFacts` (the code under test runs armed); a proof that models a schema
from before C2 disables it for the whole test with `DisarmFindingWriteStopForTest`. Both
re-arm and fail the test if the trigger does not read enabled afterwards. Every caller is named,
with a reason, in the shrink-only allowlist of `finding_write_stop_allowlist_test.go`.

`DisarmFindingWriteStopForTest` re-arms in a `t.Cleanup`, which runs after every deferred call
in the test body and after every cleanup registered later. A caller must close the database it
passes from a `t.Cleanup` registered before the disarm, not with `defer` and not with a cleanup
registered after it; otherwise the re-arm fails with `sql: database is closed` and the stop
stays disabled for later tests on that database.
`finding_write_stop_close_order_test.go` fails on a file that passes a database to the helper
and either defer-closes the same expression anywhere in the file, or closes it from a `Cleanup`
written after the disarm in the same function declaration. It reads one file at a time and
matches by expression text, so it does not see a `Close` in another file, under another name (an
alias, or a value a helper returned), inside a function the `defer` or cleanup calls, in a
`Cleanup` of a different function declaration (such as the caller of a helper that disarms), or
one that is neither deferred nor registered with `Cleanup`.
