# PostgreSQL read routing

API and MCP use two logical PostgreSQL connections: a writer for authoritative
control and mutations, and a guarded reader for business queries. Collectors and
ingesters keep their writer paths; reducers write to the primary and can
optionally offload bounded heavy supply-chain reads to a standby when
`ESHU_POSTGRES_READ_ROUTING=lsn-fenced` (or run staged winners audits with
`staged-audits`). Neo4j routing is unchanged.

```mermaid
flowchart LR
    C[Collectors and reducers] -->|Write facts and queues| W[PostgreSQL primary]
    U[Engineer or MCP client] --> A[Authentication on primary]
    A --> F[Capture committed visibility checkpoint]
    F --> R[Guarded reader pool]
    W -->|Physical streaming replication| R
    R -->|Current business results| U
```

## Connection settings

| Setting | Meaning |
| --- | --- |
| `ESHU_POSTGRES_DSN` | Writer DSN; `ESHU_CONTENT_STORE_DSN` is the legacy fallback. |
| `ESHU_POSTGRES_PRODUCER_DSN` | Separate producer credential for the in-repo vulnerability-intelligence public advisory path. Requires a producer role contract and never falls back to the writer. |
| `ESHU_POSTGRES_READ_DSN` | Optional reader DSN. Omitted means the exact writer DSN. |
| `ESHU_POSTGRES_READ_TOPOLOGY` | `primary` or `standby` when the role boundary is enabled. This asserts routing independently of DSN string equality; the connected backend is still checked. |
| `ESHU_POSTGRES_READ_MEMBERS` | Optional nonempty credential-free JSON inventory of direct physical readers (`id`, `host`, `port`). One member has no reader redundancy. Omit for the legacy reader Service path. |
| `ESHU_POSTGRES_READ_ROUTING` | Optional reader routing mode (`off`, `stale-audits`, `staged-audits`, `lsn-fenced`; default `off`). `lsn-fenced` routes bounded heavy supply-chain reducer reads through `ReadAtOrAfterLSN` with lag and `SQLSTATE 40001` primary fallback (#11938). |
| `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` | Bounded WAL replay catchup wait timeout for `ESHU_POSTGRES_READ_ROUTING=lsn-fenced` (default `250ms`, positive and at most `500ms`). Past this wait, the read falls back to primary. |
| `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT` | Per-statement timeout inside `lsn-fenced` standby read transactions (default `15s`, positive and at most `15s`). |
| `ESHU_POSTGRES_MAX_OPEN_CONNS` | Total open connections across both pools per API/MCP process; default 30, minimum 2. |
| `ESHU_POSTGRES_MAX_IDLE_CONNS` | Total idle connections across both pools; default 10. |
| `ESHU_POSTGRES_READ_MAX_OPEN_CONNS` | Reader allocation, default half the total; writer gets the remainder. |
| `ESHU_POSTGRES_READ_MAX_IDLE_CONNS` | Reader idle allocation, default half without an inventory; with direct members, at least four per member within the unchanged total budget. An explicit lower value fails startup. |
| `ESHU_POSTGRES_EXPECTED_SYSTEM_ID` | Optional independently supplied physical cluster identity. |

A single-instance install can set both DSNs to exactly the same string or omit
the reader DSN. The process creates a private read-only session pool alongside
the writer pool. This separates ownership and connection budgets; one database
still shares CPU, memory, and storage between reads and writes.

With `ESHU_POSTGRES_ROLE_CONTRACT_JSON`, the reader must have its own credential
and `ESHU_POSTGRES_READ_TOPOLOGY` must be explicit. Set `primary` for a separate
SELECT-only reader login on the same physical primary, or `standby` for a
physical replica. Each new writer and reader connection attests its actual
login, effective role, database, protected policy revision, and fixed privilege
profile before a query can use it. A pod's JSON is an expected assertion and
contract reference; it cannot authorize a privilege or substitute for the
database-owned registry. `ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED=true` makes
an empty contract Secret value fail before a dial. A missing or stale contract
fails startup or a new connection. Roll out the contract Secret before
enabling the boundary flag: create the Secret, restart the pods so each
connection attests, then set the flag. (The chart-side rollout order moved
with the deploy lanes to eshu-hq/eshu-deploy in #9461.)

Without a member inventory, both DSNs accept native pgx host lists, for example:

```text
host=reader-a,reader-b port=5432,5432 dbname=eshu user=reader sslmode=verify-full
```

Reader host order is randomized for each new physical connection. Existing
pooled connections remain attached to their selected host; requests are not
round-robin balanced. Multiple hosts share one configured reader pool budget.
Writer candidates must reach the same accepted writable primary incarnation.
This is not independent multi-primary replication.

For request-scoped reader affinity, set `ESHU_POSTGRES_READ_MEMBERS` to a JSON
array such as:

```json
[
  {"id":"read-0","host":"reader-0.example","port":5432},
  {"id":"read-1","host":"reader-1.example","port":5432}
]
```

Each host must reach its physical standby directly, not a
load-balanced Service or proxy. The `host` field accepts a DNS name, IPv4
address, or bare IPv6 literal (including a zone when needed); do not include
IPv6 brackets or a port in `host`. The numeric `port` field is separate. The
single-host `ESHU_POSTGRES_READ_DSN` supplies shared
database, credentials, and TLS settings; configure its transport explicitly so
pgx has no alternate-host or TLS fallback. Prefer verified TLS when the reader
certificates support it. No credentials belong in the inventory. The total
reader connection allocation is divided across members, with at least four
open and four idle connections for each member's snapshot-set reads. With two
members and the default 10 idle connections, eight go to readers and two
remain for the writer. More members require a large enough
`ESHU_POSTGRES_MAX_IDLE_CONNS` total; startup rejects a smaller total or an
explicit reader idle allocation below four per member. Open limits do not rise.

Membership is fixed at startup. An unreachable member is ineligible; a role,
cluster, database, or direct-address mismatch fails startup. One qualified
member can continue serving reads if another is unavailable, but adding or
readmitting a member requires a reviewed API/MCP restart. A four-connection
snapshot set is pinned to one member from reservation through cleanup. A
one-member inventory has no reader redundancy: if its standby is lost,
guarded reads fail closed instead of switching to the writer. When a
qualified fleet connection is lost during an unscoped code-topic investigation,
Eshu retries that *whole* read once on a fresh snapshot while the request
deadline allows it. Selection uses shared round-robin ordering and available
capacity, so the retry may select the same member again. It does not retry
individual SQL statements or silently route reads to the writer. This is
reader availability and scale-out, not writer scaling,
automatic primary failover, or proof of a particular latency budget.

For request-time setup, Eshu divides the remaining reader replay window among
the eligible, untried members after it reserves a whole snapshot set. The last
member receives the remaining time. This protects a healthy reader whose four
connection fences take more than 100 ms, but a stalled first member can use
about half the window before failover. With the default two-second window and
two readers, degraded-path failover may exceed one second. The normal endpoint
latency target does not establish a subsecond failover guarantee.

## What reads and writes use

Business content, status, freshness, incident, infrastructure, supply-chain,
semantic-search, and admin inspection reads receive the reader port. Login,
revocation, permissions, token usage, provider configuration, governance audit
appends, mutations, recovery, and startup work remain authoritative on the
writer. Read-only audit inspection uses the reader. HTTP method alone does not
determine ownership: some POST routes only inspect data.

Authentication runs before the checkpoint. Each authorized business dispatch
captures a WAL insertion point after required committed writes. Each SQL read
checks the exact borrowed reader's role and identity, then waits for its replay
to reach that point. The writer connection is returned before this wait. A
read-only repeatable-read snapshot fences once and retains its connection until
commit, rollback, or cancellation.

Status full and filtered reads use one five-second bounded snapshot after the
request checkpoint. They release the reader transaction before collecting
live activity and serializing the response. Read and transaction failures
return an error rather than a partial status snapshot. Each status snapshot
transaction first runs `SET LOCAL jit = off`, so no statement in the status
snapshot transaction pays a PostgreSQL JIT compile; live activity runs after
the transaction with the server setting. The setting ends with that
transaction on commit and rollback, and other reader transactions keep the
server's `jit` setting. A failed `SET` fails the read and records
`stage="transaction_control"` with a non-`ok` outcome on
`eshu_dp_postgres_reader_stage_duration_seconds`. The
`postgres.status_snapshot` span carries `jit=off` when the setting applied. Readiness uses one guarded status query
without opening a snapshot transaction.

Streaming replication is asynchronous. The guard promises visibility through
the captured checkpoint or an explicit error; it cannot promise the reader
shows every write committed while the response is being assembled. Separate
ordinary reads are not one shared snapshot; code-topic snapshot-set workers
explicitly share one exported snapshot on one member. A future mixed
mutation/read path must capture again after its mutation commits before using
the reader.

## Failure and operations

A lagged, unreachable, or wrong-topology reader fails closed. Business reads
never silently switch to the writer. Writer acquisition and reader replay are
bounded; business SQL retains the caller's own deadline. The reader pool sets
`default_transaction_read_only=on` on every connection and reconnect.

For a sampled API or MCP request, the request trace records a
`postgres.reader_query_start` event before guarded business SQL. The backend
PID and TCP peer address come from the exact borrowed lease. A per-`Access`
query sequence separates its calls. The socket peer can be a Service address. Use the actual reader pod identity and
`pg_stat_activity.backend_start` to distinguish PID reuse and prove the
physical destination. A missing event or
`postgres.backend.identity=unavailable` cannot qualify a cancellation claim. Query text and credentials are excluded.

Use a database role with appropriate read permissions. Session read-only mode
is a guard, not a replacement for database privileges. The writer and reader
roles need `EXECUTE` on `pg_catalog.pg_control_system()` for identity checks.
PostgreSQL restricts that function by default; a database administrator must
grant this exact privilege before the role-bound policy is installed. Do not
grant the broader `pg_monitor` role to the reader.

A reader that has not replayed to the writer checkpoint within the replay
window, or whose connection acquisition (pool wait or dial) or identity check
times out, is a retryable condition. A reader
failure that is not a timeout (authentication or TLS failure, connection
refused, permission denied on `pg_control_system()`, a client disconnect) is not
retryable and stays HTTP `500` with a fixed message and no `Retry-After`. API and MCP
clients receive HTTP `503` with error code `backend_unavailable`, a fixed message,
and `Retry-After: 2` (also `error.details.retry_after_seconds` in the envelope);
the Go error text and driver detail never reach the response. The writer
checkpoint step failure (the writer checkpoint query erroring or timing out, or
the writer failing its topology check; replay lag appears later, in the reader
fence) answers the same `503` and `Retry-After`. Retry after the hinted delay. `Retry-After` is set only on
these transient verdicts and on the auth path's identity-store `503` (see
[HTTP API](../reference/http-api.md#postgresql-reader-fence-failures)); a permanent `503` such as a route that needs an
unconfigured graph backend, or a checkpoint source that was never configured
(unreachable in the API and MCP binaries, which fail startup first), carries none. The
reader fence context inherits the request's own deadline, so a parent or handler
budget that expires during a borrow, identity check, or replay now answers this
retryable `503` where it previously answered `500` (or `504` on a route that
classified the error with the bounded-read classifier). That is defensible (the request
did not fail on a bounded graph read, and a retry may land inside a fresh
budget); operators will see the `503` with `outcome="deadline"` on the
`reader_borrow`, `reader_identity`, or `reader_replay` stage. A burst of these `503` responses points at replica lag, for
example long snapshot reads on a replica with `hot_standby_feedback=off` and a
short `max_standby_streaming_delay` causing recovery conflicts; check replay lag
on the replica before widening any Eshu timeout. To tell the two causes apart,
read `eshu_dp_postgres_reader_stage_duration_seconds` with `role="reader"`:
`stage="reader_replay"` with `outcome="deadline"` is a replica that missed the
checkpoint, `stage="reader_borrow"` with `outcome="deadline"` is a pool-wait
or dial timeout, and a `reader_replay` `ok` tail near the replay window shows requests
that waited and then succeeded. A `reader_borrow`, `reader_identity`, or
`reader_replay` sample with `outcome="error"` is NOT a `503`: it is a permanent
reader failure (credentials, network, grants, a failing identity or replay
query) that answers `500`, so alert on it as a misconfiguration rather than
waiting for replica lag to clear. See [HTTP API](../reference/http-api.md#postgresql-reader-fence-failures).

`/readyz` checks both pools and the fenced status schema. `/healthz` remains
independent of dependencies. If status cannot be loaded, `/metrics` retains
valid independent OTEL samples and reports
`eshu_runtime_status_snapshot_available 0`; unavailable status families are
omitted. Reader stage durations and pool usage/wait signals identify lag and
pool pressure without exposing DSNs or SQL.
For fleet mode, `eshu_dp_postgres_reader_member_qualified` emits one
`member_ordinal` series per configured member. One series with value `1`
means one standby qualified at startup, not that a second standby is ready or
that the first remains healthy. Alert on a configured singleton as a lack of
read redundancy; `/readyz` and reader-stage failures report a later loss.

Startup records the primary's physical identity, postmaster incarnation, WAL
timeline, and flushed WAL position. A same-cluster primary restart (stop and
start, or a crash and recovery) recovers in place: the next connection that
sees the new incarnation checks that the system identifier, database, and
timeline are unchanged and that the primary's flushed WAL is at or past the
highest flushed position the API/MCP process has seen, then accepts it for
every pool. No API/MCP restart is needed, and `/readyz` turns ready again. This
was exercised with the default same-primary reader pool and with a reader pool
on a streaming standby, whose validator never compared the primary's
incarnation.

A promoted primary (new timeline) or a primary restored from an older
snapshot (flushed WAL behind what the process saw) is refused by design. The
process latches to the topology refusal until it restarts: the auth path
answers `503` and counts it as `failure_class=topology`, checkpoints fail, and `/readyz`
fails. Verify the intended database and replication lineage, then restart
the API/MCP deliberately. The log event `postgres.writer.lineage` reports
`outcome=accepted` or `outcome=latched` with its `reason`. A restarted
standby listed in `ESHU_POSTGRES_READ_MEMBERS` stays ineligible until the
process restarts; that is a known limitation.

## Reducer stale-reader startup retry

The reducer (#11306) defers opening the supply-chain-impact winners
stale-reader access until after its status server listens. A reader that is
not yet reachable at startup does not exit the process: the gate paces
open attempts about 250ms apart for up to 5 minutes, and `/readyz`
reports not-ready on the `winners_stale_access` probe while the gate waits.
Each attempt logs `winners stale access waiting for reader` with the attempt
count, the retry delay, and the redacted failure reason. Past the bound the
runner returns the same wrapped `supply chain impact winners stale access`
error, so a persistently unreachable reader still exits loudly. The retry
never falls back to the primary for the stale-access check, and any error
other than reader-unavailable fails fast on the first attempt.

## Shared-snapshot export qualification

Code-topic investigation (and the change-planning routes that read code-topic
evidence) runs a 16-term search as four probes that share one exported
snapshot: one reader runs `pg_export_snapshot()` and three run
`SET TRANSACTION SNAPSHOT`. Two upstream PostgreSQL 18 defects make that unsafe
on an unpatched build: a snapshot exported during recovery could omit
subtransaction XIDs (fixed by `ef89c839cdc8`, backpatched to `REL_18_STABLE` as
`74c9832ca610`), and an importing session's xmin could race VACUUM (fixed by
`ca99016f939d`, backpatched as `3977cde272bc`; this one also affects
primaries). PostgreSQL 18.6 was tagged before both backpatches.

Eshu therefore refuses shared-snapshot export by default on every reader
topology (the same-primary pool, a single standby pool, and every fleet
member) unless the reader build is qualified:

- **Version floor.** A reader whose `server_version_num` is `180007` or higher
  on major 18 qualifies with no configuration.
- **Declared build.** `ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS` is a
  nonempty JSON array such as
  `[{"server_version":"18.6 (eshu-pg 18.6-r2)","evidence":"sha256:<image digest>"}]`.
  `server_version` must equal `current_setting('server_version')` exactly: no
  trimming, case folding, or prefix match. `evidence` is required text of at
  most 256 characters that ties the build to its fix (image digest, package
  revision, or recipe reference). An empty array, a missing or empty field, a
  duplicate `server_version`, or malformed JSON fails startup.

A patched rebuild of 18.6 still reports `18.6` unless the image is built with
`--with-extra-version`, so set an extra-version suffix on the qualified image
and declare that full string. A bare label such as `18.6` is accepted but logs
a startup WARN (`event_name=postgres.reader.snapshot_export_declaration`)
because it matches every build with that label, patched or not, and cannot
detect an image pin that regresses.

Eshu reads `server_version` and `server_version_num` on the identity statement
every reader dial and borrow already runs, so the check adds no query. Every
refusal happens before any transaction begins or any snapshot is exported or
imported, so no business SQL runs. A reader already known to be unqualified is
refused without borrowing a connection; a borrowed snapshot connection whose
own identity check reports an unqualified build is released before its
`BEGIN`. In fleet mode an unqualified
member is skipped for snapshot sets and a qualified member serves them. The
client receives a permanent HTTP `503` `backend_unavailable` with
`error.details.reason: "snapshot_export_unqualified"` and no `Retry-After`
(see [HTTP API](../reference/http-api.md#postgresql-reader-fence-failures)).
There is no single-statement fallback, and ordinary fenced reads and single
snapshots keep working.

**Breaking change.** Any undeclared reader below 18.7 now answers every
code-topic and change-surface request whose topic expands to 16 terms with
that `503` until the operator upgrades the reader or declares the build. The
CI standby mirror of `postgres:18.6-bookworm` is one, and so is the local
Compose `postgres:18-alpine` tag while it resolves below 18.7 (the tag floats;
check `SHOW server_version`).

For local Compose, read `SELECT current_setting('server_version')` on the
Compose database and, only if you accept the risk on local data, declare that
exact string for the `eshu` and `mcp-server` services, for example in a
`docker-compose.override.yaml`:

```yaml
services:
  eshu:
    environment:
      ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS: '[{"server_version":"<exact server_version>","evidence":"local compose; unpatched"}]'
  mcp-server:
    environment:
      ESHU_POSTGRES_READ_SNAPSHOT_EXPORT_BUILDS: '[{"server_version":"<exact server_version>","evidence":"local compose; unpatched"}]'
```

At 3 AM, check in this order:

1. `eshu_dp_postgres_reader_snapshot_export_qualified` (0 or 1; one series
   per `member_ordinal` in fleet mode, unlabeled for a single pool). `0` means
   that reader will refuse every shared-snapshot request.
2. `eshu_dp_postgres_reader_snapshot_export_denials_total{reason}`:
   `no_declaration` means no build is declared; `undeclared_build` means a
   declaration exists but none equals the running reader's `server_version`
   (usually an image change or a missing extra-version suffix).
3. The startup log `postgres.reader.snapshot_export_qualification` (INFO when
   qualified, WARN when not) and the per-request WARN
   `postgres.reader.snapshot_export_denied`. Both carry `server_version`,
   `server_version_num`, `in_recovery`, `reason`, the matched `evidence`, and
   `member_ordinal` in fleet mode; neither carries a DSN, SQL, or credential.
   The denial WARN is not rate-limited: it fires once per refused request for
   the single pool, or once per member per refused request in fleet mode, so
   a busy unqualified reader logs at request rate. Silence it by declaring the
   build or upgrading the reader to 18.7 or later, not by filtering the log.
4. The request span `postgres.query` with `db.operation=investigate_code_topic`
   records `code_topic.execution_mode=denied` and
   `code_topic.denial_reason=snapshot_export_unqualified`.

Upgrading the PostgreSQL package does not repair data already damaged by the
defect: a standby or primary that ran the unpatched build may hold wrong hint
bits or visibility state that the fixed build will not rewrite. Follow the
operator checklist tracked in #7033 and the image recipe in the infrastructure
repository before declaring a rebuilt image.

## LSN-fenced standby read routing for reducer reads

When `ESHU_POSTGRES_READ_ROUTING=lsn-fenced` (#11938 / #11953) is enabled on
reducer processes alongside a distinct standby `ESHU_POSTGRES_READ_DSN` (or
`ESHU_POSTGRES_READ_MEMBERS` fleet), bounded heavy supply-chain reads
(`ListActiveSupplyChainImpactFactsWithStats`, `FoldPythonReachabilityFiles`,
and `SupplyChainImpactFanOutStore` holder lookups) route through
`(*Access).ReadAtOrAfterLSN` while maintenance sweeps remain on the primary:

1. **LSN fence resolution:** Single-generation reads resolve `minLSN` from
   `scope_generations.committed_lsn` by primary key (stamped on generation
   activation); multi-scope reads fence on `pg_current_wal_lsn()`.
2. **Bounded replay catchup:** `ReadAtOrAfterLSN` borrows a standby connection
   (or reserves a fleet member), verifies `pg_is_in_recovery()`, and polls
   `pg_last_wal_replay_lsn() >= minLSN` up to
   `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` (default `250ms`, max `500ms`).
3. **Read-only bounded transaction:** Once caught up, the callback runs inside
   a `READ ONLY REPEATABLE READ` transaction with
   `SET LOCAL default_transaction_read_only = on` and
   `SET LOCAL statement_timeout` capped by
   `ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT` (default `15s`, max `15s`).
4. **Transparent primary fallback:** Unlike fail-closed API/MCP business reads,
   `ReadAtOrAfterLSN` retries the callback once on the primary if the standby
   lags past `ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT` (`fallback_lsn_lag`), hits a
   hot-standby recovery or serialization conflict (`SQLSTATE 40001`,
   `fallback_40001`), or encounters a standby transport, recovery, or timeout
   error (`fallback_error`). Deterministic callback or application errors
   return directly without retrying on primary.

Monitor `eshu_dp_postgres_reader_lsn_fenced_decisions_total{decision}`
(`standby_hit`, `fallback_lsn_lag`, `fallback_40001`, `fallback_error`,
`disabled`) and `eshu_dp_postgres_reader_lsn_fenced_wait_duration_seconds` to
verify standby offload share and replay-wait tail latency.

## Aurora and scaling limits

The two-role configuration can represent Aurora's writer and reader endpoint
shape. It does not qualify Aurora identity behavior, failover, promotion,
proxy routing, or timeline lineage. Those need explicit backend validation
before an Aurora deployment is called supported. Aurora reader endpoints
balance new connections; they do not balance individual queries. Consult the
[Aurora reader endpoint documentation](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Endpoints.Reader.html)
and [cluster endpoint documentation](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/Aurora.Endpoints.Cluster.html).

A replica separates much of the read CPU and memory work from the primary,
but it still replays writes and needs its own storage capacity. Start with the
same resource size when proving a representative workload; reduce it only
when measured latency, replay lag, and pool wait remain acceptable. Small local
fixtures do not prove 100-engineer capacity, QA response times, or reduced
memory requirements.
