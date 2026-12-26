# storage/postgres/deadclient

Bounds how long a PostgreSQL session keeps its locks after its client stops
answering (#12610).

## Contract

- `Load(getenv)` reads `ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT` (default `1m`,
  `0` disables, otherwise whole seconds from `6s` to `1h`). A bad value returns
  `ErrInvalidTimeout`. `Bound.Validate` applies the same range to a bound
  built in code.
- `Bound.Apply(cfg)` adds `tcp_keepalives_idle`, `tcp_keepalives_interval`,
  `tcp_keepalives_count`, and `tcp_user_timeout` to a pgx config's startup
  parameters. A value the DSN already sets wins, in any letter case. A bound
  that fails `Validate` sends nothing and `Session.Log` warns with the error.
- `Session.Log` writes one `postgres.session.dead_client_bound` record.

The zero `Bound` is disabled.

## Invariants

- Settings are sent as PostgreSQL startup parameters rather than `SET`
  statements to avoid an extra round trip per connection and to preserve DSN
  overrides.
- Do not add `transaction_timeout` here: it is unavailable before PostgreSQL 17
  and would abort legitimate long transactions.
- Any new pool open site that runs transactions must apply the bound.

## Callers

`runtime.OpenPostgres*` (through
`infra/inventory.WriterConnectorWithRoleAttestorHooks`) and
`runtime/postgres.Open` (writer and reader pools) apply it.

Operator behaviour, limits, and the list of transactions it protects are in
[Postgres Dead-Client Bound](../../../../../docs/public/reference/postgres-operations.md#dead-client-lock-bound).
The live proof is `TestDeadClientBoundReleasesPartialPipelineLockAgainstPostgres`
in the parent package.
