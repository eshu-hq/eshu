# Postgres Dead-Client Bound

Eshu asks PostgreSQL to end a session whose client stopped answering, so the
locks that session holds are released in a bounded time (#12610).

## Why A Bound Is Needed

A client process that exits closes its socket, and PostgreSQL rolls its
transaction back at once. A client host or network that dies sends nothing, so
the server keeps the session, and its locks, until the operating system gives
up on the socket. With default TCP settings that can take hours.

`idle_in_transaction_session_timeout` does not cover this case. PostgreSQL arms
that timer only when it sends `ReadyForQuery`, which follows `Sync`. A client
that dies partway through a pipeline leaves a session in state `active`, wait
event `ClientRead`, holding every lock the statements it did send have taken.

## Configuration

| Variable | Default | Values |
| --- | --- | --- |
| `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` | `1m` | `0` disables; otherwise whole seconds from `6s` to `1h`. |

For a timeout `T`, every new pooled connection starts with these settings, sent
as startup parameters with no extra round trip:

| Setting | Value | At `1m` |
| --- | --- | --- |
| `tcp_keepalives_interval` | `T / 6`, whole seconds | 10 s |
| `tcp_keepalives_count` | `3` | 3 |
| `tcp_keepalives_idle` | `T` minus three intervals | 30 s |
| `tcp_user_timeout` | `T` | 60000 ms |

The keepalives cover a client that is silent while the server waits to read.
`tcp_user_timeout` covers data the server sent that was never acknowledged.

A value the DSN already sets wins, either as its own parameter
(`?tcp_user_timeout=0`) or inside `options`.

The bound applies to the pools opened by `runtime.OpenPostgres*` (ingester,
reducer, projector, bootstrap, coordinator, collectors, webhook intake) and to
the API and MCP writer and reader pools.

## Why Not transaction_timeout

Eshu declares no PostgreSQL floor. Every CI lane and Compose tag uses
PostgreSQL 18, but the only enforced floor is 18.7, for reader snapshot export,
and the diagnostics queries still handle releases before 17.
`transaction_timeout` does not exist before PostgreSQL 17, so sending it would
refuse connections on an older server. It also ends any transaction that runs
too long, dead client or not, and Eshu runs long backfills, sweeps, and index
builds. The TCP settings work on older releases (`tcp_user_timeout` needs
PostgreSQL 12) and act only on a silent client.

## How It Shows Up

At startup each pool logs one `postgres.session.dead_client_bound` record with
the values in force under `postgres_session`. The pools opened by
`runtime.OpenPostgres*` write it through Go's default logger, as a text line on
standard error; the API and MCP pools use their structured logger.

When the bound ends a session, PostgreSQL:

- logs `could not receive data from client: Connection timed out`, and
  `unexpected EOF on client connection with an open transaction` when a
  transaction was open;
- rolls the transaction back and releases its locks;
- counts the session in `pg_stat_database.sessions_abandoned` (PostgreSQL 14
  and later):

```sql
SELECT datname, sessions_abandoned
FROM pg_stat_database
WHERE datname = current_database();
```

A client that was alive sees a broken connection on its next use. Queue work is
retried as for any lost connection.

## Limits

- A client that is alive but stuck (a paused process, a deadlocked worker)
  still answers keepalives. `idle_in_transaction_session_timeout` or, on
  PostgreSQL 17 and later, `transaction_timeout` set on the Eshu role covers
  that, if you accept what each one ends.
- A live client that stops reading a large result for the whole timeout can be
  disconnected by `tcp_user_timeout`. Raise the timeout if you see that.
- The settings have no effect on a Unix-domain socket.
- A PostgreSQL server on macOS, BSD, or Windows does not implement
  `TCP_USER_TIMEOUT`. Connections succeed and the `tcp_keepalives_*` settings
  apply, while PostgreSQL logs
  `setsockopt(TCP_USER_TIMEOUT) not supported`.
- A connection pooler may refuse unknown startup parameters. Set the variable
  to `0` there and configure keepalives on the server or pooler instead.
- Not covered: pools a `coreserve` host opens with its own connector, the
  `eshu admin` credential commands, and the local supervisor's short-lived
  pools. Set the parameters in their DSN if their host is remote.

## Transactions That Hold Locks Across Client Reads

Every transaction with more than one statement holds its locks while the server
waits for the next one, and a single autocommit write holds them between
`Execute` and `Sync`. The bound covers all of them on the pools above. The
tables list the ones whose locks can block other workers.

Session advisory locks, held until the session ends:

| Holder | Scope |
| --- | --- |
| Reducer backfills (package manifest, security alert key, supply-chain supports) | one per backfill |
| Schema bootstrap | the whole database |
| Secret-lines bulk load, run fence, and deferred writer | the side-table rebuild |
| Search index reindex; advisory rollup sweep | one reindex key; one sweep |

Transaction advisory locks:

| Holder | Scope |
| --- | --- |
| Partition lease claim and release (one pipeline) | one projection domain |
| Graph node owner gates (held across the graph write) | each graph node uid in the chunk |
| Deferred maintenance and generation commit; its barrier | one repository partition; global |
| Projector Ack journal gate; changed-since link slots | global, shared; one slot |
| Reducer activation rendezvous and claim conflict keys | one scope; one conflict key |
| Supply-chain impact writer, Go evidence fence, winners sweeps and shards | scope generation; winners domain or shard |
| Current-state stores (Kubernetes, PagerDuty, observability, cloud posture, cloud DNS, Terraform catalog) | one cluster, scope, or catalog key |
| Infra inventory, config artifacts, asset keys | one repository or asset scope |
| Platform graph and package registry identity | one identity |
| Workflow open targets and slot progress | one target key |
| Identity bootstrap and MFA reset | global; one user |
| Retention sweeps and status summary | one set, generation, or sweep |
| Content search index finalizer | global |

Row and table locks:

| Holder | Scope |
| --- | --- |
| Repository retirement fence and purge | the `fact_work_items` table (`EXCLUSIVE`) and the repository's `ingestion_scopes` rows |
| Projector and reducer claim, Ack, fail, and replay | `fact_work_items` rows, plus scope and generation rows on Ack |
| Admin reopen and refinalize | the reopened queue rows |
| Generation and evidence retention | the pruned generations' rows |
| Workflow control, webhook and freshness trigger claims | the claimed rows |
| Identity, sign-in policy, provider config, suppression mutations | the mutated rows |
| Every other write transaction | the rows it inserts, updates, or deletes |

## Related Docs

- [Postgres Tuning](postgres-tuning.md)
- [Connection Budget](postgres-connection-budget.md)
- [Runtime And Storage Environment](environment-runtime-storage.md)
